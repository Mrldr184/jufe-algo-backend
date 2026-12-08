package http

// Team statistics HTTP adapter (GET /api/teams/{id}/statistics).

import (
	"context"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
)

// TeamStatsHandler implements the team statistics operation.
type TeamStatsHandler struct {
	stats     *app.TeamStatsService
	principal PrincipalResolver
}

// NewTeamStatsHandler wires the team stats handler.
func NewTeamStatsHandler(stats *app.TeamStatsService, principal PrincipalResolver) *TeamStatsHandler {
	return &TeamStatsHandler{stats: stats, principal: principal}
}

// GetTeamStatistics implements GET /api/teams/{id}/statistics.
func (h *TeamStatsHandler) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	if _, err := h.principal(ctx); err != nil {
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
