package httpapi_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

// idemRow is a pgx.Row backed by a scan closure.
type idemRow struct{ scan func(dest ...any) error }

func (r idemRow) Scan(dest ...any) error { return r.scan(dest...) }

// idemQuerier returns scripted rows in order and records executed SQL.
type idemQuerier struct {
	rows     []pgx.Row
	execSQL  []string
	execArgs [][]any
}

func (q *idemQuerier) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.execSQL = append(q.execSQL, sql)
	q.execArgs = append(q.execArgs, args)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (q *idemQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	q.execSQL = append(q.execSQL, sql)
	q.execArgs = append(q.execArgs, args)
	if len(q.rows) == 0 {
		return idemRow{scan: func(dest ...any) error { return pgx.ErrNoRows }}
	}
	row := q.rows[0]
	q.rows = q.rows[1:]
	return row
}

var fixedNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func testScope() httpapi.IdempotencyScope {
	return httpapi.IdempotencyScope{
		UserID:      uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0123456789ab"),
		Method:      "POST",
		Path:        "/api/export-jobs",
		Key:         "client-key-1",
		Fingerprint: "fingerprint-a",
	}
}

// TestIdempotencyBeginFreshClaimsTheAttempt is the positive case.
func TestIdempotencyBeginFreshClaimsTheAttempt(t *testing.T) {
	query := &idemQuerier{rows: []pgx.Row{idemRow{scan: func(dest ...any) error {
		*(dest[0].(*string)) = "fingerprint-a"
		return nil
	}}}}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	outcome, err := store.Begin(context.Background(), testScope())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if outcome.Replay {
		t.Fatal("fresh attempt must not be a replay")
	}
	if !strings.Contains(strings.ToLower(query.execSQL[0]), "on conflict (user_id, method, path, key_hash)") {
		t.Fatalf("sql = %s", query.execSQL[0])
	}
}

// TestIdempotencyInProgressConflicts covers 409 for a concurrent duplicate.
func TestIdempotencyInProgressConflicts(t *testing.T) {
	query := &idemQuerier{rows: []pgx.Row{
		idemRow{scan: func(dest ...any) error { return pgx.ErrNoRows }}, // insert loses the race
		idemRow{scan: func(dest ...any) error {
			*(dest[0].(*string)) = "fingerprint-a"
			*(dest[1].(*string)) = "IN_PROGRESS"
			return nil
		}},
	}}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	_, err := store.Begin(context.Background(), testScope())
	if err == nil {
		t.Fatal("expected conflict")
	}
	if code := problem.AsError(err).Code; code != problem.IdempotencyInProgress {
		t.Fatalf("code = %s, want IDEMPOTENCY_IN_PROGRESS", code)
	}
}

// TestIdempotencyCompletedReplays covers returning the stored status + result id.
func TestIdempotencyCompletedReplays(t *testing.T) {
	resultID := uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0123456789ab")
	status := 202
	query := &idemQuerier{rows: []pgx.Row{
		idemRow{scan: func(dest ...any) error { return pgx.ErrNoRows }},
		idemRow{scan: func(dest ...any) error {
			*(dest[0].(*string)) = "fingerprint-a"
			*(dest[1].(*string)) = "COMPLETED"
			*(dest[2].(**int)) = &status
			*(dest[3].(**uuid.UUID)) = &resultID
			return nil
		}},
	}}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	outcome, err := store.Begin(context.Background(), testScope())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if !outcome.Replay {
		t.Fatal("expected replay")
	}
	if outcome.StatusCode != 202 {
		t.Fatalf("status = %d", outcome.StatusCode)
	}
	if outcome.ResultID == nil || *outcome.ResultID != resultID {
		t.Fatalf("result = %v", outcome.ResultID)
	}
}

// TestIdempotencyFingerprintMismatchRejected covers 422 for a reused key.
func TestIdempotencyFingerprintMismatchRejected(t *testing.T) {
	query := &idemQuerier{rows: []pgx.Row{
		idemRow{scan: func(dest ...any) error { return pgx.ErrNoRows }},
		idemRow{scan: func(dest ...any) error {
			*(dest[0].(*string)) = "different-fingerprint"
			*(dest[1].(*string)) = "COMPLETED"
			return nil
		}},
	}}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	_, err := store.Begin(context.Background(), testScope())
	if err == nil {
		t.Fatal("expected error")
	}
	if code := problem.AsError(err).Code; code != problem.IdempotencyKeyReused {
		t.Fatalf("code = %s, want IDEMPOTENCY_KEY_REUSED", code)
	}
}

// TestIdempotencyScopeValidation treats an incomplete scope as a programming error.
func TestIdempotencyScopeValidation(t *testing.T) {
	store := httpapi.NewIdempotencyStore(&idemQuerier{}, clock.NewFixed(fixedNow))
	if _, err := store.Begin(context.Background(), httpapi.IdempotencyScope{}); err == nil {
		t.Fatal("expected error")
	} else if code := problem.AsError(err).Code; code != problem.Internal {
		t.Fatalf("code = %s, want INTERNAL", code)
	}
}

// TestIdempotencyCompleteUpdatesWithoutBody asserts only status+result_id are stored.
func TestIdempotencyCompleteUpdatesWithoutBody(t *testing.T) {
	query := &idemQuerier{}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	resultID := uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-0123456789ab")
	if err := store.Complete(context.Background(), testScope(), 201, &resultID); err != nil {
		t.Fatalf("complete: %v", err)
	}
	sql := strings.ToLower(query.execSQL[0])
	if strings.Contains(sql, "response") {
		t.Fatalf("idempotency must not cache response bodies: %s", sql)
	}
	if !strings.Contains(sql, "result_id") || !strings.Contains(sql, "status_code") {
		t.Fatalf("sql = %s", sql)
	}
}

// TestIdempotencyDeleteExpired covers the 24h pruner.
func TestIdempotencyDeleteExpired(t *testing.T) {
	query := &idemQuerier{}
	store := httpapi.NewIdempotencyStore(query, clock.NewFixed(fixedNow))
	if _, err := store.DeleteExpired(context.Background()); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if !strings.Contains(strings.ToLower(query.execSQL[0]), "expires_at < now()") {
		t.Fatalf("sql = %s", query.execSQL[0])
	}
}

var _ = errors.New
