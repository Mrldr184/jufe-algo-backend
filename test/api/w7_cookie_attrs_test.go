package api_test

// G-35（P2，矩阵 C10）：会话 Cookie 的逐属性 HTTP 断言。
//
// 规范来源：ADR-001 / 00 §5.4 / 08 §2.1-1：jufe_sid 必须 HttpOnly + SameSite=Lax +
// Path=/ + 无 Domain + 浏览器会话 Cookie（Max-Age 缺省，登出 Max-Age=0）；
// Secure 由 APP_ENV 决定（cmd/server: AppEnv=="prod"）。
//
// 断言直接解析 Set-Cookie（http.Response.Cookies()）并同时核对原始头，避免只读到
// Go 归一化后丢失的属性。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// w7SessionCookie returns the jufe_sid cookie plus the raw Set-Cookie headers.
func w7SessionCookie(t *testing.T, resp *http.Response) (*http.Cookie, string) {
	t.Helper()
	raw := strings.Join(resp.Header.Values("Set-Cookie"), "\n")
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "jufe_sid" {
			return cookie, raw
		}
	}
	t.Fatalf("response did not set jufe_sid; Set-Cookie=%q", raw)
	return nil, ""
}

// w7RequireStandardCookieAttrs asserts the environment-independent attributes.
func w7RequireStandardCookieAttrs(t *testing.T, cookie *http.Cookie, raw string, context string) {
	t.Helper()
	if !cookie.HttpOnly {
		t.Fatalf("%s: jufe_sid must be HttpOnly (ADR-001)", context)
	}
	if !strings.Contains(raw, "HttpOnly") {
		t.Fatalf("%s: raw Set-Cookie lacks HttpOnly: %q", context, raw)
	}
	if cookie.SameSite != http.SameSiteLaxMode || !strings.Contains(raw, "SameSite=Lax") {
		t.Fatalf("%s: SameSite = %v (raw %q), want Lax", context, cookie.SameSite, raw)
	}
	if cookie.Path != "/" || !strings.Contains(raw, "Path=/") {
		t.Fatalf("%s: Path = %q (raw %q), want /", context, cookie.Path, raw)
	}
	if cookie.Domain != "" || strings.Contains(raw, "Domain=") {
		t.Fatalf("%s: Domain = %q (raw %q), want no Domain", context, cookie.Domain, raw)
	}
}

// TestW7SessionCookieAttributesG35 covers dev login/logout and prod Secure.
func TestW7SessionCookieAttributesG35(t *testing.T) {
	t.Run("dev login cookie", func(t *testing.T) {
		st, _ := startServerWithAppEnv(t, "dev")
		resp, payload := st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
			"username": adminUsername, "password": adminPassword,
		}, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login = %d, want 200; body=%s", resp.StatusCode, payload)
		}
		cookie, raw := w7SessionCookie(t, resp)
		w7RequireStandardCookieAttrs(t, cookie, raw, "dev login")
		if cookie.Secure || strings.Contains(raw, "Secure") {
			t.Fatalf("dev login must not set Secure (APP_ENV=dev); raw=%q", raw)
		}
		// 浏览器会话 Cookie：没有 Max-Age/Expires。
		if cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
			t.Fatalf("dev login Max-Age/Expires = %d/%v, want a browser-session cookie", cookie.MaxAge, cookie.Expires)
		}
		if strings.Contains(raw, "Max-Age") || strings.Contains(raw, "Expires=") {
			t.Fatalf("dev login raw Set-Cookie must not be persistent: %q", raw)
		}

		// 登出：清 Cookie 必须 Max-Age=0，其余属性保持（复用本次登录下发的 CSRF）。
		var session struct {
			CSRFToken string `json:"csrf_token"`
		}
		if err := json.Unmarshal(payload, &session); err != nil || session.CSRFToken == "" {
			t.Fatalf("login body missing csrf_token: %v (%s)", err, payload)
		}
		resp, payload = st.do(t, http.MethodDelete, "/api/auth/session", nil, session.CSRFToken)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("logout = %d, want 204; body=%s", resp.StatusCode, payload)
		}
		cleared, clearRaw := w7SessionCookie(t, resp)
		w7RequireStandardCookieAttrs(t, cleared, clearRaw, "dev logout")
		if !strings.Contains(clearRaw, "Max-Age=0") {
			t.Fatalf("logout Set-Cookie must carry Max-Age=0: %q", clearRaw)
		}
		if cleared.MaxAge >= 0 {
			t.Fatalf("parsed logout MaxAge = %d, want a delete cookie (<0)", cleared.MaxAge)
		}
	})

	t.Run("prod login cookie is Secure", func(t *testing.T) {
		st, _ := startServerWithAppEnv(t, "prod")
		resp, payload := st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
			"username": adminUsername, "password": adminPassword,
		}, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("prod login = %d, want 200; body=%s", resp.StatusCode, payload)
		}
		cookie, raw := w7SessionCookie(t, resp)
		w7RequireStandardCookieAttrs(t, cookie, raw, "prod login")
		if !cookie.Secure || !strings.Contains(raw, "Secure") {
			t.Fatalf("prod login must set Secure (APP_ENV=prod); Secure=%v raw=%q", cookie.Secure, raw)
		}
	})
}
