package ojd_test

// W3 第二批 —— /statistics/platforms 的可用性语义（契约级）。
//
// 规范 08 §1 统计口径表 + 力扣例外：未绑定平台的数值必须是 **null**（JSON null），
// 不是 0；力扣（aggregate-only）的 submit_history / daily_ac 恒为 false。
// 这里用 fake ReadRepo 断言 app 层的投影，不需要 DB。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

// fakeReadRepo implements app.ReadRepo with only PlatformStats meaningful.
type fakeReadRepo struct {
	stats []app.PlatformStatRow
}

func (f *fakeReadRepo) ListSubmissions(ctx context.Context, query app.SubmissionQuery) ([]app.Submission, error) {
	return nil, nil
}
func (f *fakeReadRepo) GetSubmission(ctx context.Context, id string) (app.Submission, error) {
	return app.Submission{}, nil
}
func (f *fakeReadRepo) CountSolvedProblems(ctx context.Context, userID string) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) CountSolvedByPlatform(ctx context.Context, userID, platform string) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) PlatformStats(ctx context.Context, userID string) ([]app.PlatformStatRow, error) {
	return f.stats, nil
}
func (f *fakeReadRepo) CountPeriodSubmissions(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) CountPeriodAC(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) CountPeriodACSubmits(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) CountPeriodSubmissionsNonLeetCode(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) CountActiveDays(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeReadRepo) LastSubmitAt(ctx context.Context, userID string) (*time.Time, error) {
	return nil, nil
}
func (f *fakeReadRepo) ListDailyStats(ctx context.Context, userID string, from, to time.Time) ([]app.DailyStat, error) {
	return nil, nil
}
func (f *fakeReadRepo) AggregateSubmitDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	return nil, nil
}
func (f *fakeReadRepo) AggregateACDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	return nil, nil
}

type fixedOJDClock struct{ now time.Time }

func (c fixedOJDClock) Now() time.Time { return c.now }

// TestPlatformsUnboundIsNullNotEmptyZero 覆盖「未绑定 = null，不是 0」。
func TestPlatformsUnboundIsNullNotEmptyZero(t *testing.T) {
	updatedAt := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	repo := &fakeReadRepo{stats: []app.PlatformStatRow{{
		Platform: "CODEFORCES", TotalAC: 128, TotalSubmits: 300, ACSubmits: 128, UpdatedAt: updatedAt,
	}}}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: updatedAt})
	principal := app.Principal{UserID: "user-1", Role: "STUDENT"}

	rows, err := svc.Platforms(context.Background(), principal, "user-1")
	if err != nil {
		t.Fatalf("Platforms: %v", err)
	}
	if len(rows) == 0 {
		t.Fatalf("Platforms returned no rows; the response must cover every supported platform")
	}

	var sawBound, sawLeetCode bool
	for _, row := range rows {
		if row.Platform == "CODEFORCES" {
			sawBound = true
			if !row.Bound {
				t.Errorf("CODEFORCES must be bound")
			}
			if row.TotalAC == nil || *row.TotalAC != 128 {
				t.Errorf("CODEFORCES total_ac = %v, want 128", row.TotalAC)
			}
			if row.TotalSubmits == nil || *row.TotalSubmits != 300 {
				t.Errorf("CODEFORCES total_submits = %v, want 300", row.TotalSubmits)
			}
			continue
		}
		// 未绑定：三个数值必须是 nil（JSON null），不能是 0。
		if row.Bound {
			t.Errorf("%s must be unbound", row.Platform)
		}
		if row.TotalAC != nil || row.TotalSubmits != nil || row.ACSubmits != nil {
			t.Errorf("%s: unbound values must be null, got ac=%v submits=%v acSubmits=%v（未绑定不能填 0）",
				row.Platform, row.TotalAC, row.TotalSubmits, row.ACSubmits)
		}
		if row.Platform == "LEETCODE" {
			sawLeetCode = true
			if row.SubmitHistoryAvailable || row.DailyACAvailable {
				t.Errorf("LEETCODE must report submit_history_available=false / daily_ac_available=false, got %+v", row)
			}
		} else if !row.SubmitHistoryAvailable || !row.DailyACAvailable {
			t.Errorf("%s (complete-stream) must have history/daily available, got %+v", row.Platform, row)
		}
	}
	if !sawBound {
		t.Fatalf("CODEFORCES row missing from the projection")
	}
	if !sawLeetCode {
		t.Fatalf("LEETCODE row missing: the response must state its reduced availability")
	}
}
