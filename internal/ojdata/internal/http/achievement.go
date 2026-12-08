package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/platform/problem"
)

// AchievementHandler implements the single achievement operation.
//
// It is a separate handler (not a method on Handler) so the OJD domain exposes
// GetAchievements without touching the shared handler wiring; the composition
// root embeds it next to the other domain handlers.
type AchievementHandler struct {
	service   *achievement.Service
	principal PrincipalResolver
}

// NewAchievementHandler wires the achievement handler.
func NewAchievementHandler(service *achievement.Service, principal PrincipalResolver) *AchievementHandler {
	return &AchievementHandler{service: service, principal: principal}
}

// GetAchievements implements GET /api/achievements.
func (h *AchievementHandler) GetAchievements(ctx context.Context, _ privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	principal, err := h.principal(ctx)
	if err != nil {
		return nil, err
	}
	if h.service == nil {
		return nil, problem.ErrUnavailable("成就服务未接线。")
	}
	state, err := h.service.Load(ctx, principal.UserID)
	if err != nil {
		return nil, err
	}
	items := make([]privateapi.AchievementItem, 0, len(state.Definitions))
	for _, def := range state.Definitions {
		item := privateapi.AchievementItem{Key: def.Key, Title: def.Name, Hidden: def.Hidden}
		if unlock, ok := state.Unlocks[def.Key]; ok {
			item.Unlocked = true
			item.Progress = unlock.Progress
			at := unlock.UnlockedAt
			item.UnlockedAt = &at
			source := privateapi.AchievementItemSource(unlock.Source)
			item.Source = &source
		}
		if def.Target > 0 {
			target := def.Target
			item.Target = &target
		}
		if def.Hidden && !item.Unlocked {
			// hidden + locked: never leak the condition (08 §1.3-4).
			item.Target = nil
			item.Progress = 0
		}
		items = append(items, item)
	}
	return privateapi.GetAchievements200JSONResponse(privateapi.AchievementsResponse{
		Items: items, RuleVersion: state.RuleVersionName,
	}), nil
}
