package ojd_test

// W3 第二批 —— /statistics/platforms 的可用性语义（契约级）。
//
// 规范 08 §1 统计口径 + 力扣例外：bound 由绑定关系判定（不是「有没有汇总行」）。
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

// fakeReadRepo implements app.ReadRepo with only PlatformStats / snapshot times meaningful.
type fakeReadRepo struct {
	stats     []app.PlatformStatRow
	observed  map[string]time.Time
	career    app.Totals
	period    app.Totals
	activeDay int64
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

func (c fixedOJDClock) Now() time.Time { return c.now }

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
