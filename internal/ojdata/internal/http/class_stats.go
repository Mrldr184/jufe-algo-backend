package http

// Class statistics HTTP adapter (GET /api/classes/{id}/statistics, task-63).

import (
	"context"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
)

// ClassStatsHandler implements the class statistics operation.
type ClassStatsHandler struct {
	stats     *app.ClassStatisticsService
	principal PrincipalResolver
}

// NewClassStatsHandler wires the class statistics handler.
func NewClassStatsHandler(stats *app.ClassStatisticsService, principal PrincipalResolver) *ClassStatsHandler {
	return &ClassStatsHandler{stats: stats, principal: principal}
}

// GetClassStatistics implements GET /api/classes/{id}/statistics.
func (h *ClassStatsHandler) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	if _, err := h.principal(ctx); err != nil {
		return nil, err
	}
	data, err := h.stats.Statistics(ctx, request.Id.String())
	if err != nil {
		return nil, err
	}
	classID, err := uuid.Parse(data.Brief.ID)
	if err != nil {
		return nil, err
	}
	members := make([]privateapi.ClassMemberRow, 0, len(data.MemberRows))
	for _, member := range data.MemberRows {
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
	daily := make([]privateapi.DailyActivityPoint, 0, len(data.Daily))
	for _, point := range data.Daily {
		date, err := time.Parse("2006-01-02", point.Date)
		if err != nil {
			return nil, err
		}
		daily = append(daily, privateapi.DailyActivityPoint{
			Date: openapi_types.Date{Time: date}, Ac: point.AC, ActiveUsers: point.ActiveUsers,
		})
	}
	teams := make([]privateapi.ClassTeamSummary, 0, len(data.Teams))
	for _, team := range data.Teams {
		teamID, err := uuid.Parse(team.TeamID)
		if err != nil {
			return nil, err
		}
		avg := float32(team.AvgAC)
		teams = append(teams, privateapi.ClassTeamSummary{
			TeamId: openapi_types.UUID(teamID), TeamName: team.TeamName, Members: team.Members,
			TotalAc: team.TotalAC, WeekAc: team.WeekAC, AvgAc: &avg,
		})
	}
	active := data.Summary.ActiveMembers
	availability := privateapi.StatisticsAvailability{
		AcDetailAvailable: false, SubmitHistoryAvailable: true,
		ExcludedPlatforms: []privateapi.Platform{privateapi.Platform("LEETCODE")},
	}
	response := privateapi.ClassStatistics{
		ClassId: openapi_types.UUID(classID), ClassName: data.Brief.Name,
		MemberCount: data.Summary.Members, TotalAc: data.Summary.TotalAC,
		WeekAc: data.Summary.WeekAC, AvgAc: float32(data.Summary.AvgAC),
		ActiveMembers: &active, Members: &members, DailySeries: &daily,
		Teams: &teams, Availability: &availability,
	}
	return privateapi.GetClassStatistics200JSONResponse(response), nil
}
