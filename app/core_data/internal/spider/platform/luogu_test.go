package platform

import (
	"strings"
	"testing"

	"jufe-algo/app/core_data/internal/spider"
)

// TestLuoGuServerSyncDisabled 锁死 D9：洛谷服务端抓取已下线，任何遗留调用都必须 fail-closed。
func TestLuoGuServerSyncDisabled(t *testing.T) {
	lg := &NewLuoGu{}
	if lg.Name() != spider.LuoGu {
		t.Fatalf("Name() = %q, want %q", lg.Name(), spider.LuoGu)
	}
	if _, err := lg.FetchSubmitLog(1, "123456", false); err == nil {
		t.Fatal("洛谷服务端抓取必须返回错误（已下线）")
	} else if !strings.Contains(err.Error(), spider.ErrCredentialsNotConfigured.Error()) {
		t.Fatalf("err = %v, want wrapping ErrCredentialsNotConfigured", err)
	}
}

// TestLuoGuLanguageAndStatusMapping 保护插件同步依赖的纯映射函数不回归。
func TestLuoGuLanguageAndStatusMapping(t *testing.T) {
	cases := map[int]string{1: "Pascal", 2: "C", 7: "Python 3", 27: "C++20", 34: "C++23", 999: "Others"}
	for id, want := range cases {
		if got := LuoGuLanguageName(id); got != want {
			t.Fatalf("LuoGuLanguageName(%d) = %q, want %q", id, got, want)
		}
	}
	statuses := map[int]string{12: "AC", 6: "WA", 7: "RE", 5: "TLE", 2: "CE", 4: "MLE", 3: "OLE", 99: "LuoGu:99"}
	for status, want := range statuses {
		if got := NormalizeLuoGuStatus(status); got != want {
			t.Fatalf("NormalizeLuoGuStatus(%d) = %q, want %q", status, got, want)
		}
	}
}
