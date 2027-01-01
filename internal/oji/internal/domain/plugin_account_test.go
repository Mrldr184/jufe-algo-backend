package domain_test

// 插件上报的 OJ 账号标识与公开投影的纯规则：归一校验、生效授权才可公开。

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"
)

func TestNormalizePluginAccountMatchesPublicHandle(t *testing.T) {
	cases := []struct{ platform, raw string }{
		{"LUOGU", "123456"}, {"LUOGU", " 0042 "}, {"LUOGU", ""}, {"LUOGU", "   "},
		{"LUOGU", "12a"}, {"LUOGU", strings.Repeat("1", 21)},
		{"QOJ", "Alice"}, {"QOJ", "a b"}, {"QOJ", "a\tb"}, {"QOJ", "bad\nname"},
		{"QOJ", strings.Repeat("a", 65)},
		{"ATCODER", "chokudai"}, {"ATCODER", "bad\x01"},
		{"LEETCODE", "lee_code-1"}, {"LEETCODE", "lee.code"},
	}
	for _, tc := range cases {
		handle, ok := ojcatalog.PublicHandle(tc.platform, tc.raw)
		normalized, err := domain.NormalizePluginAccount(tc.platform, tc.raw)
		if strings.TrimSpace(tc.raw) == "" {
			if ok || err != nil || normalized != "" {
				t.Errorf("empty %s/%q: PublicHandle=(%q,%v) Normalize=(%q,%v), want hidden/no-op",
					tc.platform, tc.raw, handle, ok, normalized, err)
			}
			continue
		}
		if ok != (err == nil) {
			t.Errorf("%s/%q: PublicHandle=%v Normalize err=%v, rules diverged", tc.platform, tc.raw, ok, err)
		}
		if ok && normalized != handle {
			t.Errorf("%s/%q: PublicHandle=%q Normalize=%q, want identical normalized handle",
				tc.platform, tc.raw, handle, normalized)
		}
	}
}

func TestNormalizePluginAccount(t *testing.T) {
	valid := []struct{ platform, raw, want string }{
		{"LUOGU", "123456", "123456"},
		{"LUOGU", "  42  ", "42"},
		{"LUOGU", "12345678901234567890", "12345678901234567890"},
		{"QOJ", " Alice ", "Alice"},
		{"ATCODER", "chokudai", "chokudai"},
		{"LUOGU", "", ""},
		{"QOJ", "   ", ""},
	}
	for _, tc := range valid {
		got, err := domain.NormalizePluginAccount(tc.platform, tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizePluginAccount(%q, %q) = (%q, %v), want %q", tc.platform, tc.raw, got, err, tc.want)
		}
	}

	invalid := []struct{ name, platform, raw string }{
		{"luogu non-digit", "LUOGU", "12a"},
		{"luogu too long", "LUOGU", "123456789012345678901"},
		{"internal space", "QOJ", "a b"},
		{"control char", "ATCODER", "bad\nname"},
		{"over max length", "QOJ", strings.Repeat("a", 65)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := domain.NormalizePluginAccount(tc.platform, tc.raw)
			if err == nil || got != "" {
				t.Fatalf("NormalizePluginAccount(%q, %q) = (%q, %v), want invalid", tc.platform, tc.raw, got, err)
			}
			payload := problem.FromError(err)
			if payload.Status != 400 || payload.Code != problem.InvalidArgument {
				t.Fatalf("payload = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
			}
		})
	}
}

func TestPluginAuthorizationPublicAccount(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	valid := []struct {
		name string
		auth domain.PluginAuthorization
		want string
	}{
		{"luogu trimmed", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: " 123456 "}, "123456"},
		{"qoj", domain.PluginAuthorization{Platform: "QOJ", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "Alice"}, "Alice"},
		{"atcoder", domain.PluginAuthorization{Platform: "ATCODER", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "chokudai"}, "chokudai"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := tc.auth.PublicAccount(now); !ok || got != tc.want {
				t.Fatalf("PublicAccount = (%q, %v), want (%q, true)", got, ok, tc.want)
			}
		})
	}
	past := now.Add(-time.Second)
	revokedAt := now.Add(-time.Minute)
	cases := []struct {
		name string
		auth domain.PluginAuthorization
	}{
		{"pending", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusPending, Account: "123456"}},
		{"expired by time", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &past, Account: "123456"}},
		{"active without expiry", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, Account: "123456"}},
		{"revoked status", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusRevoked, ExpiresAt: &expires, Account: "123456"}},
		{"revoked timestamp", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires, RevokedAt: &revokedAt, Account: "123456"}},
		{"empty account", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires}},
		{"blank account", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "   "}},
		{"luogu non-digit dirty", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "12a"}},
		{"luogu 21 digits dirty", domain.PluginAuthorization{Platform: "LUOGU", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: strings.Repeat("1", 21)}},
		{"qoj internal space dirty", domain.PluginAuthorization{Platform: "QOJ", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "qoj user"}},
		{"atcoder control dirty", domain.PluginAuthorization{Platform: "ATCODER", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: "ato\x01coder"}},
		{"atcoder too long dirty", domain.PluginAuthorization{Platform: "ATCODER", Status: domain.AuthStatusActive, ExpiresAt: &expires, Account: strings.Repeat("a", 65)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := tc.auth.PublicAccount(now); ok || got != "" {
				t.Fatalf("PublicAccount = (%q, %v), want hidden", got, ok)
			}
		})
	}
}
