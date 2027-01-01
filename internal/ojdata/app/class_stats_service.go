package app

// Class statistics assembler (task-63 contract): summary + members + 365-day
// daily series + this-class teams. Everything is assembled from the ranking read
// model (RankClass/RankTeam) and one scoped daily query — no second口径.

import (
	"context"
	"time"

	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
)

// DailyActivity is one Shanghai day of class activity.
type DailyActivity struct {
	Date        string // 2006-01-02 (Asia/Shanghai)
	AC          int    // distinct (platform, problem_key) AC, LeetCode excluded
	ActiveUsers int    // distinct submitters that day (complete-stream platforms)
}

// ClassMember is one member row (no student_id/email, 《权限与可见性》).
type ClassMember struct {
	UserID       string
	Username     string
	Name         string
	Role         string
	Rank         int
	TotalAC      int
	WeekAC       int
	LastSubmitAt *time.Time
}

// ClassTeamStat is one ACTIVE team led by a member of this class.
type ClassTeamStat struct {
	TeamID   string
	TeamName string
	Members  int
	TotalAC  int
	WeekAC   int
	AvgAC    float64
}

// ClassStatisticsData is the assembled payload for the HTTP adapter.
type ClassStatisticsData struct {
	Brief      ClassBrief
	Members    int
	Summary    ClassSummary
	MemberRows []ClassMember
	Daily      []DailyActivity
	Teams      []ClassTeamStat
}

// ClassStatsRepo is the scoped read port for class statistics.
type ClassStatsRepo interface {
	// ClassDailyActivity groups submissions of the class members by Shanghai day.
	ClassDailyActivity(ctx context.Context, classID, classType string, from, to time.Time) ([]DailyActivity, error)
	// ClassLeaderTeams lists ACTIVE teams whose leader belongs to the class.
	ClassLeaderTeams(ctx context.Context, classID, classType string) ([]TeamBrief, error)
}

// ClassTeamRanking is the batch ranking read class statistics needs.
//
// One class detail page resolves every leader team at once; calling RankTeam in a
// loop made the page O(teams) SQL round trips (a 250-student class has 25 leader
// teams, each a full ranking CTE).
type ClassTeamRanking interface {
	RankTeams(ctx context.Context, scopeIDs []string, period string, weekStart, now time.Time) (map[string][]RankSourceRow, error)
}

// ClassStatisticsService assembles class statistics.
type ClassStatisticsService struct {
	classes ClassMemberSource
	ranking ClassRanking
	teams   ClassTeamRanking
	repo    ClassStatsRepo
	clock   clock.Clock
}

// NewClassStatisticsService wires the class statistics service.
func NewClassStatisticsService(classes ClassMemberSource, ranking ClassRanking, teams ClassTeamRanking, repo ClassStatsRepo, clock clock.Clock) *ClassStatisticsService {
	return &ClassStatisticsService{classes: classes, ranking: ranking, teams: teams, repo: repo, clock: clock}
}

// Statistics assembles the whole class payload.
func (s *ClassStatisticsService) Statistics(ctx context.Context, classID string) (ClassStatisticsData, error) {
	brief, ok, err := s.classes.ClassBrief(ctx, classID)
	if err != nil {
		return ClassStatisticsData{}, err
	}
	if !ok {
		return ClassStatisticsData{}, problem.ErrNotFound("班级不存在。")
	}
	now := s.clock.Now()
	weekStart := shanghaiWeekStart(now)
	rows, err := s.ranking.RankClass(ctx, brief.ID, "life", weekStart, now)
	if err != nil {
		return ClassStatisticsData{}, err
	}
	summary := SummarizeClass(rows, weekStart)
	data := ClassStatisticsData{Brief: brief, Members: summary.Members, Summary: summary}
	data.MemberRows = make([]ClassMember, 0, len(rows))
	for i, row := range rows {
		data.MemberRows = append(data.MemberRows, ClassMember{
			UserID: row.UserID, Username: row.Username, Name: row.Name, Role: row.Role,
			Rank: i + 1, TotalAC: int(row.Score), WeekAC: int(row.WeekScore),
			LastSubmitAt: row.LastSubmit,
		})
	}
	from := now.AddDate(0, 0, -364)
	daily, err := s.repo.ClassDailyActivity(ctx, brief.ID, brief.Type, from, now)
	if err != nil {
		return ClassStatisticsData{}, err
	}
	counts := make(map[string]int, len(daily))
	active := make(map[string]int, len(daily))
	for _, day := range daily {
		counts[day.Date] = day.AC
		active[day.Date] = day.ActiveUsers
	}
	series := ZeroFillDailySeries(now, 365, counts, active)
	for _, point := range series.Points {
		data.Daily = append(data.Daily, DailyActivity{Date: point.Date, AC: point.AC, ActiveUsers: point.ActiveUsers})
	}
	teams, err := s.repo.ClassLeaderTeams(ctx, brief.ID, brief.Type)
	if err != nil {
		return ClassStatisticsData{}, err
	}
	teamRowsByID, err := s.leaderTeamRanking(ctx, teams, weekStart, now)
	if err != nil {
		return ClassStatisticsData{}, err
	}
	for _, team := range teams {
		stat := SummarizeClass(teamRowsByID[team.ID], weekStart)
		data.Teams = append(data.Teams, ClassTeamStat{
			TeamID: team.ID, TeamName: team.Name, Members: stat.Members,
			TotalAC: stat.TotalAC, WeekAC: stat.WeekAC, AvgAC: stat.AvgAC,
		})
	}
	return data, nil
}

// leaderTeamRanking resolves every leader team in ONE batch query.
//
// The per-team result must stay byte-identical to RankTeam: the batch SQL keeps
// the same CTEs, filters and ordering, only the team predicate becomes a list.
func (s *ClassStatisticsService) leaderTeamRanking(ctx context.Context, teams []TeamBrief,
	weekStart, now time.Time) (map[string][]RankSourceRow, error) {
	if len(teams) == 0 {
		return map[string][]RankSourceRow{}, nil
	}
	teamIDs := make([]string, 0, len(teams))
	for _, team := range teams {
		teamIDs = append(teamIDs, team.ID)
	}
	return s.teams.RankTeams(ctx, teamIDs, "life", weekStart, now)
}
