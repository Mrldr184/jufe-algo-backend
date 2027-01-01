package domain_test

// 插件上报账号的长度 / 空白边界与公开投影的到期边界。

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// 长度边界按 trim 后的值判定：64 可接受、65 拒绝；洛谷上限 20 位仍必须全数字；
// 内部空白（含 tab）不能被 trim 吞掉。
func TestNormalizePluginAccountBoundaries(t *testing.T) {
	valid := []struct{ platform, raw, want string }{
		{"QOJ", strings.Repeat("a", 64), strings.Repeat("a", 64)},
		{"ATCODER", "\t" + strings.Repeat("b", 64) + "\n", strings.Repeat("b", 64)},
		{"LUOGU", "00000000000000000001", "00000000000000000001"},
	}
	for _, tc := range valid {
		got, err := domain.NormalizePluginAccount(tc.platform, tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizePluginAccount(%q, %q) = (%q, %v), want %q", tc.platform, tc.raw, got, err, tc.want)
		}
	}
	invalid := []struct{ name, platform, raw string }{
		{"luogu hyphen", "LUOGU", "12-34"},
		{"luogu 21 digits", "LUOGU", strings.Repeat("1", 21)},
		{"qoj internal tab", "QOJ", "qoj\tuser"},
		{"atcoder 65 chars", "ATCODER", strings.Repeat("c", 65)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := domain.NormalizePluginAccount(tc.platform, tc.raw)
			if err == nil || got != "" {
				t.Fatalf("NormalizePluginAccount(%q, %q) = (%q, %v), want invalid", tc.platform, tc.raw, got, err)
			}
			if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
				t.Fatalf("payload = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
			}
		})
	}
}

// 到期边界：expires_at == now 已不算生效（必须严格晚于 now）。
func TestPluginAuthorizationPublicAccountRejectsExpiryBoundary(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	at := now
	auth := domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &at, Account: "123456"}
	if got, ok := auth.PublicAccount(now); ok || got != "" {
		t.Fatalf("PublicAccount at exact expiry = (%q, %v), want hidden", got, ok)
	}
}

// 公开 handle 的形态边界：64 / 20 位可公开，65 / 21 位隐藏（与 ojcatalog.PublicHandle 同规则）。
func TestPluginAuthorizationPublicAccountHandleBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	active := func(platform, account string) domain.PluginAuthorization {
		return domain.PluginAuthorization{
			Platform: platform, Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: account,
		}
	}
	maxHandle := strings.Repeat("q", 64)
	if got, ok := active("QOJ", maxHandle).PublicAccount(now); !ok || got != maxHandle {
		t.Fatalf("64-char QOJ PublicAccount = (%q, %v), want visible", got, ok)
	}
	maxLuogu := strings.Repeat("1", 20)
	if got, ok := active("LUOGU", maxLuogu).PublicAccount(now); !ok || got != maxLuogu {
		t.Fatalf("20-digit LUOGU PublicAccount = (%q, %v), want visible", got, ok)
	}
	for _, tc := range []struct{ name, platform, account string }{
		{"qoj 65 chars", "QOJ", strings.Repeat("q", 65)},
		{"luogu 21 digits", "LUOGU", strings.Repeat("1", 21)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := active(tc.platform, tc.account).PublicAccount(now); ok || got != "" {
				t.Fatalf("PublicAccount = (%q, %v), want hidden", got, ok)
			}
		})
	}
}
