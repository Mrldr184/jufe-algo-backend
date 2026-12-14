package ojd_test

// 独立验收（t5）：/statistics 的三数口径在 app 层的投影。
//
// 规范 《统计怎么算》 + ADR-029：
//   - CAREER 三数来自视图聚合（CareerTotals，含力扣快照）；
//   - 窗口（TODAY/WEEK/MONTH/YEAR）三数来自窗口内的提交流水（PeriodTotals），
//     力扣没有流水、因此不参与，窗口边界按 Asia/Shanghai（今日 00:00 / 周一 00:00 /
//     本月 1 日 / 本年 1 月 1 日）；
//   - active_days 与 last_submit_at 每个周期都要填（CAREER 不例外）；
//   - availability 显式声明力扣被排除，不用 0 冒充缺失数据；
//   - 未知 period 归一成 CAREER（契约里 period 是枚举，服务端不报错）。
//
// 这里用 fake ReadRepo 断言「用例层向仓库发出的口径指令」，不依赖 PostgreSQL；
// 视图本身的 SQL 语义由 test/integration/qa_stats_facts_views_test.go 在真 PG 上钉住。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

// statsRepo extends the platform fake with the pieces statistics needs: the
// aggregate (career) and the windowed counts are deliberately different so a
// wrong source is visible instead of accidentally passing.
type statsRepo struct {
	fakeReadRepo
	last            *time.Time
	careerCalls     int
	periodCalls     int
	periodFrom      time.Time
	periodTo        time.Time
	activeDaysCalls int
}

func (s *statsRepo) CareerTotals(context.Context, string) (app.Totals, error) {
	s.careerCalls++
	return s.career, nil
}

func (s *statsRepo) PeriodTotals(_ context.Context, _ string, from, to time.Time) (app.Totals, error) {
	s.periodCalls++
	s.periodFrom, s.periodTo = from, to
	return s.period, nil
}

func (s *statsRepo) CountActiveDays(context.Context, string, time.Time, time.Time) (int64, error) {
	s.activeDaysCalls++
	return s.activeDay, nil
}

func (s *statsRepo) LastSubmitAt(context.Context, string) (*time.Time, error) {
	return s.last, nil
}

// shanghaiNow is the frozen instant the statistics tests reason about: Tuesday
// 2026-12-08 12:00 Asia/Shanghai.
var shanghaiNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

func newStatsService(t *testing.T, repo *statsRepo) *app.StatisticsService {
	t.Helper()
	return app.NewStatisticsService(repo, fixedOJDClock{now: shanghaiNow}, nil)
}

// TestStatisticsCareerUsesViewAggregate covers 「CAREER = 视图一条 SUM（含力扣）」:
// the career numbers come from the aggregate, never from the windowed count.
func TestStatisticsCareerUsesViewAggregate(t *testing.T) {
	last := time.Date(2026, 12, 8, 3, 45, 0, 0, time.UTC)
	repo := &statsRepo{
		fakeReadRepo: fakeReadRepo{
			career:    app.Totals{Solved: 21, ACSubmits: 21, Submits: 42},
			period:    app.Totals{Solved: 2, ACSubmits: 2, Submits: 4},
			activeDay: 6,
		},
		last: &last,
	}
	svc := newStatsService(t, repo)
	principal := app.Principal{UserID: "user-1", Role: "STUDENT"}

	got, err := svc.Statistics(context.Background(), principal, "user-1", "career")
	if err != nil {
		t.Fatalf("Statistics(career): %v", err)
	}
	if got.SolvedProblems != 21 || got.ACSubmits != 21 || got.Submits != 42 {
		t.Fatalf("career = %d/%d/%d，want 21/21/42（v_platform_totals 求和，含力扣）",
			got.SolvedProblems, got.ACSubmits, got.Submits)
	}
	if repo.periodCalls != 0 {
		t.Fatalf("CAREER 不应数窗口流水（periodCalls=%d）", repo.periodCalls)
	}
	if repo.activeDaysCalls != 1 || got.ActiveDays != 6 {
		t.Fatalf("CAREER active_days = %d（calls=%d），want 6（CAREER 也要填）", got.ActiveDays, repo.activeDaysCalls)
	}
	if got.LastSubmitAt == nil || !got.LastSubmitAt.Equal(last) {
		t.Fatalf("CAREER last_submit_at = %v，want %v", got.LastSubmitAt, last)
	}
	if got.Period != "CAREER" {
		t.Fatalf("period = %q，want CAREER", got.Period)
	}
}

