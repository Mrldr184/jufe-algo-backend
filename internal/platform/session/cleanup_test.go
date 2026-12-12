package session_test

// The expiry sweep had no caller before ADR-030: platform.sessions only grew. These
// tests pin the loop that cmd/server now runs (one DELETE per tick, ctx-cancellable).

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/platform/session"
)

// sweepQuerier counts the cleanup DELETEs a cleanup loop issues.
type sweepQuerier struct {
	mu     sync.Mutex
	sqls   []string
	tag    pgconn.CommandTag
}

func (q *sweepQuerier) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sqls = append(q.sqls, sql)
	return q.tag, nil
}

func (q *sweepQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func (q *sweepQuerier) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.sqls)
}

func (q *sweepQuerier) last() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.sqls) == 0 {
		return ""
	}
	return q.sqls[len(q.sqls)-1]
}

// TestRunCleanupDeletesExpiredOnEveryTick proves the loop sweeps and stops on ctx.
func TestRunCleanupDeletesExpiredOnEveryTick(t *testing.T) {
	query := &sweepQuerier{tag: pgconn.NewCommandTag("DELETE 3")}
	store := session.NewStore(query)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		session.RunCleanup(ctx, store, 5*time.Millisecond, logger)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for query.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunCleanup did not return after ctx cancellation")
	}

	if got := query.count(); got < 2 {
		t.Fatalf("sweeps = %d, want at least 2 (one DELETE per tick)", got)
	}
	if sql := query.last(); !strings.Contains(sql, "DELETE FROM platform.sessions") {
		t.Fatalf("cleanup SQL = %q, want DELETE FROM platform.sessions", sql)
	}
}
