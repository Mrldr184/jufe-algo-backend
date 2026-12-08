package ojdata

// TeamStatsOJDHandler re-exports the team statistics operation for cmd/server.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
)

// TeamStatsOJDHandler implements GET /api/teams/{id}/statistics.
type TeamStatsOJDHandler struct {
	inner *ojdatahttp.TeamStatsHandler
}

// GetTeamStatistics implements the contract operation.
func (h *TeamStatsOJDHandler) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return h.inner.GetTeamStatistics(ctx, request)
}
