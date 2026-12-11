package repo

// 绑定关系（bound）判定（08 §2.6 / §2.9-6）：用户在某平台有「可同步的账号」=
// 服务端绑定（oj.platform_accounts）或生效中的浏览器插件授权（oj.plugin_authorizations）。
// 洛谷 / QOJ 只走插件链路，授权与插件同步从不写 platform_accounts；只看绑定表会把
// 插件用户判成未绑定，OJD 平台统计的三数随之变 null（本轮重构要修的用户可见症状）。
//
// 解绑（08 §2.6-3）在同一事务里删 platform_accounts 与插件四表，撤销授权或令牌
// 过期也会让该平台退出 bound；本判定只读事实，不新增状态。

import (
	"context"
	"fmt"
	"slices"
	"time"

	"jufe-algo/internal/oji/app"
)

// ListBoundPlatforms returns the user's bound platform codes ordered by platform
// (the OJD /statistics/platforms bound flag is decided here, never by "has data").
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

// boundPlatforms is the pure bound relation: the union of server-side bindings and
// plugin authorizations that are still syncable at now, deduplicated and sorted.
func boundPlatforms(accounts []app.Account, authorizations []app.PluginAuthorization,
	now time.Time) []string {
	platforms := make([]string, 0, len(accounts)+len(authorizations))
	for _, account := range accounts {
		platforms = append(platforms, account.Platform)
	}
	for _, authorization := range authorizations {
		if authorization.Syncable(now) {
			platforms = append(platforms, authorization.Platform)
		}
	}
	slices.Sort(platforms)
	return slices.Compact(platforms)
}
