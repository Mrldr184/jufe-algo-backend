package app

// Team statistics (W3b-02, 08 §1.2 team_stats + §4 #3).
//
// Data path: TEAM identity/membership comes from the TEAM domain; per-member AC
// and this-week AC come from the ranking read model (RankTeam SQL) so the numbers
// are identical to the ranking口径 — no second aggregation logic here.

import (
	"context"
	"time"

	"jufe-algo/internal/platform/problem"
)

// TeamBrief is the minimal team projection needed by stats.
type TeamBrief struct {
	ID     string
	Name   string
	Status string // ACTIVE / DISBANDED
}

// TeamLookup resolves a team by id.
//
// TODO(W3): when internal/team/app lands, wire TEAM's Reader here; until then the
// repo implementation reads one row through the ADR-019 whitelist.
type TeamLookup interface {
	TeamBrief(ctx context.Context, teamID string) (TeamBrief, bool, error)
}

// TeamStatistics is the API projection (contract TeamStatistics).
type TeamStatistics struct {
	TeamID        string
	TeamName      string
	Members       int
	TotalAC       int
	WeekAC        int
	AvgAC         float64
	ActiveMembers int
}

// TeamRanking is the narrow slice of RankingRepo used here (easier to fake).
type TeamRanking interface {
	RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]RankSourceRow, error)
}

// TeamStatsService computes team summary statistics.
type TeamStatsService struct {
	teams   TeamLookup
	ranking TeamRanking
	clock   Clock
}

// NewTeamStatsService wires the team stats service.
func NewTeamStatsService(teams TeamLookup, ranking TeamRanking, clock Clock) *TeamStatsService {
	return &TeamStatsService{teams: teams, ranking: ranking, clock: clock}
}

// Statistics returns the team summary; unknown team -> NOT_FOUND.
//
// 口径（与排行榜同源）:
//   - members: RankTeam 返回的合格成员行数（排行资格 = ACTIVE/未删/非教师/非测试号）；
//   - total_ac / week_ac: 行 Score（生涯 AC，含力扣 GREATEST）与 WeekScore（本周 AC，
//     distinct(platform, problem_key)，排除力扣）求和；
//   - avg_ac: total_ac / members（members=0 时为 0）；
//   - active_members: 本周有提交的成员数，窗口为上海时区周一 00:00 起。
//     ASSUMPTION (test-locked, see .tmp/w3/TEAM-STATS-FIXTURES.md §4-1): 08 only says
//     "本周活跃" and does not define it; this implementation deliberately uses
//     "本周有提交" (LastSubmit), NOT "本周有 AC", so late-week submissions still
//     count as active. Changing this requires updating the fixture contract.
func (s *TeamStatsService) Statistics(ctx context.Context, teamID string) (TeamStatistics, error) {
	brief, ok, err := s.teams.TeamBrief(ctx, teamID)
	if err != nil {
		return TeamStatistics{}, err
	}
	if !ok {
		return TeamStatistics{}, problem.ErrNotFound("团队不存在。")
	}
	now := s.clock.Now()
	weekStart := shanghaiWeekStart(now)
	rows, err := s.ranking.RankTeam(ctx, teamID, "life", weekStart, now)
	if err != nil {
		return TeamStatistics{}, err
	}
	stats := TeamStatistics{TeamID: brief.ID, TeamName: brief.Name, Members: len(rows)}
	for _, row := range rows {
		stats.TotalAC += int(row.Score)
		stats.WeekAC += int(row.WeekScore)
		if row.LastSubmit != nil && !row.LastSubmit.Before(weekStart) {
			stats.ActiveMembers++
		}
	}
	if stats.Members > 0 {
		stats.AvgAC = float64(stats.TotalAC) / float64(stats.Members)
	}
	return stats, nil
}

// shanghaiWeekStart returns Monday 00:00 Asia/Shanghai as a UTC instant.
func shanghaiWeekStart(now time.Time) time.Time {
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	local := now.In(shanghai)
	weekday := int(local.Weekday())
	if weekday == 0 {
		weekday = 7 // Sunday belongs to the week starting the previous Monday
	}
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, shanghai).
		AddDate(0, 0, -(weekday - 1))
	return start.UTC()
}
