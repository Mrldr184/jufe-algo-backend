package app_test

// 规则变严不得追溯撤销已解锁成就（P1-1 的唯一最大口径）。
//
// 历史行是旧规则（并列也算第一）写下的；新规则对同一场景重新评估时两条规则都不再命中，
// Sync 不写任何行，store 也没有反向删除 / 降级路径：
//   - 行仍在；
//   - unlocked_at 保持首次解锁时间（LEAST）；
//   - progress 不回退（GREATEST），computed_at 不被这次评估改写；
//   - 唯一能清成就的仍然是删号（repo/purger_user.go），生产代码里没有反解锁分支。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

func TestW3b07StricterRuleKeepsHistoricalUnlock(t *testing.T) {
	testutil.RequirePostgres(t, "achievement retention when the unique-max rule gets stricter")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)

	const (
		userID  = "0192f0c4-7a3b-7c4d-8e9f-00000000c001"
		rivalID = "0192f0c4-7a3b-7c4d-8e9f-00000000c002"
	)
	unlockedAt := goldenNow.Add(-30 * 24 * time.Hour)
	store := repo.NewAchievementStore(pool, func() time.Time { return unlockedAt })
	writer := achievement.NewService(store, func() time.Time { return unlockedAt })

	// 1) 旧规则下的历史评估：该用户与对手并列全站最大，旧实现把并列也算第一。
	historical := achievement.Signals{SiteDailyWAFirst: true, SiteTodaySubmitFirst: true}
	if _, err := writer.Sync(ctx, userID, historical); err != nil {
		t.Fatalf("historical Sync: %v", err)
	}
	before := unlocksByKey(t, store, ctx, userID)
	for _, key := range []string{"site-redest-day", "today-volume-king"} {
		if _, ok := before[key]; !ok {
			t.Fatalf("%s: historical unlock row missing after Sync", key)
		}
	}

	// 2) 新规则下的同一场景：两人并列最大 → 两条规则都不命中。
	distributed := domain.ApplyDistribution([]domain.Facts{
		{UserID: userID, MaxDailyWA: 20, TodaySubmit: 1},
		{UserID: rivalID, MaxDailyWA: 20, TodaySubmit: 1},
	})
	current := distributed[0]
	if current.SiteDailyWAFirst || current.SiteTodaySubmitFirst {
		t.Fatalf("tie must unlock nobody: dailyWAFirst=%v todaySubmitFirst=%v",
			current.SiteDailyWAFirst, current.SiteTodaySubmitFirst)
	}
	run, err := writer.Sync(ctx, userID, current)
	if err != nil {
		t.Fatalf("re-evaluation Sync: %v", err)
	}
	if run.Unlocked != 0 {
		t.Fatalf("re-evaluation unlocked %d badges, want 0（并列不得再解锁）", run.Unlocked)
	}

	// 3) 历史行必须原样保留：不删、不降、不改写。
	after := unlocksByKey(t, store, ctx, userID)
	if len(after) != len(before) {
		t.Fatalf("unlock rows = %d after re-evaluation, want %d（不允许反向删除）", len(after), len(before))
	}
	for key, was := range before {
		got, ok := after[key]
		if !ok {
			t.Fatalf("%s: 已解锁行被删除（唯一能清成就的路径应当只有删号）", key)
		}
		if !got.UnlockedAt.Equal(was.UnlockedAt) {
			t.Errorf("%s: unlocked_at = %v, want %v（首次解锁时间不变）", key, got.UnlockedAt, was.UnlockedAt)
		}
		if got.Progress < was.Progress {
			t.Errorf("%s: progress = %d, want >= %d（GREATEST 不降）", key, got.Progress, was.Progress)
		}
		if got.Source != was.Source {
			t.Errorf("%s: source = %q, want %q", key, got.Source, was.Source)
		}
		if !got.ComputedAt.Equal(was.ComputedAt) {
			t.Errorf("%s: computed_at changed by the stricter evaluation (%v -> %v)", key, was.ComputedAt, got.ComputedAt)
		}
	}
}

func unlocksByKey(t *testing.T, store *repo.AchievementStore, ctx context.Context, userID string) map[string]achievement.Unlock {
	t.Helper()
	rows, err := store.ListUnlocks(ctx, userID)
	if err != nil {
		t.Fatalf("ListUnlocks: %v", err)
	}
	out := make(map[string]achievement.Unlock, len(rows))
	for _, row := range rows {
		out[row.Key] = row
	}
	return out
}
