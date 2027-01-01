package ojd_test

// W3 第二批 —— /statistics/platforms 的可用性语义（契约级）。
//
// 规范 《统计怎么算》 统计口径 + 力扣例外：bound 由绑定关系判定（不是「有没有汇总行」）。
//   - 未绑定：三数为 null（JSON null），不是 0；
//   - 已绑定但无事实：三数为 0（不是 null）；
//   - 力扣（aggregate-only）：submit_history / daily_ac 恒为 false，observed_at 取最近快照。
// 这里用 fake ReadRepo + fake 绑定读端口断言 app 层的投影，不需要 DB。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

// fakeReadRepo implements app.ReadRepo with only PlatformStats / snapshot reads meaningful.
type fakeReadRepo struct {
	stats      []app.PlatformStatRow
	observed   map[string]time.Time
	baselines  map[string]app.SnapshotBaseline
	baselineAt time.Time
	career     app.Totals
	period     app.Totals
	activeDay  int64
}

func (f *fakeReadRepo) ListSubmissions(ctx context.Context, query app.SubmissionQuery) ([]app.Submission, error) {
	return nil, nil
}
func (f *fakeReadRepo) GetSubmission(ctx context.Context, id string) (app.Submission, error) {
	return app.Submission{}, nil
}
func (f *fakeReadRepo) CareerTotals(ctx context.Context, userID string) (app.Totals, error) {
	return f.career, nil
}
func (f *fakeReadRepo) PeriodTotals(ctx context.Context, userID string, from, to time.Time) (app.Totals, error) {
	return f.period, nil
}
func (f *fakeReadRepo) PlatformStats(ctx context.Context, userID string) ([]app.PlatformStatRow, error) {
	return f.stats, nil
}
func (f *fakeReadRepo) PlatformSnapshotTimes(ctx context.Context, userID string) (map[string]time.Time, error) {
	return f.observed, nil
}
func (f *fakeReadRepo) PlatformSnapshotBaselines(ctx context.Context, userID string,
	atOrBefore time.Time) (map[string]app.SnapshotBaseline, error) {
	f.baselineAt = atOrBefore
	return f.baselines, nil
}
func (f *fakeReadRepo) CountActiveDays(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return f.activeDay, nil
}
func (f *fakeReadRepo) LastSubmitAt(ctx context.Context, userID string) (*time.Time, error) {
	return nil, nil
}
func (f *fakeReadRepo) AggregateSubmitDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	return nil, nil
}
func (f *fakeReadRepo) AggregateACDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	return nil, nil
}

// fakeBoundPlatforms is OJI's binding read port (platform codes).
type fakeBoundPlatforms struct{ codes []string }

func (f fakeBoundPlatforms) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	return f.codes, nil
}

type fixedOJDClock struct{ now time.Time }

