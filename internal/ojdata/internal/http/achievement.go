package http

import (
	"context"
	"log/slog"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/platform/problem"
)

// AchievementProgressReader supplies current badge progress computed on read.
//
// ojdata.achievement_unlocks only has rows for unlocked badges, so a locked badge
// has no stored progress to return; this reader supplies the real value instead
// of a meaningless 0.
type AchievementProgressReader interface {
	Progress(ctx context.Context, userID string) (map[string]int, error)
}

// AchievementHandler implements the single achievement operation.
//
// It is a separate handler (not a method on Handler) so the OJD domain exposes
// GetAchievements without touching the shared handler wiring; the composition
// root embeds it next to the other domain handlers.
type AchievementHandler struct {
	service   *achievement.Service
	progress  AchievementProgressReader
	principal PrincipalResolver
	logger    *slog.Logger
}

// NewAchievementHandler wires the achievement handler.
func NewAchievementHandler(service *achievement.Service, progress AchievementProgressReader,
	principal PrincipalResolver, logger *slog.Logger) *AchievementHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &AchievementHandler{service: service, progress: progress, principal: principal, logger: logger}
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
	current, err := h.currentProgress(ctx, principal.UserID)
	if err != nil {
		// 读时进度只是辅助数据：一条单用户查询失败不该让整个成就页 500。
		// 降级为「只显示库里的解锁值」——已解锁项本来就用库值，未解锁项回到 0。
		h.logger.WarnContext(ctx, "ojdata: achievement read-time progress unavailable, falling back to stored unlocks", "error", err)
		current = nil
	}
	items := make([]privateapi.AchievementItem, 0, len(state.Definitions))
	for _, def := range state.Definitions {
		item := privateapi.AchievementItem{Key: def.Key, Title: def.Name, Hidden: def.Hidden}
		if unlock, ok := state.Unlocks[def.Key]; ok {
			// 已解锁项只认库里的 progress：它按 GREATEST 只增（07 §3.6），
			// 用现算值覆盖会让已展示的进度倒退。
			item.Unlocked = true
			item.Progress = unlock.Progress
			at := unlock.UnlockedAt
			item.UnlockedAt = &at
			source := privateapi.AchievementItemSource(unlock.Source)
			item.Source = &source
		} else if value, ok := current[def.Key]; ok {
			item.Progress = value
		}
		if def.Target > 0 {
			target := def.Target
			item.Target = &target
		}
		if !item.Unlocked && (def.Hidden || def.Category == achievement.CategorySite) {
			// 隐藏项不泄漏条件（08 §1.3-4）。全站类的分母来自全站分布样本，
			// 单用户读路径没有这个样本，0/N 只会是假进度（附录 G §4-5）。
			item.Target = nil
			item.Progress = 0
		}
		items = append(items, item)
	}
	return privateapi.GetAchievements200JSONResponse(privateapi.AchievementsResponse{
		Items: items, RuleVersion: state.RuleVersionName,
	}), nil
}

// currentProgress treats an unwired reader as "no read-time progress".
func (h *AchievementHandler) currentProgress(ctx context.Context, userID string) (map[string]int, error) {
	if h.progress == nil {
		return nil, nil
	}
	return h.progress.Progress(ctx, userID)
}
