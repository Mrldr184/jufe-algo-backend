package ojdata

// PrivateOJDHandler re-exports the OJD slice of the generated private interface.
//
// The HTTP adapter lives under internal/http (not importable from cmd/server), so
// the module forwards its six operations. The composition root embeds this type;
// the embedded field name (PrivateHandler) must stay unique per domain (附录 H §4-3).

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
)

// PrivateHandler implements the six OJD private operations.
type PrivateOJDHandler struct {
	inner *ojdatahttp.Handler
}

// newPrivateHandler wraps the internal HTTP adapter.
func newPrivateOJDHandler(inner *ojdatahttp.Handler) *PrivateOJDHandler {
	return &PrivateOJDHandler{inner: inner}
}

// GetSubmissions implements GET /api/submissions.
func (h *PrivateOJDHandler) GetSubmissions(ctx context.Context, request privateapi.GetSubmissionsRequestObject) (privateapi.GetSubmissionsResponseObject, error) {
	return h.inner.GetSubmissions(ctx, request)
}

// GetSubmission implements GET /api/submissions/{id}.
func (h *PrivateOJDHandler) GetSubmission(ctx context.Context, request privateapi.GetSubmissionRequestObject) (privateapi.GetSubmissionResponseObject, error) {
	return h.inner.GetSubmission(ctx, request)
}

// GetUserStatistics implements GET /api/users/{id}/statistics.
func (h *PrivateOJDHandler) GetUserStatistics(ctx context.Context, request privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	return h.inner.GetUserStatistics(ctx, request)
}

// GetUserStatisticsHeatmap implements GET /api/users/{id}/statistics/heatmap.
func (h *PrivateOJDHandler) GetUserStatisticsHeatmap(ctx context.Context, request privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	return h.inner.GetUserStatisticsHeatmap(ctx, request)
}

// GetUserStatisticsPlatforms implements GET /api/users/{id}/statistics/platforms.
func (h *PrivateOJDHandler) GetUserStatisticsPlatforms(ctx context.Context, request privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	return h.inner.GetUserStatisticsPlatforms(ctx, request)
}

// PostProblemsResolve implements POST /api/problems/resolve.
func (h *PrivateOJDHandler) PostProblemsResolve(ctx context.Context, request privateapi.PostProblemsResolveRequestObject) (privateapi.PostProblemsResolveResponseObject, error) {
	return h.inner.PostProblemsResolve(ctx, request)
}
