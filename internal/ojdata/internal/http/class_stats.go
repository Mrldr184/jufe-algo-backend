package http

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata/app"
)

// Class statistics HTTP adapter (GET /api/classes/{id}/statistics).

// ClassStatsHandler implements the class statistics operation.
type ClassStatsHandler struct {
	stats *app.ClassStatisticsService
}

// NewClassStatsHandler wires the class statistics handler.
func NewClassStatsHandler(stats *app.ClassStatisticsService) *ClassStatsHandler {
	return &ClassStatsHandler{stats: stats}
}

// GetClassStatistics implements GET /api/classes/{id}/statistics.
func (h *ClassStatsHandler) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	if _, err := requestPrincipal(ctx); err != nil {
		return nil, err
	}
	data, err := h.stats.Statistics(ctx, request.Id.String())
	if err != nil {
		return nil, err
	}
	response, err := buildClassStatistics(data)
	if err != nil {
		return nil, err
	}
	return privateapi.GetClassStatistics200JSONResponse(*response), nil
}

// buildClassStatistics assembles the contract response from the service data.
func buildClassStatistics(data app.ClassStatisticsData) (*privateapi.ClassStatistics, error) {
	classID, err := uuid.Parse(data.Brief.ID)
	if err != nil {
		return nil, err
	}
	members, err := mapClassMembers(data.MemberRows)
	if err != nil {
		return nil, err
	}
	daily, err := mapClassDaily(data.Daily)
	if err != nil {
		return nil, err
	}
	teams, err := mapClassTeams(data.Teams)
	if err != nil {
		return nil, err
	}
	active := data.Summary.ActiveMembers
	// The daily series carries the complete non-LeetCode AC detail (only LeetCode
	// is excluded), so ac_detail_available must be true and exclude LEETCODE
	// explicitly — the same availability semantics as personal statistics
	// (《统计怎么算》 力扣例外).
	availability := privateapi.StatisticsAvailability{
		AcDetailAvailable: true, SubmitHistoryAvailable: true,
		ExcludedPlatforms: mapPlatformCodes(ojcatalog.AggregateOnlyCodes()),
	}
	return &privateapi.ClassStatistics{
		ClassId:       openapi_types.UUID(classID),
		ClassName:     data.Brief.Name,
		MemberCount:   data.Summary.Members,
		TotalAc:       data.Summary.TotalAC,
		WeekAc:        data.Summary.WeekAC,
		AvgAc:         float32(data.Summary.AvgAC),
		ActiveMembers: &active,
		Members:       &members,
		DailySeries:   &daily,
		Teams:         &teams,
		Availability:  &availability,
	}, nil
}

// mapClassMembers maps member rows (rank comes from the ranking SQL order).
func mapClassMembers(rows []app.ClassMember) ([]privateapi.ClassMemberRow, error) {
	members := make([]privateapi.ClassMemberRow, 0, len(rows))
	for _, member := range rows {
		uid, err := uuid.Parse(member.UserID)
		if err != nil {
			return nil, err
		}
		members = append(members, privateapi.ClassMemberRow{
			UserId:       openapi_types.UUID(uid),
			Username:     member.Username,
			Name:         member.Name,
			Role:         privateapi.UserRole(member.Role),
			Rank:         member.Rank,
			TotalAc:      member.TotalAC,
			WeekAc:       member.WeekAC,
			LastSubmitAt: member.LastSubmitAt,
		})
	}
	return members, nil
}

// mapClassDaily maps the fixed 365-point Shanghai-date series.
func mapClassDaily(points []app.DailyActivity) ([]privateapi.DailyActivityPoint, error) {
	daily := make([]privateapi.DailyActivityPoint, 0, len(points))
	for _, point := range points {
		date, err := time.Parse("2006-01-02", point.Date)
		if err != nil {
			return nil, err
		}
		daily = append(daily, privateapi.DailyActivityPoint{
			Date: openapi_types.Date{Time: date}, Ac: point.AC, ActiveUsers: point.ActiveUsers,
		})
	}
	return daily, nil
}

// mapClassTeams maps this-class ACTIVE teams and their summaries.
func mapClassTeams(stats []app.ClassTeamStat) ([]privateapi.ClassTeamSummary, error) {
	teams := make([]privateapi.ClassTeamSummary, 0, len(stats))
	for _, team := range stats {
		teamID, err := uuid.Parse(team.TeamID)
		if err != nil {
			return nil, err
		}
		avg := float32(team.AvgAC)
		teams = append(teams, privateapi.ClassTeamSummary{
			TeamId:   openapi_types.UUID(teamID),
			TeamName: team.TeamName,
			Members:  team.Members,
			TotalAc:  team.TotalAC,
			WeekAc:   team.WeekAC,
			AvgAc:    &avg,
		})
	}
	return teams, nil
}

// Team statistics HTTP adapter (GET /api/teams/{id}/statistics).

// TeamStatsHandler implements the team statistics operation.
type TeamStatsHandler struct {
	stats *app.TeamStatsService
}

// NewTeamStatsHandler wires the team stats handler.
func NewTeamStatsHandler(stats *app.TeamStatsService) *TeamStatsHandler {
	return &TeamStatsHandler{stats: stats}
}

// GetTeamStatistics implements GET /api/teams/{id}/statistics.
func (h *TeamStatsHandler) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	if _, err := requestPrincipal(ctx); err != nil {
		return nil, err
	}
	stats, err := h.stats.Statistics(ctx, request.Id.String())
	if err != nil {
		return nil, err
	}
	teamID, err := uuid.Parse(stats.TeamID)
	if err != nil {
		return nil, err
	}
	active := stats.ActiveMembers
	return privateapi.GetTeamStatistics200JSONResponse(privateapi.TeamStatistics{
		TeamId:        openapi_types.UUID(teamID),
		TeamName:      stats.TeamName,
		Members:       stats.Members,
		TotalAc:       stats.TotalAC,
		WeekAc:        stats.WeekAC,
		AvgAc:         float32(stats.AvgAC),
		ActiveMembers: &active,
	}), nil
}
