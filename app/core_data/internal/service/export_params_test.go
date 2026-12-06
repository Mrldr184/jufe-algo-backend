package service

// 导出参数归一化/白名单/错误码单测（03 §11.1 参数校验与白名单用例；不连库）。

import (
	"strings"
	"testing"
	"time"
)

func exportFixedNow() time.Time {
	return time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
}

func TestNormalizeExportQueryDefaults(t *testing.T) {
	now := exportFixedNow()
	query, err := normalizeExportQuery(&ExportRecordsRequest{}, now)
	if err != nil {
		t.Fatalf("默认参数归一化失败: %v", err)
	}
	if query.Scope != ExportScopeSelf || query.Format != ExportFormatCSV || query.UserID != 0 {
		t.Fatalf("默认 scope/format/userId = %q/%q/%d", query.Scope, query.Format, query.UserID)
	}
	if query.From != 0 || query.To != now.Unix() {
		t.Fatalf("默认时间窗口 = [%d, %d), want [0, now]", query.From, query.To)
	}
	if query.Platforms != nil {
		t.Fatalf("默认 platforms 应为 nil（全部），实际 %v", query.Platforms)
	}
	if query.OnlyAc {
		t.Fatal("默认 onlyAc 应为 false")
	}
}

func TestNormalizeExportQueryValid(t *testing.T) {
	now := exportFixedNow()
	request := &ExportRecordsRequest{
		Scope:        " USER ",
		UserID:       7,
		From:         100,
		To:           now.Unix() - 1,
		PlatformsCSV: "LuoGu, CodeForces, LuoGu,,",
		OnlyAc:       true,
		Format:       "TXT",
	}
	query, err := normalizeExportQuery(request, now)
	if err != nil {
		t.Fatalf("合法参数归一化失败: %v", err)
	}
	if query.Scope != ExportScopeUser || query.UserID != 7 || query.Format != ExportFormatTXT {
		t.Fatalf("归一化 scope/userId/format = %q/%d/%q", query.Scope, query.UserID, query.Format)
	}
	if len(query.Platforms) != 2 || query.Platforms[0] != "LuoGu" || query.Platforms[1] != "CodeForces" {
		t.Fatalf("平台去重保序 = %v", query.Platforms)
	}
	if !query.OnlyAc || query.From != 100 || query.To != now.Unix()-1 {
		t.Fatalf("onlyAc/时间窗口 = %v [%d,%d)", query.OnlyAc, query.From, query.To)
	}
}

func TestNormalizeExportQueryInvalid(t *testing.T) {
	now := exportFixedNow()
	tests := []struct {
		name    string
		request *ExportRecordsRequest
		wantSub string
	}{
		{"nil 请求", nil, "请求不能为空"},
		{"scope 非法", &ExportRecordsRequest{Scope: "all"}, "scope"},
		{"format 非法", &ExportRecordsRequest{Format: "json"}, "format"},
		{"from 负数", &ExportRecordsRequest{From: -1}, "from"},
		{"to 负数", &ExportRecordsRequest{To: -1}, "to"},
		{"to 不大于 from", &ExportRecordsRequest{From: now.Unix(), To: now.Unix()}, "to 必须大于 from"},
		{"to 超过当前时间 60 秒", &ExportRecordsRequest{To: now.Unix() + 61}, "60 秒"},
		{"scope=user 缺 userId", &ExportRecordsRequest{Scope: "user"}, "userId"},
		{"平台小写非法", &ExportRecordsRequest{PlatformsCSV: "codeforces"}, "不支持的平台"},
		{"平台别名非法", &ExportRecordsRequest{PlatformsCSV: "CF"}, "不支持的平台"},
		{"平台拼写非法", &ExportRecordsRequest{PlatformsCSV: "CodeForces,Bogus"}, "不支持的平台"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizeExportQuery(tt.request, now)
			exportErr := mustExportError(t, err, 400, tt.name)
			if exportErr.Code != ExportCodeInvalidParam || !strings.Contains(exportErr.Message, tt.wantSub) {
				t.Fatalf("400 = %+v, want 含 %q", exportErr, tt.wantSub)
			}
		})
	}
}

func TestNormalizeExportQueryFutureTolerance(t *testing.T) {
	now := exportFixedNow()
	// 客户端时钟误差 60 秒内允许（to 恰好 = now+60）。
	if _, err := normalizeExportQuery(&ExportRecordsRequest{To: now.Unix() + 60}, now); err != nil {
		t.Fatalf("to=now+60s 应允许: %v", err)
	}
}

func TestNormalizeExportQueryClassTeamAllowed(t *testing.T) {
	now := exportFixedNow()
	// class/team 在参数层允许（异步接口用），由同步接口的鉴权阶段返回 400/403。
	for _, scope := range []string{ExportScopeClass, ExportScopeTeam} {
		query, err := normalizeExportQuery(&ExportRecordsRequest{Scope: scope}, now)
		if err != nil {
			t.Fatalf("scope=%s 参数层不应拒绝: %v", scope, err)
		}
		if query.Scope != scope {
			t.Fatalf("scope = %q, want %q", query.Scope, scope)
		}
	}
}

func TestExportPlatformWhitelistExact(t *testing.T) {
	want := []string{"CodeForces", "AtCoder", "NowCoder", "LuoGu", "QOJ", "LeetCode"}
	if len(exportPlatformWhitelist) != len(want) {
		t.Fatalf("平台白名单长度 = %d, want %d", len(exportPlatformWhitelist), len(want))
	}
	for i, platform := range exportPlatformWhitelist {
		if string(platform) != want[i] {
			t.Fatalf("平台白名单[%d] = %q, want %q", i, platform, want[i])
		}
	}
	// 每个合法枚举都可被解析，大小写/别名不可。
	for _, platform := range want {
		if _, ok := exactExportPlatform(platform); !ok {
			t.Fatalf("合法平台 %q 未被识别", platform)
		}
	}
	for _, invalid := range []string{"codeforces", "CF", "leetcodes", "", "  "} {
		if _, ok := exactExportPlatform(invalid); ok {
			t.Fatalf("非法平台 %q 不应被识别", invalid)
		}
	}
}
