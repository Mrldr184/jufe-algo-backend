package repo

// 绑定关系（bound）判定（《用户与登录》）：统一由领域纯函数 domain.EffectiveBound 决定。
// SERVER 渠道只认 platform_accounts；PLUGIN 渠道只认生效中的插件授权
// （status=ACTIVE、revoked_at IS NULL、expires_at > now）。插件渠道的历史账号行只是
// 「历史账号」展示，不再算 bound；统计/任务/概览共用同一条规则。

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// ListBoundPlatforms returns the user's effectively bound platform codes in catalogue
// order (the OJD /statistics/platforms bound flag is decided here, never by "has data").
func (r *AccountRepo) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	accounts, err := r.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := r.queries(ctx).ListPluginAuthorizationsByUser(ctx, uuidValue(userID))
	if err != nil {
		return nil, fmt.Errorf("oji: list plugin authorizations for bound platforms: %w", err)
	}
	authorizations := make([]app.PluginAuthorization, 0, len(rows))
	for _, row := range rows {
		authorizations = append(authorizations, pluginFromRow(row))
	}
	return boundPlatforms(accounts, authorizations, r.clk.Now()), nil
}

// boundPlatforms is the pure bound relation projected over the platform catalogue.
func boundPlatforms(accounts []app.Account, authorizations []app.PluginAuthorization,
	now time.Time) []string {
	accountPlatforms := make(map[string]bool, len(accounts))
	for _, account := range accounts {
		accountPlatforms[account.Platform] = true
	}
	authsByPlatform := make(map[string][]domain.PluginAuthorization, len(authorizations))
	for _, authorization := range authorizations {
		authsByPlatform[authorization.Platform] = append(authsByPlatform[authorization.Platform], authorization)
	}
	out := make([]string, 0, len(ojcatalog.All()))
	for _, spec := range ojcatalog.All() {
		if domain.EffectiveBound(spec.Channel, accountPlatforms[spec.Code], authsByPlatform[spec.Code], now) {
			out = append(out, spec.Code)
		}
	}
	return out
}
