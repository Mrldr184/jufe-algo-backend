package ojdata

// ClassStatsOJDHandler re-exports the class statistics operation for cmd/server.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
)

// ClassStatsOJDHandler implements GET /api/classes/{id}/statistics.
type ClassStatsOJDHandler struct {
	inner *ojdatahttp.ClassStatsHandler
}

// GetClassStatistics implements the contract operation.
func (h *ClassStatsOJDHandler) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return h.inner.GetClassStatistics(ctx, request)
}
