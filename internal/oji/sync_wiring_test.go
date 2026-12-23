package oji_test

// 服务端抓取平台的注册清单（《用户与登录》：服务端只抓 CF/NowCoder/力扣；AtCoder 改插件）。
//
// 这条用例的价值在合并期：fetcher 包各自独立落地，注册是唯一把它们接进管线的动作，
// 漏一个平台不会编译失败，只会让该平台的作业永远 FETCHER_UNAVAILABLE。

import (
	"testing"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
)

// TestServerFetchersCoverEveryServerScrapePlatform asserts every server-scrapable
// platform in ojcatalog resolves to a fetcher and no plugin-only platform sneaks in.
func TestServerFetchersCoverEveryServerScrapePlatform(t *testing.T) {
	registry := app.NewFetcherRegistry(oji.ServerFetchers()...)
	serverPlatforms := make([]string, 0, 3)
	for _, spec := range ojcatalog.All() {
		if spec.Channel != ojcatalog.ChannelServer {
			continue
		}
		serverPlatforms = append(serverPlatforms, spec.Code)
		if _, ok := registry.Lookup(spec.Code); !ok {
			t.Fatalf("platform %s has no server-side fetcher registered", spec.Code)
		}
	}
	if len(registry) != len(serverPlatforms) {
		t.Fatalf("registry size = %d, want %d (only %v)",
			len(registry), len(serverPlatforms), serverPlatforms)
	}
	for _, pluginOnly := range ojcatalog.PluginCodes() {
		if _, ok := registry.Lookup(pluginOnly); ok {
			t.Fatalf("plugin-only platform %s must not have a server-side fetcher", pluginOnly)
		}
	}
}

// TestSourceProbesTargetServerScrapePlatforms locks the freshness-probe wiring（《数据从哪里来》）：
// 探测只对真正会被服务端抓取、且暴露匿名全局窗口的平台接线（否则对外发永远用不上的请求）。
// AtCoder 已改为插件同步，不再有服务端探测；剩余服务端平台没有匿名全局窗口。
func TestSourceProbesTargetServerScrapePlatforms(t *testing.T) {
	fetchers := app.NewFetcherRegistry(oji.ServerFetchers()...)
	probes := app.NewSourceProbeRegistry(oji.ServerSourceProbes()...)
	for platform := range probes {
		if _, ok := fetchers.Lookup(platform); !ok {
			t.Fatalf("probe target %s has no server-side fetcher (the gate would waste requests)", platform)
		}
	}
	if _, ok := probes.Lookup("ATCODER"); ok {
		t.Fatal("AtCoder moved to plugin sync and must not keep a server-side freshness probe")
	}
	if len(probes) != 0 {
		t.Fatalf("wired source probes = %d, want 0 (no remaining server-scrape platform exposes an anonymous window)", len(probes))
	}
}
