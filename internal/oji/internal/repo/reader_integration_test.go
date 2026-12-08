//go:build integration

package repo_test

// OJI 同步水位读端口（08 §2.11-8）的真实 PostgreSQL 用例：
//   · 空表（全站从未成功同步）→ (nil, nil)，调用方据此省略 data_synced_at；
//   · 有成功行 → MAX(last_success_at)，且必须是 UTC（跨时区展示不做二次换算）。
//
// 运行：JUFE_TEST_POSTGRES_DSN=... go test -p 1 -tags=integration ./internal/oji/internal/repo/ -run SyncStateReader

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/test/testutil"
)

// TestIntegrationSyncStateReaderGlobalLastSuccessAt locks the watermark read port.
func TestIntegrationSyncStateReaderGlobalLastSuccessAt(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync watermark")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	reader := repo.NewSyncStateReader(pool)

	at, err := reader.GlobalLastSuccessAt(ctx)
	if err != nil {
		t.Fatalf("empty table: %v", err)
	}
	if at != nil {
		t.Fatalf("empty table = %v, want (nil, nil)", at)
	}

	userID := uuid.New()
	earlier := time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC)
	latest := time.Date(2026, 12, 8, 4, 30, 0, 0, time.UTC)
	// oj.sync_states has an FK to oj.platform_accounts(user_id, platform).
	seedSyncState(t, ctx, pool, userID, "CODEFORCES", earlier)
	seedSyncState(t, ctx, pool, userID, "ATCODER", latest)

	at, err = reader.GlobalLastSuccessAt(ctx)
	if err != nil {
		t.Fatalf("with rows: %v", err)
	}
	if at == nil {
		t.Fatalf("watermark = nil after a successful sync row")
	}
	if !at.Equal(latest) {
		t.Fatalf("watermark = %v, want MAX(last_success_at) = %v", at, latest)
	}
	if at.Location() != time.UTC {
		t.Fatalf("watermark location = %v, want time.UTC", at.Location())
	}
}

// seedSyncState inserts the bound account plus its successful sync state.
func seedSyncState(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID uuid.UUID, platform string, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(ctx,
		`INSERT INTO oj.platform_accounts (id, user_id, platform, username)
		 VALUES ($1, $2, $3, 'watermark_probe')`,
		uuid.New(), userID, platform); err != nil {
		t.Fatalf("seed platform account %s: %v", platform, err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO oj.sync_states (user_id, platform, mode, status, last_success_at)
		 VALUES ($1, $2, 'SERVER', 'SUCCEEDED', $3)`,
		userID, platform, at); err != nil {
		t.Fatalf("seed sync state %s: %v", platform, err)
	}
}