func (c fixedOJDClock) Now() time.Time                  { return c.now }
func (c fixedOJDClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// TestPlatformsBoundDecidesNullNotZero 覆盖「bound 由绑定关系判定」：
// 绑了但没数据 → 0；没绑 → null。
func TestPlatformsBoundDecidesNullNotZero(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	observedAt := now.Add(-time.Hour)
	repo := &fakeReadRepo{
		stats: []app.PlatformStatRow{{
			Platform: "CODEFORCES", Solved: 128, ACSubmits: 130, Submits: 300,
		}},
		observed: map[string]time.Time{"LEETCODE": observedAt},
	}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: now},
		fakeBoundPlatforms{codes: []string{"CODEFORCES", "LEETCODE"}})
	principal := app.Principal{UserID: "user-1", Role: "STUDENT"}

	rows, err := svc.Platforms(context.Background(), principal, "user-1")
	if err != nil {
		t.Fatalf("Platforms: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("Platforms returned no rows; the response must cover every supported platform")
	}

	var sawBound, sawBoundEmpty, sawLeetCode bool
	for _, row := range rows {
		switch row.Platform {
		case "CODEFORCES":
			sawBound = true
			if !row.Bound {
				t.Errorf("CODEFORCES must be bound")
			}
			if row.Solved == nil || *row.Solved != 128 {
				t.Errorf("CODEFORCES solved = %v, want 128", row.Solved)
			}
			if row.ACSubmits == nil || *row.ACSubmits != 130 {
				t.Errorf("CODEFORCES ac_submits = %v, want 130", row.ACSubmits)
			}
			if row.Submits == nil || *row.Submits != 300 {
				t.Errorf("CODEFORCES submits = %v, want 300", row.Submits)
			}
			continue
		case "LEETCODE":
			sawLeetCode = true
			sawBoundEmpty = true
			if !row.Bound {
				t.Errorf("LEETCODE must be bound")
			}
			// 绑定但无事实：三数是 0，不是 null。
			if row.Solved == nil || *row.Solved != 0 || row.ACSubmits == nil || *row.ACSubmits != 0 ||
				row.Submits == nil || *row.Submits != 0 {
				t.Errorf("LEETCODE bound-without-data must be 0/0/0, got %v/%v/%v",
					row.Solved, row.ACSubmits, row.Submits)
			}
			if row.SubmitHistoryAvailable || row.DailyACAvailable {
				t.Errorf("LEETCODE must report submit_history_available=false / daily_ac_available=false, got %+v", row)
			}
			if row.ObservedAt == nil || !row.ObservedAt.Equal(observedAt) {
				t.Errorf("LEETCODE observed_at = %v, want %v", row.ObservedAt, observedAt)
			}
			continue
		}
		// 未绑定：三数必须是 nil（JSON null），不能是 0。
		if row.Bound {
			t.Errorf("%s must be unbound", row.Platform)
		}
		if row.Solved != nil || row.Submits != nil || row.ACSubmits != nil {
			t.Errorf("%s: unbound values must be null, got solved=%v ac=%v submits=%v（未绑定不能填 0）",
				row.Platform, row.Solved, row.ACSubmits, row.Submits)
		}
		if !row.SubmitHistoryAvailable || !row.DailyACAvailable {
			t.Errorf("%s (complete-stream) must have history/daily available, got %+v", row.Platform, row)
		}
	}
	if !sawBound {
		t.Fatalf("CODEFORCES row missing from the projection")
	}
	if !sawBoundEmpty || !sawLeetCode {
		t.Fatalf("LEETCODE row missing: the response must state its reduced availability")
	}
}

// platformsByCode indexes the projection so tests can talk about one platform.
func platformsByCode(rows []app.PlatformRow) map[string]app.PlatformRow {
	byCode := make(map[string]app.PlatformRow, len(rows))
	for _, row := range rows {
		byCode[row.Platform] = row
	}
	return byCode
}

// TestPlatformsDeltaUsesBaselineAtLeast24hOld covers the 24h delta contract:
// baseline = the newest snapshot at or before now-24h, delta = current solved −
// baseline solved. Rows without a baseline leave the triple null (never 0).
func TestPlatformsDeltaUsesBaselineAtLeast24hOld(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	baselineAt := now.Add(-25 * time.Hour)
	repo := &fakeReadRepo{
		stats: []app.PlatformStatRow{
			{Platform: "LEETCODE", Solved: 42, ACSubmits: 50, Submits: 60},
		},
		observed: map[string]time.Time{"LEETCODE": now.Add(-time.Hour)},
		baselines: map[string]app.SnapshotBaseline{
			"LEETCODE": {ObservedAt: baselineAt, Solved: 40},
		},
	}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: now},
		fakeBoundPlatforms{codes: []string{"LEETCODE"}})

	rows, err := svc.Platforms(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"}, "user-1")
	if err != nil {
		t.Fatalf("Platforms: %v", err)
	}
	if want := now.Add(-24 * time.Hour); !repo.baselineAt.Equal(want) {
		t.Fatalf("基线查询点 = %s，want %s（最近一次 ≤24h 前快照）", repo.baselineAt, want)
	}
	byCode := platformsByCode(rows)
	lc := byCode["LEETCODE"]
	if lc.PreviousObservedAt == nil || !lc.PreviousObservedAt.Equal(baselineAt) {
		t.Fatalf("previous_observed_at = %v，want %s（基线快照时间）", lc.PreviousObservedAt, baselineAt)
	}
	if lc.PreviousSolved == nil || *lc.PreviousSolved != 40 {
		t.Fatalf("previous_solved = %v，want 40（基线快照的生涯 AC）", lc.PreviousSolved)
	}
	if lc.Delta24H == nil || *lc.Delta24H != 2 {
		t.Fatalf("delta_24h = %v，want 2（当前 solved − previous_solved）", lc.Delta24H)
	}
	for _, code := range []string{"CODEFORCES", "LUOGU"} {
		row := byCode[code]
		if row.PreviousObservedAt != nil || row.PreviousSolved != nil || row.Delta24H != nil {
			t.Fatalf("%s 没有基线时三项必须是 null，got %+v", code, row)
		}
	}
}

