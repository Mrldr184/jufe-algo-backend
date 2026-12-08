package ojdata

// AchievementOJDHandler re-exports the achievement operation for cmd/server.
//
// Separate type name (not PrivateHandler) so the composition root can embed it
// beside the other OJD handler without an embedded-field collision.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
)

// AchievementOJDHandler implements GET /api/achievements.
type AchievementOJDHandler struct {
	inner *ojdatahttp.AchievementHandler
}

// GetAchievements implements the contract operation.
func (h *AchievementOJDHandler) GetAchievements(ctx context.Context, request privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return h.inner.GetAchievements(ctx, request)
}