// TestStatisticsWindowUsesSubmissionCounts covers 「窗口三数 = 窗口内提交流水」
// and the Asia/Shanghai window boundaries; every window excludes LeetCode because
// the windowed read is over submissions only.
func TestStatisticsWindowUsesSubmissionCounts(t *testing.T) {
	cases := []struct {
		period string
		from   time.Time
	}{
		{"today", time.Date(2026, 12, 8, 0, 0, 0, 0, shanghaiNow.Location())},
		{"week", time.Date(2026, 12, 7, 0, 0, 0, 0, shanghaiNow.Location())},
		{"month", time.Date(2026, 12, 1, 0, 0, 0, 0, shanghaiNow.Location())},
		{"year", time.Date(2026, 1, 1, 0, 0, 0, 0, shanghaiNow.Location())},
	}
	principal := app.Principal{UserID: "user-1", Role: "STUDENT"}
	for _, tc := range cases {
		t.Run(tc.period, func(t *testing.T) {
			repo := &statsRepo{
				fakeReadRepo: fakeReadRepo{
					career:    app.Totals{Solved: 21, ACSubmits: 21, Submits: 42},
					period:    app.Totals{Solved: 2, ACSubmits: 2, Submits: 4},
					activeDay: 1,
				},
			}
			svc := newStatsService(t, repo)
			got, err := svc.Statistics(context.Background(), principal, "user-1", tc.period)
			if err != nil {
				t.Fatalf("Statistics(%s): %v", tc.period, err)
			}
			// 窗口值来自 PeriodTotals（2/2/4），不是生涯聚合（21/21/42）。
			if got.SolvedProblems != 2 || got.ACSubmits != 2 || got.Submits != 4 {
				t.Fatalf("%s = %d/%d/%d，want 2/2/4（窗口数流水，不含力扣）",
					tc.period, got.SolvedProblems, got.ACSubmits, got.Submits)
			}
			if repo.careerCalls != 0 {
				t.Fatalf("%s 不应读生涯聚合（careerCalls=%d）", tc.period, repo.careerCalls)
			}
			if repo.periodCalls != 1 {
				t.Fatalf("%s periodCalls = %d，want 1", tc.period, repo.periodCalls)
			}
			if !repo.periodFrom.Equal(tc.from) {
				t.Fatalf("%s 窗口起点 = %s，want %s（Asia/Shanghai 边界）",
					tc.period, repo.periodFrom, tc.from)
			}
			if !repo.periodTo.Equal(shanghaiNow) {
				t.Fatalf("%s 窗口终点 = %s，want %s", tc.period, repo.periodTo, shanghaiNow)
			}
			if got.ActiveDays != 1 {
				t.Fatalf("%s active_days = %d，want 1", tc.period, got.ActiveDays)
			}
		})
	}
}

// TestStatisticsUnknownPeriodFallsBackToCareer pins the documented normalisation
// (unknown values are CAREER, never an error) at the use-case layer.
func TestStatisticsUnknownPeriodFallsBackToCareer(t *testing.T) {
	repo := &statsRepo{
		fakeReadRepo: fakeReadRepo{career: app.Totals{Solved: 21, ACSubmits: 21, Submits: 42}},
	}
	svc := newStatsService(t, repo)
	got, err := svc.Statistics(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"},
		"user-1", "fortnight")
	if err != nil {
		t.Fatalf("Statistics(fortnight): %v", err)
	}
	if got.Period != "CAREER" || got.SolvedProblems != 21 {
		t.Fatalf("未知 period = %q/%d，want CAREER/21（契约枚举之外归一成 CAREER）", got.Period, got.SolvedProblems)
	}
}

