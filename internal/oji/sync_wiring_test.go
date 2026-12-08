package oji_test

// 服务端抓取平台的注册清单（08 §2.6-4：服务端只抓 CF/AtCoder/NowCoder/力扣）。
//
// 这条用例的价值在合并期：fetcher 包各自独立落地，注册是唯一把它们接进管线的动作，
// 漏一个平台不会编译失败，只会让该平台的作业永远 FETCHER_UNAVAILABLE。

import (
	"testing"

	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
)

// serverScrapePlatforms is the 08 §2.6-4 server-side list (slugs 洛谷/QOJ 仅插件).
var serverScrapePlatforms = []string{"CODEFORCES", "ATCODER", "NOWCODER", "LEETCODE"}

// TestServerFetchersCoverEveryServerScrapePlatform asserts every server-scrapable
// platform resolves to a fetcher and no plugin-only platform sneaks in.
func TestServerFetchersCoverEveryServerScrapePlatform(t *testing.T) {
	registry := app.NewFetcherRegistry(oji.ServerFetchers()...)
	for _, platform := range serverScrapePlatforms {
		if _, ok := registry.Lookup(platform); !ok {
			t.Fatalf("platform %s has no server-side fetcher registered", platform)
		}
	}
	if len(registry) != len(serverScrapePlatforms) {
		t.Fatalf("registry size = %d, want %d (only %v)",
			len(registry), len(serverScrapePlatforms), serverScrapePlatforms)
	}
	for _, pluginOnly := range []string{"LUOGU", "QOJ"} {
		if _, ok := registry.Lookup(pluginOnly); ok {
			t.Fatalf("plugin-only platform %s must not have a server-side fetcher", pluginOnly)
		}
	}
}