// TestPlatformsDeltaZeroWithBaselineIsNotNull separates 「有基线但没变化」 (delta=0)
// from 「没有基线」 (null): the frontend only renders +K for a non-null delta.
func TestPlatformsDeltaZeroWithBaselineIsNotNull(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	baselineAt := now.Add(-30 * time.Hour)
	repo := &fakeReadRepo{
		stats:     []app.PlatformStatRow{{Platform: "LEETCODE", Solved: 12, ACSubmits: 12, Submits: 30}},
		observed:  map[string]time.Time{"LEETCODE": now.Add(-time.Hour)},
		baselines: map[string]app.SnapshotBaseline{"LEETCODE": {ObservedAt: baselineAt, Solved: 12}},
	}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: now},
		fakeBoundPlatforms{codes: []string{"LEETCODE"}})
	rows, err := svc.Platforms(context.Background(), app.Principal{UserID: "user-1"}, "user-1")
	if err != nil {
		t.Fatalf("Platforms: %v", err)
	}
	lc := platformsByCode(rows)["LEETCODE"]
	if lc.Delta24H == nil {
		t.Fatalf("有基线时 delta_24h 必须是 0 而不是 null（不能把「没变化」当成「没有基线」）")
	}
	if *lc.Delta24H != 0 {
		t.Fatalf("delta_24h = %d，want 0", *lc.Delta24H)
	}
}

// TestPlatformsDeltaNeedsSnapshotAndBinding pins the two reasons the triple stays
// null: a bound platform with a single observation (no baseline yet) and an
// unbound platform whose snapshot facts the purge path has not removed yet.
func TestPlatformsDeltaNeedsSnapshotAndBinding(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	baseline := map[string]app.SnapshotBaseline{
		"LEETCODE": {ObservedAt: now.Add(-48 * time.Hour), Solved: 10},
	}
	cases := []struct {
		name      string
		baselines map[string]app.SnapshotBaseline
		bound     []string
	}{
		{"no baseline snapshot", map[string]app.SnapshotBaseline{}, []string{"LEETCODE"}},
		{"unbound platform", baseline, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeReadRepo{
				stats:     []app.PlatformStatRow{{Platform: "LEETCODE", Solved: 12}},
				observed:  map[string]time.Time{"LEETCODE": now.Add(-time.Hour)},
				baselines: tc.baselines,
			}
			svc := app.NewStatisticsService(repo, fixedOJDClock{now: now}, fakeBoundPlatforms{codes: tc.bound})
			rows, err := svc.Platforms(context.Background(), app.Principal{UserID: "user-1"}, "user-1")
			if err != nil {
				t.Fatalf("Platforms: %v", err)
			}
			lc := platformsByCode(rows)["LEETCODE"]
			if lc.PreviousObservedAt != nil || lc.PreviousSolved != nil || lc.Delta24H != nil {
				t.Fatalf("没有可用基线时三项必须是 null，got %+v", lc)
			}
		})
	}
}
