package ojd_test

// task-68 —— 班级/团队统计的独立验收（《统计怎么算》 class_detail/team_stats #3）。
//
// 用 fake 端口（ClassMemberSource / ClassRanking / TeamRanking / ClassStatsRepo）断言
// 用例层口径：365 点固定且按上海自然日升序、缺数据补 0、力扣用 availability 表达
// （不是画 0 线）、班内 rank 与班内榜同源、汇总=成员求和且人均=合计/人数（空班 0）。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/problem"
)

// --- fixtures ---------------------------------------------------------------

type fakeClassSource struct {
	brief   app.ClassBrief
	members []string
	found   bool
}

func (f *fakeClassSource) ClassBrief(ctx context.Context, classID string) (app.ClassBrief, bool, error) {
	return f.brief, f.found, nil
}
func (f *fakeClassSource) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return f.members, nil
}

type fakeClassRanking struct{ rows []app.RankSourceRow }

func (f *fakeClassRanking) RankClass(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	return f.rows, nil
}

type fakeTeamRanking struct {
	rows map[string][]app.RankSourceRow
}

func (f *fakeTeamRanking) RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	return f.rows[scopeID], nil
}

// RankTeams is the batch sibling of RankTeam; it returns the same rows per team.
func (f *fakeTeamRanking) RankTeams(ctx context.Context, scopeIDs []string, period string, weekStart, now time.Time) (map[string][]app.RankSourceRow, error) {
	out := make(map[string][]app.RankSourceRow, len(scopeIDs))
	for _, id := range scopeIDs {
		out[id] = f.rows[id]
	}
	return out, nil
}

type fakeClassStatsRepo struct {
	daily []app.DailyActivity
	teams []app.TeamBrief
}

func (f *fakeClassStatsRepo) ClassDailyActivity(ctx context.Context, classID, classType string, from, to time.Time) ([]app.DailyActivity, error) {
	return f.daily, nil
}
func (f *fakeClassStatsRepo) ClassLeaderTeams(ctx context.Context, classID, classType string) ([]app.TeamBrief, error) {
	return f.teams, nil
}

func fixedStatsClock(now time.Time) clock.Clock { return fixedOJDClock{now: now} }

// TestClassDailySeriesIs365FixedAscending covers 《统计怎么算》：365 点固定、按上海自然日升序、
// 缺数据补 0，且**力扣用 availability 表达**而不是画 0 线（不是用 0 冒充）。
func TestClassDailySeriesIs365FixedAscending(t *testing.T) {
	end := time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("CST", 8*3600))
	counts := map[string]int{"2026-12-08": 7, "2026-12-01": 3}
	series := app.ZeroFillDailySeries(end, 365, counts, map[string]int{"2026-12-08": 2})

	if len(series.Points) != 365 {
		t.Fatalf("points = %d, want 365（固定长度）", len(series.Points))
	}
	if series.Points[364].Date != "2026-12-08" {
		t.Fatalf("last point date = %s, want the end date 2026-12-08", series.Points[364].Date)
	}
	if series.Points[0].Date != "2025-12-09" {
		t.Fatalf("first point date = %s, want 2025-12-09（end-364d）", series.Points[0].Date)
	}
	previous := ""
	for i, point := range series.Points {
		parsed, err := time.Parse("2006-01-02", point.Date)
		if err != nil {
			t.Fatalf("point %d has invalid date %q: %v", i, point.Date, err)
		}
		if previous != "" {
			prev, _ := time.Parse("2006-01-02", previous)
			if !parsed.Equal(prev.AddDate(0, 0, 1)) {
				t.Fatalf("point %d date %s is not the day after %s（必须升序且逐日）", i, point.Date, previous)
			}
		}
		previous = point.Date
		switch point.Date {
		case "2026-12-08":
			if point.AC != 7 || point.ActiveUsers != 2 {
				t.Fatalf("end point = %+v, want ac=7 active=2", point)
			}
		case "2026-12-01":
			if point.AC != 3 {
				t.Fatalf("2026-12-01 ac = %d, want 3", point.AC)
			}
		case "2026-11-30":
			if point.AC != 0 || point.ActiveUsers != 0 {
				t.Fatalf("2026-11-30 = %+v, want 0（缺数据补 0）", point)
			}
		}
	}
	if series.Availability.IncludesAggregateOnly {
		t.Fatalf("availability must exclude aggregate-only platforms (LEETCODE)")
	}
	if len(series.Availability.ExcludedPlatforms) != 1 || series.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("excluded platforms = %v, want [LEETCODE]（力扣不画 0 线，用 availability 表达）",
			series.Availability.ExcludedPlatforms)
	}
}

