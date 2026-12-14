package security_test

// A4(c) — idempotency contract (task-29 A4). Uses a real PostgreSQL because the
// guarantee lives in the unique key + ON CONFLICT semantics (《数据长什么样》), not in Go.
//
// Spec: 《接口怎么走》（作用域 user+method+path+key；同 key 在途 409、指纹不同 422、完成后
// 重放返回 result_id、24h 过期视为新请求、不缓存响应体）、06 W1-B13。

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

// newIdempotencyStore returns a store backed by a migrated throwaway database.
func newIdempotencyStore(t *testing.T, clk clock.Clock) *httpapi.IdempotencyStore {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.MigrateDatabase(t, testutil.Binary(t), testutil.ModuleRoot(t), dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return httpapi.NewIdempotencyStore(pool, clk)
}

func scope(fingerprint string) httpapi.IdempotencyScope {
	return httpapi.IdempotencyScope{
		UserID:      uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0123456789ab"),
		Method:      "POST",
		Path:        "/api/export-jobs",
		Key:         "idem-key-1",
		Fingerprint: fingerprint,
	}
}

// requireProblemCode asserts the error carries the given contract code.
func requireProblemCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", want)
	}
	problemErr := problem.AsError(err)
	if problemErr == nil {
		t.Fatalf("error %v is not a problem.Error", err)
	}
	if problemErr.Code != want {
		t.Fatalf("code = %q, want %q (detail=%s)", problemErr.Code, want, problemErr.Detail)
	}
}

// TestIdempotencyReplayReturnsResultID covers "完成后重放返回 result_id，不缓存 body".
func TestIdempotencyReplayReturnsResultID(t *testing.T) {
	store := newIdempotencyStore(t, nil)
	ctx := context.Background()
	sc := scope("fingerprint-A")

	outcome, err := store.Begin(ctx, sc)
	if err != nil {
		t.Fatalf("Begin (new): %v", err)
	}
	if outcome.Replay {
		t.Fatalf("a brand-new key must not be reported as a replay")
	}

	resultID := uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0123456789cd")
	if err := store.Complete(ctx, sc, 202, &resultID); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	replay, err := store.Begin(ctx, sc)
	if err != nil {
		t.Fatalf("Begin (replay): %v", err)
	}
	if !replay.Replay {
		t.Fatalf("a completed key must be reported as a replay")
	}
	if replay.StatusCode != 202 {
		t.Fatalf("replay status = %d, want the stored 202", replay.StatusCode)
	}
	if replay.ResultID == nil || *replay.ResultID != resultID {
		t.Fatalf("replay result_id = %v, want %s (the stored result id)", replay.ResultID, resultID)
	}
}

// TestIdempotencyInProgressIs409 covers "同 key 在途 → 409 IDEMPOTENCY_IN_PROGRESS".
func TestIdempotencyInProgressIs409(t *testing.T) {
	store := newIdempotencyStore(t, nil)
	ctx := context.Background()
	sc := scope("fingerprint-A")

	if _, err := store.Begin(ctx, sc); err != nil {
		t.Fatalf("first Begin: %v", err)
	}
	_, err := store.Begin(ctx, sc)
	requireProblemCode(t, err, problem.IdempotencyInProgress)
	if status := problem.StatusFor(problem.IdempotencyInProgress); status != 409 {
		t.Fatalf("IDEMPOTENCY_IN_PROGRESS maps to %d, want 409 (《接口怎么走》)", status)
	}
}

// TestIdempotencyConcurrentSameKey covers the concurrency form of the same rule: of two
// simultaneous attempts exactly one owns the key.
func TestIdempotencyConcurrentSameKey(t *testing.T) {
	store := newIdempotencyStore(t, nil)
	ctx := context.Background()
	sc := scope("fingerprint-A")

	const attempts = 2
	var wg sync.WaitGroup
	var mu sync.Mutex
	owned, conflicts := 0, 0
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Begin(ctx, sc)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				owned++
				return
			}
			if problem.AsError(err).Code == problem.IdempotencyInProgress {
				conflicts++
			}
		}()
	}
	wg.Wait()
	if owned != 1 || conflicts != 1 {
		t.Fatalf("owned=%d conflicts=%d, want exactly one owner and one 409 (《接口怎么走》)", owned, conflicts)
	}
}

// TestIdempotencyFingerprintMismatchIs422 covers "同 key 不同指纹 → 422".
func TestIdempotencyFingerprintMismatchIs422(t *testing.T) {
	store := newIdempotencyStore(t, nil)
	ctx := context.Background()

	first := scope("fingerprint-A")
	if _, err := store.Begin(ctx, first); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := store.Complete(ctx, first, 202, nil); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	changed := scope("fingerprint-B")
	_, err := store.Begin(ctx, changed)
	requireProblemCode(t, err, problem.IdempotencyKeyReused)
	if status := problem.StatusFor(problem.IdempotencyKeyReused); status != 422 {
		t.Fatalf("IDEMPOTENCY_KEY_REUSED maps to %d, want 422 (《接口怎么走》)", status)
	}
}

// TestIdempotencyExpiresAfter24h covers "24h 过期后视为新请求": an attempt whose window
// has lapsed no longer blocks the key.
func TestIdempotencyExpiresAfter24h(t *testing.T) {
	start := time.Now().UTC().Add(-25 * time.Hour) // created 25h ago → already expired
	store := newIdempotencyStore(t, clock.NewFixed(start))
	ctx := context.Background()
	sc := scope("fingerprint-A")

	if _, err := store.Begin(ctx, sc); err != nil {
		t.Fatalf("Begin (stale): %v", err)
	}
	if err := store.Complete(ctx, sc, 202, nil); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	// Second attempt with a real clock: the stored row is past its 24h window.
	outcome, err := store.Begin(ctx, sc)
	if err != nil {
		t.Fatalf("Begin after expiry must be treated as a new request, got error: %v", err)
	}
	if outcome.Replay {
		t.Fatalf("expired attempt was replayed; 24h TTL (《接口怎么走》) was not honoured")
	}
}

// TestIdempotencyDeleteExpiredPrunes covers the cleanup job's contract.
func TestIdempotencyDeleteExpiredPrunes(t *testing.T) {
	store := newIdempotencyStore(t, clock.NewFixed(time.Now().UTC().Add(-25*time.Hour)))
	ctx := context.Background()
	if _, err := store.Begin(ctx, scope("fingerprint-A")); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	deleted, err := store.DeleteExpired(ctx)
	if err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("DeleteExpired removed %d rows, want 1 expired row", deleted)
	}
}

// TestIdempotencyRejectsIncompleteScope covers the defensive branch: an incomplete scope
// is a programming error (500), never a silent write.
func TestIdempotencyRejectsIncompleteScope(t *testing.T) {
	store := newIdempotencyStore(t, nil)
	ctx := context.Background()
	_, err := store.Begin(ctx, httpapi.IdempotencyScope{})
	requireProblemCode(t, err, problem.Internal)
}
