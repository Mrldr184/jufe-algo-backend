package repo_test

// G3（M6）—— achievement_unlocks 的 DB 级首次为准/只增语义。
//
// 缺口根因：解锁幂等用例走内存 fake store，achievement_store 的 ON CONFLICT
// （LEAST / GREATEST / source 不覆盖）分支根本没执行，SQL 被删也不红。
// 本用例直接打真实 PostgreSQL。

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

// openOJDStore creates a throwaway database and an achievement store over it.
func openOJDStore(t *testing.T) *repo.AchievementStore {
	t.Helper()
	testutil.RequirePostgres(t, "achievement_unlocks DB 语义")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return repo.NewAchievementStore(pool, func() time.Time { return time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC) })
}

var _ = pgxpool.Pool{}

// TestG3UnlockFirstWinsAndProgressGrows 覆盖 G `0 / store 契约：
// unlocked_at = LEAST(首次为准)、progress = GREATEST、source 不被覆盖、rule_version 取最新。
func TestG3UnlockFirstWinsAndProgressGrows(t *testing.T) {
	store := openOJDStore(t)
	ctx := context.Background()
	userID := "0192f0c4-7a3b-7c4d-8e9f-00000000a001"

	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := first.Add(48 * time.Hour)

	// 第一次：t1 写入，progress 1，source ALGO。
	if err := store.UpsertUnlocks(ctx, userID, []achievement.Unlock{{
		Key: "first-ac", Progress: 1, RuleVersion: 1, Source: "ALGO",
		UnlockedAt: first, ComputedAt: first,
	}}); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	// 第二次：t2 > t1 重写，progress 5，source ADMIN（模拟管理员补授），rule_version 2。
	if err := store.UpsertUnlocks(ctx, userID, []achievement.Unlock{{
		Key: "first-ac", Progress: 5, RuleVersion: 2, Source: "ADMIN",
		UnlockedAt: second, ComputedAt: second,
	}}); err != nil {
		t.Fatalf("second upsert: %v", err)
	}

	rows, err := store.ListUnlocks(ctx, userID)
	if err != nil {
		t.Fatalf("list unlocks: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1（主键 user_id+key 幂等）", len(rows))
	}
	row := rows[0]
	if !row.UnlockedAt.Equal(first) {
		t.Fatalf("unlocked_at = %v, want %v（首次为准；若返回 %v 说明 LEAST 被删）",
			row.UnlockedAt, first, second)
	}
	if row.Progress != 5 {
		t.Fatalf("progress = %d, want 5（GREATEST 只增）", row.Progress)
	}
	if row.Source != "ALGO" {
		t.Fatalf("source = %q, want %q（source 只在 INSERT 设定，重算不得覆盖）", row.Source, "ALGO")
	}
	if row.RuleVersion != 2 {
		t.Fatalf("rule_version = %d, want 2（取最新评估）", row.RuleVersion)
	}
	if !row.ComputedAt.Equal(second) {
		t.Fatalf("computed_at = %v, want %v（每次重算覆盖）", row.ComputedAt, second)
	}

	// 再跑一次更晚但 progress 更小的评估：progress 不得回退。
	if err := store.UpsertUnlocks(ctx, userID, []achievement.Unlock{{
		Key: "first-ac", Progress: 2, RuleVersion: 2, Source: "ALGO",
		UnlockedAt: second.Add(24 * time.Hour), ComputedAt: second.Add(24 * time.Hour),
	}}); err != nil {
		t.Fatalf("third upsert: %v", err)
	}
	rows, err = store.ListUnlocks(ctx, userID)
	if err != nil {
		t.Fatalf("list after third: %v", err)
	}
	if rows[0].Progress != 5 {
		t.Fatalf("progress = %d after smaller recompute, want 5（GREATEST 只增）", rows[0].Progress)
	}
}
