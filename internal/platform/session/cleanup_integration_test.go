package session_test

// 独立验证（t14）· 过期会话清理（《数据长什么样》「每分钟清理 expiry < now() 的行」）。
//
// 真 PostgreSQL 集成用例：先写入一条已过期行与一条未过期行，再让 cmd/server 使用的
// 清理循环（session.RunCleanup）跑起来，断言「过期行消失、未过期行保留」——只观察
// 表里的行，不数 DELETE 次数、不断言 SQL 文本（那是实现细节）。
//
// 门控：未设置 JUFE_TEST_POSTGRES_DSN 时 testutil.NewTestDatabase 会 skip（PR 档无库）。
// **skip 不等于通过**：本用例必须带 DSN 在 CI/真库执行一次。

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/session"
	"jufe-algo/test/testutil"
)

// TestSessionCleanupIntegration pins the sweep's observable result.
func TestSessionCleanupIntegration(t *testing.T) {
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(pool.Close)
	store := session.NewStore(pool)

	now := time.Now().UTC()
	expiredToken := "t14-expired-" + now.Format("150405.000000000")
	liveToken := "t14-live-" + now.Format("150405.000000000")
	if err := store.Commit(expiredToken, []byte(`{"user_id":"expired"}`), now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed expired session: %v", err)
	}
	if err := store.Commit(liveToken, []byte(`{"user_id":"live"}`), now.Add(24*time.Hour)); err != nil {
		t.Fatalf("seed live session: %v", err)
	}
	if !sessionRowExists(t, pool, expiredToken) || !sessionRowExists(t, pool, liveToken) {
		t.Fatal("precondition: both session rows must exist before the sweep")
	}

	// cmd/server 在信号 ctx 下启动的同一个循环（短间隔加速）。
	runCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		session.RunCleanup(runCtx, store, 10*time.Millisecond,
			slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()

	deadline := time.Now().Add(10 * time.Second)
	for sessionRowExists(t, pool, expiredToken) {
		if time.Now().After(deadline) {
			stop()
			<-done
			t.Fatal("expired session row was not removed by the cleanup loop")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 再跑几轮：清理只删过期行，未过期行必须保留。
	time.Sleep(60 * time.Millisecond)
	if sessionRowExists(t, pool, expiredToken) {
		t.Fatal("expired session row reappeared")
	}
	if !sessionRowExists(t, pool, liveToken) {
		t.Fatal("cleanup deleted a session that has not expired")
	}
	if rows := sessionRowCount(t, pool); rows != 1 {
		t.Fatalf("platform.sessions rows = %d, want exactly the live session", rows)
	}

	stop()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunCleanup did not return after ctx cancellation")
	}
	if !sessionRowExists(t, pool, liveToken) {
		t.Fatal("shutdown removed the live session")
	}
}

// sessionRowExists reports whether one token_hash row is present (any expiry).
func sessionRowExists(t *testing.T, pool *pgxpool.Pool, token string) bool {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(),
		"SELECT count(*) FROM platform.sessions WHERE token_hash = $1",
		session.TokenHash(token)).Scan(&count); err != nil {
		t.Fatalf("count session row: %v", err)
	}
	return count > 0
}

// sessionRowCount returns the total row count of platform.sessions.
func sessionRowCount(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM platform.sessions").Scan(&count); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	return count
}
