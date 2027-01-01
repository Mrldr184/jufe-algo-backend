package app

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
)

func TestZeroFillDailySeries(t *testing.T) {
	t.Parallel()
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	end := time.Date(2026, 12, 8, 23, 0, 0, 0, shanghai)
	counts := map[string]int{"2026-12-08": 3, "2026-12-06": 1}
	active := map[string]int{"2026-12-08": 2}
	series := ZeroFillDailySeries(end, 365, counts, active)
	if len(series.Points) != 365 {
		t.Fatalf("points = %d, want 365", len(series.Points))
	}
	last := series.Points[len(series.Points)-1]
	if last.Date != "2026-12-08" || last.AC != 3 || last.ActiveUsers != 2 {
		t.Fatalf("last point = %+v", last)
	}
	if first := series.Points[0]; first.Date != "2025-12-09" {
		t.Fatalf("first point = %+v, want 2025-12-09", first)
	}
	if series.Points[362].Date != "2026-12-06" || series.Points[362].AC != 1 {
		t.Fatalf("2026-12-06 point = %+v", series.Points[362])
	}
	if series.Availability.IncludesAggregateOnly || len(series.Availability.ExcludedPlatforms) != 1 ||
		series.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("availability = %+v", series.Availability)
	}
}

func TestSummarizeClass(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	weekStart := shanghaiWeekStart(now)
	lastWeek := now.AddDate(0, 0, -10)
	rows := []RankSourceRow{
		{Score: 100, WeekScore: 5, LastSubmit: &now},
		{Score: 50, WeekScore: 0, LastSubmit: &lastWeek},
	}
	summary := SummarizeClass(rows, weekStart)
	if summary.Members != 2 || summary.TotalAC != 150 || summary.WeekAC != 5 ||
		summary.AvgAC != 75 || summary.ActiveMembers != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	empty := SummarizeClass(nil, weekStart)
	if empty.Members != 0 || empty.AvgAC != 0 {
		t.Fatalf("empty summary = %+v", empty)
	}
}

type fakeClassSource struct {
	brief   ClassBrief
	ok      bool
	members []string
}

func (f fakeClassSource) ClassBrief(context.Context, string) (ClassBrief, bool, error) {
	return f.brief, f.ok, nil
}

func (f fakeClassSource) ListClassMembers(context.Context, string, string) ([]string, error) {
	return f.members, nil
}

type fakeClassRanking struct{ rows []RankSourceRow }

func (f fakeClassRanking) RankClass(context.Context, string, string, time.Time, time.Time) ([]RankSourceRow, error) {
	return f.rows, nil
}

type fakeClassStatsRepo struct {
	daily []DailyActivity
	teams []TeamBrief
}

func (f fakeClassStatsRepo) ClassDailyActivity(context.Context, string, string, time.Time, time.Time) ([]DailyActivity, error) {
	return f.daily, nil
}

func (f fakeClassStatsRepo) ClassLeaderTeams(context.Context, string, string) ([]TeamBrief, error) {
	return f.teams, nil
}

func TestClassStatisticsSummary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	source := fakeClassSource{brief: ClassBrief{ID: "c1", Name: "软件工程251", Type: "ADMIN", Status: "ACTIVE"}, ok: true, members: []string{"u1"}}
	repo := fakeClassStatsRepo{
		daily: []DailyActivity{{Date: "2026-12-08", AC: 3, ActiveUsers: 2}},
		teams: []TeamBrief{{ID: "t1", Name: "队伍A", Status: "ACTIVE"}},
	}
	service := NewClassStatisticsService(source,
		fakeClassRanking{rows: []RankSourceRow{{UserID: "u1", Username: "u1", Name: "张三", Role: "STUDENT", Score: 10, WeekScore: 2, LastSubmit: &now}}},
		fakeTeamRanking{rows: []RankSourceRow{{Score: 4, WeekScore: 1, LastSubmit: &now}}},
		repo, clock.NewFixed(now))
	data, err := service.Statistics(context.Background(), "c1")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if data.Brief.Name != "软件工程251" || data.Summary.Members != 1 || data.Summary.TotalAC != 10 {
		t.Fatalf("data = %+v", data)
	}
	if len(data.MemberRows) != 1 || data.MemberRows[0].Rank != 1 {
		t.Fatalf("member rows = %+v", data.MemberRows)
	}
	if len(data.Daily) != 365 || data.Daily[363].AC != 3 {
		t.Fatalf("daily points = %d", len(data.Daily))
	}
	if len(data.Teams) != 1 || data.Teams[0].TeamName != "队伍A" || data.Teams[0].TotalAC != 4 {
		t.Fatalf("teams = %+v", data.Teams)
	}
	missing := NewClassStatisticsService(fakeClassSource{ok: false}, fakeClassRanking{}, fakeTeamRanking{}, fakeClassStatsRepo{}, clock.NewFixed(now))
	if _, err := missing.Statistics(context.Background(), "missing"); err == nil {
		t.Fatal("missing class accepted")
	}
}
