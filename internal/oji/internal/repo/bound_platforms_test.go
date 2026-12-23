package repo

// B1（bound 判定，《用户与登录》）：平台维度的 bound 是「有可同步的账号」——
// 服务端绑定（oj.platform_accounts）或生效中的插件授权（oj.plugin_authorizations）。
// 插件链路从不写 platform_accounts，所以只看绑定表会把插件-only 用户判成未绑定，
// 洛谷 / QOJ 三数被置 null（本轮重构要修的用户可见症状）。
//
// 这些用例锁纯判定（不需要 PG）：授权-only 用户 bound=true；已撤销 / 过期 /
// 未生效（PENDING）授权不算；同一平台两处都有只出现一次。SQL 取数链路（真实表）
// 由 CI 上的 L3 / L5 覆盖。

import (
	"slices"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
)

func boundTimePtr(value time.Time) *time.Time { return &value }

func TestBoundPlatformsCountsSyncablePluginAuthorization(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	live := app.PluginAuthorization{
		Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: boundTimePtr(now.Add(24 * time.Hour)),
	}
	expired := app.PluginAuthorization{
		Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: boundTimePtr(now.Add(-time.Second)),
	}
	revoked := app.PluginAuthorization{
		Platform: "LUOGU", Status: "REVOKED",
		ExpiresAt: boundTimePtr(now.Add(24 * time.Hour)), RevokedAt: boundTimePtr(now.Add(-time.Hour)),
	}
	revokedActive := live
	revokedActive.RevokedAt = boundTimePtr(now.Add(-time.Hour))
	pending := app.PluginAuthorization{Platform: "LUOGU", Status: "PENDING"}
	noExpiry := app.PluginAuthorization{Platform: "LUOGU", Status: "ACTIVE"}
	qojLive := app.PluginAuthorization{
		Platform: "QOJ", Status: "ACTIVE", ExpiresAt: boundTimePtr(now.Add(time.Hour)),
	}

	cases := []struct {
		name           string
		accounts       []app.Account
		authorizations []app.PluginAuthorization
		want           []string
	}{
		{
			name:           "authorization-only user is bound",
			authorizations: []app.PluginAuthorization{live}, want: []string{"LUOGU"},
		},
		{
			name:           "expired authorization is not bound",
			authorizations: []app.PluginAuthorization{expired}, want: []string{},
		},
		{
			name:           "revoked authorization is not bound",
			authorizations: []app.PluginAuthorization{revoked}, want: []string{},
		},
		{
			name:           "revoked_at without a status flip is not bound",
			authorizations: []app.PluginAuthorization{revokedActive}, want: []string{},
		},
		{
			name:           "pending authorization is not bound",
			authorizations: []app.PluginAuthorization{pending}, want: []string{},
		},
		{
			name:           "active without expiry fails closed",
			authorizations: []app.PluginAuthorization{noExpiry}, want: []string{},
		},
		{
			name:     "server binding still counts",
			accounts: []app.Account{{Platform: "CODEFORCES"}}, want: []string{"CODEFORCES"},
		},
		{
			name:           "legacy plugin account plus live authorization is bound once",
			accounts:       []app.Account{{Platform: "LUOGU"}},
			authorizations: []app.PluginAuthorization{live}, want: []string{"LUOGU"},
		},
		{
			name:     "legacy plugin account without live authorization is not bound",
			accounts: []app.Account{{Platform: "LUOGU"}}, want: []string{},
		},
		{
			name:     "plugin platform server-style account row alone is not bound",
			accounts: []app.Account{{Platform: "QOJ"}}, want: []string{},
		},
		{
			name:     "server platform never derives bound from plugin-style facts",
			accounts: []app.Account{{Platform: "ATCODER"}}, want: []string{},
		},
		{
			name:           "result follows canonical catalogue order",
			accounts:       []app.Account{{Platform: "QOJ"}, {Platform: "CODEFORCES"}},
			authorizations: []app.PluginAuthorization{live, qojLive}, want: []string{"CODEFORCES", "LUOGU", "QOJ"},
		},
		{
			name:           "two plugin platforms in catalogue order",
			authorizations: []app.PluginAuthorization{qojLive, live}, want: []string{"LUOGU", "QOJ"},
		},
		{
			name: "nothing bound", want: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := boundPlatforms(tc.accounts, tc.authorizations, now)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("boundPlatforms() = %v，want %v", got, tc.want)
			}
		})
	}
}