// TestClassStatisticsSummaryAndRank 覆盖：成员行 rank = 班内榜顺序（同源），
// 汇总 = 成员求和，人均 = 合计/人数，空班 0（不是 NaN）。
func TestClassStatisticsSummaryAndRank(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("CST", 8*3600))
	rows := []app.RankSourceRow{
		{UserID: "u1", Username: "u1", Name: "A", Score: 100, WeekScore: 10},
		{UserID: "u2", Username: "u2", Name: "B", Score: 50, WeekScore: 5},
		{UserID: "u3", Username: "u3", Name: "C", Score: 0, WeekScore: 0},
	}
	service := app.NewClassStatisticsService(
		&fakeClassSource{brief: app.ClassBrief{ID: "c1", Name: "SE", Type: "ADMIN", Status: "ACTIVE"}, found: true},
		&fakeClassRanking{rows: rows},
		&fakeTeamRanking{},
		&fakeClassStatsRepo{},
		fixedStatsClock(now),
	)
	data, err := service.Statistics(context.Background(), "c1")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if len(data.MemberRows) != 3 {
		t.Fatalf("member rows = %d, want 3", len(data.MemberRows))
	}
	for i, row := range data.MemberRows {
		if row.Rank != i+1 {
			t.Errorf("member %s rank = %d, want %d（班内 rank 必须与班内榜同源）", row.UserID, row.Rank, i+1)
		}
	}
	if data.Summary.Members != 3 || data.Summary.TotalAC != 150 || data.Summary.WeekAC != 15 {
		t.Fatalf("summary = %+v, want members=3 total=150 week=15", data.Summary)
	}
	if data.Summary.AvgAC != 50 {
		t.Fatalf("avg = %v, want 50（合计/人数）", data.Summary.AvgAC)
	}

	// 空班：成员 0、人均 0（不得 NaN / 除零）。
	empty := app.NewClassStatisticsService(
		&fakeClassSource{brief: app.ClassBrief{ID: "c2", Type: "ADMIN", Status: "ACTIVE"}, found: true},
		&fakeClassRanking{}, &fakeTeamRanking{}, &fakeClassStatsRepo{}, fixedStatsClock(now))
	emptyData, err := empty.Statistics(context.Background(), "c2")
	if err != nil {
		t.Fatalf("empty class Statistics: %v", err)
	}
	if emptyData.Summary.Members != 0 || emptyData.Summary.TotalAC != 0 || emptyData.Summary.AvgAC != 0 {
		t.Fatalf("empty class summary = %+v, want all zero（人均 0 而非 NaN）", emptyData.Summary)
	}

	// 不存在的班级 -> NOT_FOUND。
	missing := app.NewClassStatisticsService(
		&fakeClassSource{found: false}, &fakeClassRanking{}, &fakeTeamRanking{}, &fakeClassStatsRepo{}, fixedStatsClock(now))
	if _, err := missing.Statistics(context.Background(), "nope"); err == nil {
		t.Fatalf("unknown class must be NOT_FOUND")
	} else if coded, ok := err.(*problem.Error); !ok || coded.Code != "NOT_FOUND" {
		t.Fatalf("unknown class code = %v, want NOT_FOUND", err)
	}
}

// TestClassStatisticsTeamsOnlyLeaderTeams 覆盖「teams[] 只含队长属于该班的队伍」，
// 以及队伍人均 = 合计/人数。
func TestClassStatisticsTeamsOnlyLeaderTeams(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("CST", 8*3600))
	teams := []app.TeamBrief{{ID: "t1", Name: "Team A", Status: "ACTIVE"}}
	teamRows := map[string][]app.RankSourceRow{
		"t1": {
			{UserID: "u1", Score: 40, WeekScore: 4},
			{UserID: "u2", Score: 20, WeekScore: 2},
		},
	}
	service := app.NewClassStatisticsService(
		&fakeClassSource{brief: app.ClassBrief{ID: "c1", Name: "SE", Type: "ADMIN", Status: "ACTIVE"}, found: true},
		&fakeClassRanking{}, &fakeTeamRanking{rows: teamRows},
		&fakeClassStatsRepo{teams: teams}, fixedStatsClock(now))
	data, err := service.Statistics(context.Background(), "c1")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if len(data.Teams) != 1 || data.Teams[0].TeamID != "t1" {
		t.Fatalf("teams = %+v, want only the leader's team t1", data.Teams)
	}
	if data.Teams[0].TotalAC != 60 || data.Teams[0].WeekAC != 6 || data.Teams[0].AvgAC != 30 {
		t.Fatalf("team stat = %+v, want total=60 week=6 avg=30", data.Teams[0])
	}
}

// countingTeamRanking records how class statistics reaches the ranking read port.
type countingTeamRanking struct {
	rows        map[string][]app.RankSourceRow
	batchCalls  int
	singleCalls int
}

func (f *countingTeamRanking) RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	f.singleCalls++
	return f.rows[scopeID], nil
}