// TestStatisticsAvailabilityDeclaresLeetCode covers the capability declaration:
// LeetCode is listed as excluded instead of being reported as zero.
func TestStatisticsAvailabilityDeclaresLeetCode(t *testing.T) {
	repo := &statsRepo{fakeReadRepo: fakeReadRepo{career: app.Totals{Solved: 21, ACSubmits: 21, Submits: 42}}}
	svc := newStatsService(t, repo)
	got, err := svc.Statistics(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"},
		"user-1", "career")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if !got.Availability.SubmitHistoryAvailable || !got.Availability.ACDetailAvailable {
		t.Fatalf("availability = %+v，want 流水平台完整", got.Availability)
	}
	if len(got.Availability.ExcludedPlatforms) != 1 || got.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("excluded_platforms = %v，want [LEETCODE]", got.Availability.ExcludedPlatforms)
	}
}

// TestStatisticsRejectsOtherUsers pins the authorization floor: a student can only
// read their own three numbers.
func TestStatisticsRejectsOtherUsers(t *testing.T) {
	repo := &statsRepo{fakeReadRepo: fakeReadRepo{career: app.Totals{Solved: 21}}}
	svc := newStatsService(t, repo)
	_, err := svc.Statistics(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"},
		"user-2", "career")
	if err == nil {
		t.Fatalf("reading another user's statistics must be refused")
	}
}

// TestPlatformsObservedAtOnlyForSnapshotPlatforms covers the split the three-metric
// model implies: observed_at exists only where a snapshot exists (LeetCode), while
// a bound complete-stream platform carries the three numbers and a null timestamp.
func TestPlatformsObservedAtOnlyForSnapshotPlatforms(t *testing.T) {
	observedAt := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	repo := &fakeReadRepo{
		stats: []app.PlatformStatRow{
			{Platform: "CODEFORCES", Solved: 7, ACSubmits: 7, Submits: 10},
			{Platform: "LEETCODE", Solved: 12, ACSubmits: 12, Submits: 30},
		},
		observed: map[string]time.Time{"LEETCODE": observedAt},
	}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: shanghaiNow},
		fakeBoundPlatforms{codes: []string{"CODEFORCES", "LEETCODE", "NOWCODER"}})
	rows, err := svc.Platforms(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"}, "user-1")
	if err != nil {
		t.Fatalf("Platforms: %v", err)
	}
	byPlatform := make(map[string]app.PlatformRow, len(rows))
	for _, row := range rows {
		byPlatform[row.Platform] = row
	}
	cf := byPlatform["CODEFORCES"]
	if !cf.Bound || cf.Solved == nil || *cf.Solved != 7 || cf.ObservedAt != nil {
		t.Fatalf("CODEFORCES = %+v，want bound/7 且 observed_at=null（流水平台没有快照）", cf)
	}
	lc := byPlatform["LEETCODE"]
	if !lc.Bound || lc.ObservedAt == nil || !lc.ObservedAt.Equal(observedAt) {
		t.Fatalf("LEETCODE = %+v，want bound 且 observed_at=%s", lc, observedAt)
	}
	// 绑定但没有任何事实（NOWCODER 没有视图行）：三数是 0，不是 null。
	nc := byPlatform["NOWCODER"]
	if !nc.Bound || nc.Solved == nil || *nc.Solved != 0 || nc.ACSubmits == nil || *nc.ACSubmits != 0 ||
		nc.Submits == nil || *nc.Submits != 0 {
		t.Fatalf("NOWCODER = %+v，want 已绑定无数据的 0/0/0（不是 null）", nc)
	}
}
