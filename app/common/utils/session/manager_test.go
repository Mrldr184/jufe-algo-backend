package session

import (
	nethttp "net/http"
	"testing"
	"time"
)

func TestNewSessionManagerCookieAndTimeouts(t *testing.T) {
	t.Setenv(CookieSecureEnv, "")
	sm := NewSessionManager(nil)
	if sm == nil {
		t.Fatal("NewSessionManager 返回 nil")
	}
	if sm.Store == nil {
		t.Fatal("会话存储未装配")
	}
	if sm.Lifetime != 30*24*time.Hour {
		t.Fatalf("Lifetime = %v, want 720h", sm.Lifetime)
	}
	if sm.IdleTimeout != 7*24*time.Hour {
		t.Fatalf("IdleTimeout = %v, want 168h", sm.IdleTimeout)
	}
	if sm.Cookie.Name != "juxfe_sid" {
		t.Fatalf("Cookie.Name = %q, want juxfe_sid", sm.Cookie.Name)
	}
	if !sm.Cookie.HttpOnly {
		t.Fatal("Cookie 必须 HttpOnly")
	}
	if sm.Cookie.Path != "/" {
		t.Fatalf("Cookie.Path = %q, want /", sm.Cookie.Path)
	}
	if sm.Cookie.SameSite != nethttp.SameSiteLaxMode {
		t.Fatalf("Cookie.SameSite = %v, want Lax", sm.Cookie.SameSite)
	}
	if !sm.Cookie.Persist {
		t.Fatal("Cookie.Persist 必须为 true（30 天持久会话）")
	}
	if !sm.Cookie.Secure {
		t.Fatal("未配置 SESSION_COOKIE_SECURE 时 Secure 必须默认开启")
	}
}

func TestCookieSecureFromEnv(t *testing.T) {
	cases := map[string]bool{
		"":        true,
		"true":    true,
		"TRUE":    true,
		"1":       true,
		"0":       true,
		"false":   false,
		"FALSE":   false,
		" false ": false,
	}
	for raw, want := range cases {
		t.Setenv(CookieSecureEnv, raw)
		if got := CookieSecureFromEnv(); got != want {
			t.Fatalf("SESSION_COOKIE_SECURE=%q: CookieSecureFromEnv = %v, want %v", raw, got, want)
		}
		if got := NewSessionManager(nil).Cookie.Secure; got != want {
			t.Fatalf("SESSION_COOKIE_SECURE=%q: Cookie.Secure = %v, want %v", raw, got, want)
		}
	}
}
