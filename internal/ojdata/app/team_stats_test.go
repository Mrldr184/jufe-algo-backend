package app

import (
	"context"
	"testing"
	"time"
)

type fakeTeamLookup struct {
	brief TeamBrief
	ok    bool
}

func (f fakeTeamLookup) TeamBrief(context.Context, string) (TeamBrief, bool, error) {
	return f.brief, f.ok, nil
}

type fakeTeamRanking struct{ rows []RankSourceRow }

func (f fakeTeamRanking) RankTeam(context.Context, string, string, time.Time, time.Time) ([]RankSourceRow, error) {
	return f.rows, nil
}

// RankTeams satisfies ClassTeamRanking; the batch result maps every requested id
// to the fixture rows so class-statistics tests keep exercising the same numbers.
func (f fakeTeamRanking) RankTeams(_ context.Context, scopeIDs []string, _ string, _ time.Time, _ time.Time) (map[string][]RankSourceRow, error) {
	out := make(map[string][]RankSourceRow, len(scopeIDs))
	for _, id := range scopeIDs {
		out[id] = f.rows
	}
	return out, nil
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                  { return c.now }
func (c fixedClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func TestTeamStatistics(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) // Wednesday
	weekStart := time.Date(2026, 12, 7, 0, 0, 0, 0, time.FixedZone("CST", 8*3600)).UTC()
	lastWeek := now.AddDate(0, 0, -10)
	rows := []RankSourceRow{
		{Score: 100, WeekScore: 5, LastSubmit: &now},
		{Score: 50, WeekScore: 0, LastSubmit: &lastWeek},
		{Score: 0, WeekScore: 0, LastSubmit: nil},
	}
	service := NewTeamStatsService(fakeTeamLookup{brief: TeamBrief{ID: "t1", Name: "队伍A", Status: "ACTIVE"}, ok: true},
		fakeTeamRanking{rows: rows}, fixedClock{now: now})
	stats, err := service.Statistics(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Statistics: %v", err)
	}
	if stats.TeamName != "队伍A" || stats.Members != 3 || stats.TotalAC != 150 || stats.WeekAC != 5 {
		t.Fatalf("stats = %+v", stats)
	}
	if stats.AvgAC != 50 || stats.ActiveMembers != 1 {
		t.Fatalf("avg/active = %v/%d", stats.AvgAC, stats.ActiveMembers)
	}
	_ = weekStart
}

func TestTeamStatisticsNotFoundAndEmpty(t *testing.T) {
	t.Parallel()
	now := time.Now()
	service := NewTeamStatsService(fakeTeamLookup{ok: false}, fakeTeamRanking{}, fixedClock{now: now})
	if _, err := service.Statistics(context.Background(), "missing"); err == nil {
		t.Fatal("missing team accepted")
	}
	service = NewTeamStatsService(fakeTeamLookup{brief: TeamBrief{ID: "t2", Name: "空队", Status: "ACTIVE"}, ok: true},
		fakeTeamRanking{}, fixedClock{now: now})
	stats, err := service.Statistics(context.Background(), "t2")
	if err != nil || stats.Members != 0 || stats.AvgAC != 0 || stats.TotalAC != 0 {
		t.Fatalf("empty team = %+v, %v", stats, err)
	}
}
