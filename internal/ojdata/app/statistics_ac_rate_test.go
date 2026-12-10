package app_test

// 08 §1 period_ac_rate integration: the numerator counts AC submission rows (not
// distinct problems), the denominator is the same period submit count as
// period_submits (including the LeetCode daily aggregate), and an empty window
// returns null instead of 0.

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
)

func TestStatisticsPeriodACRate(t *testing.T) {
	pool := fixNewDB(t)
	store := repo.New(pool)
	service := app.NewStatisticsService(store, fixedGoldenClock{})
	ctx := context.Background()

	const user = "0192f0c4-7a3b-7c4d-8e9f-00000000fa01"
	fixUser(t, pool, user, "acrate", "STUDENT", "ACTIVE")
	day := time.Date(2026, 12, 8, 9, 0, 0, 0, domain.Shanghai)
	// 5 submission rows: 4 AC (two on the same problem) + 1 WA. distinct AC
	// problems = 3, so period_ac_rate must be 4/5 — not period_ac/period_submits.
	fixSubmission(t, pool, user, "CODEFORCES", "r1", "r-1", "AC", day)
	fixSubmission(t, pool, user, "CODEFORCES", "r2", "r-2", "AC", day.Add(time.Minute))
	fixSubmission(t, pool, user, "CODEFORCES", "r3", "r-2", "AC", day.Add(2*time.Minute))
	fixSubmission(t, pool, user, "CODEFORCES", "r4", "r-3", "WRONG_ANSWER", day.Add(3*time.Minute))
	fixSubmission(t, pool, user, "CODEFORCES", "r5", "r-3", "AC", day.Add(4*time.Minute))

	principal := app.Principal{UserID: user, Role: "STUDENT"}
	today, err := service.Statistics(ctx, principal, user, "TODAY")
	if err != nil {
		t.Fatalf("today statistics: %v", err)
	}
	if today.PeriodAC != 3 || today.PeriodSubmits != 5 {
		t.Fatalf("today period_ac/period_submits = %d/%d, want 3/5", today.PeriodAC, today.PeriodSubmits)
	}
	if today.PeriodACRate == nil || *today.PeriodACRate != 0.8 {
		t.Fatalf("today period_ac_rate = %v, want 0.8 (4 AC submission rows / 5 rows)", today.PeriodACRate)
	}

	// The LeetCode daily aggregate joins period_submits (submission_count caliber)
	// but must never join the rate denominator: both sides of the rate come from
	// the same submissions source and exclude LeetCode.
	if _, err := pool.Exec(ctx, "INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits, updated_at) VALUES ($1, 'LEETCODE', $2, 5, now())",
		user, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("insert leetcode daily: %v", err)
	}
	today, err = service.Statistics(ctx, principal, user, "TODAY")
	if err != nil {
		t.Fatalf("today statistics after daily aggregate: %v", err)
	}
	if today.PeriodSubmits != 10 {
		t.Fatalf("today period_submits = %d, want 10 (5 rows + 5 LeetCode aggregate)", today.PeriodSubmits)
	}
	if today.PeriodACRate == nil || *today.PeriodACRate != 0.8 {
		t.Fatalf("today period_ac_rate = %v, want 0.8 (rate denominator excludes the LeetCode aggregate)", today.PeriodACRate)
	}

	// A window with no submissions returns null, never a fabricated 0.
	const emptyUser = "0192f0c4-7a3b-7c4d-8e9f-00000000fa02"
	fixUser(t, pool, emptyUser, "acrateempty", "STUDENT", "ACTIVE")
	empty, err := service.Statistics(ctx, app.Principal{UserID: emptyUser, Role: "STUDENT"}, emptyUser, "WEEK")
	if err != nil {
		t.Fatalf("empty statistics: %v", err)
	}
	if empty.PeriodSubmits != 0 || empty.PeriodACRate != nil {
		t.Fatalf("empty period = %d/%v, want 0 submits and null rate", empty.PeriodSubmits, empty.PeriodACRate)
	}
}