func (f *countingTeamRanking) RankTeams(ctx context.Context, scopeIDs []string, period string, weekStart, now time.Time) (map[string][]app.RankSourceRow, error) {
	f.batchCalls++
	out := make(map[string][]app.RankSourceRow, len(scopeIDs))
	for _, id := range scopeIDs {
		out[id] = f.rows[id]
	}
	return out, nil
}

// TestClassStatisticsLeaderTeamsAreOneBatchCall locks the N+1 fix: a class with N
// leader teams must issue ONE RankTeams call and ZERO RankTeam calls, while the
// per-team numbers stay those of the old loop (scan the same fixture rows).
func TestClassStatisticsLeaderTeamsAreOneBatchCall(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.FixedZone("CST", 8*3600))
	teams := []app.TeamBrief{
		{ID: "t1", Name: "Team A", Status: "ACTIVE"},
		{ID: "t2", Name: "Team B", Status: "ACTIVE"},
		{ID: "t3", Name: "Team C", Status: "ACTIVE"},
	}
	ranking := &countingTeamRanking{rows: map[string][]app.RankSourceRow{
		"t1": {{UserID: "u1", Score: 40, WeekScore: 4}, {UserID: "u2", Score: 20, WeekScore: 2}},
		"t2": {{UserID: "u3", Score: 10, WeekScore: 0}},
		"t3": nil,
	}}
	service := app.NewClassStatisticsService(
		&fakeClassSource{brief: app.ClassBrief{ID: "c1", Name: "SE", Type: "ADMIN", Status: "ACTIVE"}, found: true},
		&fakeClassRanking{}, ranking,
		&fakeClassStatsRepo{teams: teams}, fixedStatsClock(now))
	data, err := service.Statistics(context.Background(), "c1")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if ranking.batchCalls != 1 || ranking.singleCalls != 0 {
		t.Fatalf("ranking calls = batch %d / single %d, want batch 1 / single 0 (N+1 regression)",
			ranking.batchCalls, ranking.singleCalls)
	}
	if len(data.Teams) != 3 {
		t.Fatalf("teams = %d, want 3", len(data.Teams))
	}
	want := []app.ClassTeamStat{
		{TeamID: "t1", TeamName: "Team A", Members: 2, TotalAC: 60, WeekAC: 6, AvgAC: 30},
		{TeamID: "t2", TeamName: "Team B", Members: 1, TotalAC: 10, WeekAC: 0, AvgAC: 10},
		{TeamID: "t3", TeamName: "Team C", Members: 0, TotalAC: 0, WeekAC: 0, AvgAC: 0},
	}
	for i := range want {
		if data.Teams[i] != want[i] {
			t.Errorf("team %d = %+v, want %+v", i, data.Teams[i], want[i])
		}
	}

	// A class with no leader team must not issue a batch query at all.
	emptyRanking := &countingTeamRanking{}
	empty := app.NewClassStatisticsService(
		&fakeClassSource{brief: app.ClassBrief{ID: "c2", Type: "ADMIN", Status: "ACTIVE"}, found: true},
		&fakeClassRanking{}, emptyRanking, &fakeClassStatsRepo{}, fixedStatsClock(now))
	if _, err := empty.Statistics(context.Background(), "c2"); err != nil {
		t.Fatalf("empty class Statistics: %v", err)
	}
	if emptyRanking.batchCalls != 0 || emptyRanking.singleCalls != 0 {
		t.Fatalf("empty class ranking calls = batch %d / single %d, want 0/0",
			emptyRanking.batchCalls, emptyRanking.singleCalls)
	}
}

// TestTeamStatisticsFromRankingRows 覆盖 team_stats：成员/合计/本周/人均来自同一 ranking 行。
func TestTeamStatisticsFromRankingRows(t *testing.T) {
	now := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	lookup := &fakeTeamLookup{brief: app.TeamBrief{ID: "t1", Name: "Team A", Status: "ACTIVE"}, found: true}
	ranking := &fakeTeamRanking{rows: map[string][]app.RankSourceRow{
		"t1": {{UserID: "u1", Score: 30}, {UserID: "u2", Score: 10}},
	}}
	service := app.NewTeamStatsService(lookup, ranking, fixedStatsClock(now))
	stats, err := service.Statistics(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Team Statistics: %v", err)
	}
	if stats.Members != 2 || stats.TotalAC != 40 || stats.AvgAC != 20 {
		t.Fatalf("team stats = %+v, want members=2 total=40 avg=20", stats)
	}
	unknown := app.NewTeamStatsService(&fakeTeamLookup{found: false}, ranking, fixedStatsClock(now))
	if _, err := unknown.Statistics(context.Background(), "nope"); err == nil {
		t.Fatalf("unknown team must be NOT_FOUND")
	}
}

type fakeTeamLookup struct {
	brief app.TeamBrief
	found bool
}

func (f *fakeTeamLookup) TeamBrief(ctx context.Context, teamID string) (app.TeamBrief, bool, error) {
	return f.brief, f.found, nil
}
