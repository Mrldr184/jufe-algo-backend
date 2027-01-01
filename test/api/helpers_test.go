package api_test

// HTTP 会话辅助。
//
// stack 只暴露 baseURL + 带 jar 的 client，这里补三件事：
//   1. 取出当前 jar 里的会话 Cookie（用于"旧会话是否失效"这类断言）；
//   2. 用指定 Cookie 发请求（不污染 jar）；
//   3. 读取当前会话的 CSRF token（改密/重置等不安全方法需要 X-CSRF-Token）。

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

// sessionCookie returns the jufe_sid cookie currently held by the client jar.
func (s *stack) sessionCookie(t *testing.T) *http.Cookie {
	t.Helper()
	parsed, err := url.Parse(s.baseURL)
	if err != nil {
		t.Fatalf("parse base url: %v", err)
	}
	for _, cookie := range s.client.Jar.Cookies(parsed) {
		if cookie.Name == "jufe_sid" && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatalf("no jufe_sid cookie in the client jar")
	return nil
}

// newJar swaps in an empty cookie jar and returns the previous one.
func (s *stack) newJar(t *testing.T) http.CookieJar {
	t.Helper()
	previous := s.client.Jar
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	s.client.Jar = jar
	return previous
}

// useJar restores a previously captured jar.
func (s *stack) useJar(jar http.CookieJar) { s.client.Jar = jar }

// requestWithCookie performs a request carrying only the given cookie (jar unused),
// returning the status code. Used to prove an old session was destroyed.
func (s *stack) requestWithCookieBody(t *testing.T, cookie *http.Cookie, method, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.baseURL+path, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	// A bare client so the jar never injects a fresher cookie.
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// requestWithCookie keeps the old signature for status-only assertions.
func (s *stack) requestWithCookie(t *testing.T, cookie *http.Cookie, method, path string) int {
	t.Helper()
	status, _ := s.requestWithCookieBody(t, cookie, method, path)
	return status
}

// sessionCSRF reads the CSRF token of the current session (GET /api/auth/session).
func (s *stack) sessionCSRF(t *testing.T) string {
	t.Helper()
	resp, payload := s.do(t, http.MethodGet, "/api/auth/session", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/auth/session = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	var session struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		t.Fatalf("decode session: %v (%s)", err, payload)
	}
	if session.CSRFToken == "" {
		t.Fatalf("session returned an empty csrf_token")
	}
	return session.CSRFToken
}

// jsonBody helper for requests that need a JSON body but no assertions.
func jsonBody(t *testing.T, v any) io.Reader {
	t.Helper()
	return bytes.NewReader(testutil.JSONBytes(t, v))
}

// doRequest sends one request on the stack client and reads the full body.
func (s *stack) doRequest(t *testing.T, method, path string, body io.Reader, contentType, csrf string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, s.baseURL+path, body)
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s %s: %v", method, path, err)
	}
	return resp, payload
}

// doWithHeaders sends a JSON request with optional extra headers.
func (s *stack) doWithHeaders(t *testing.T, method, path string, body any, csrf string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	var contentType string
	if body != nil {
		reader = bytes.NewReader(testutil.JSONBytes(t, body))
		contentType = "application/json"
	}
	return s.doRequest(t, method, path, reader, contentType, csrf, headers)
}

// requireStatus asserts an exact HTTP status.
func requireStatus(t *testing.T, resp *http.Response, payload []byte, want int) {
	t.Helper()
	testutil.RequireStatus(t, testutil.Response{Status: resp.StatusCode, Header: resp.Header, Body: payload}, want)
}

// requireProblem asserts status + exact problem+json content type + code.
func requireProblem(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode string) {
	t.Helper()
	testutil.RequireProblemExact(t, testutil.Response{Status: resp.StatusCode, Header: resp.Header, Body: payload}, wantStatus, wantCode)
}

// requireProblemCode is requireProblem with a failure label.
func requireProblemCode(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode, what string) {
	t.Helper()
	testutil.RequireProblemLabeled(t, what, testutil.Response{Status: resp.StatusCode, Header: resp.Header, Body: payload}, wantStatus, wantCode)
}

// requireCount compares two integers with a label.
func requireCount(t *testing.T, label string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %d, want %d", label, got, want)
	}
}

// requireText compares two strings with a label.
func requireText(t *testing.T, label, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %q, want %q", label, got, want)
	}
}

// loginAs authenticates an explicit username/password pair (login() is pinned to the
// seeded admin credentials).
func (s *stack) loginAs(t *testing.T, username, password string) (csrf string, mustChange bool) {
	t.Helper()
	resp, payload := s.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": username, "password": password,
	}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d, want 200; body=%s", username, resp.StatusCode, payload)
	}
	var session struct {
		CSRFToken        string `json:"csrf_token"`
		MustChangePasswd bool   `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		t.Fatalf("decode session for %s: %v (%s)", username, err, payload)
	}
	if session.CSRFToken == "" {
		t.Fatalf("login %s returned an empty csrf_token", username)
	}
	return session.CSRFToken, session.MustChangePasswd
}

// unlockAdmin ensures a usable ADMIN session on the current jar: if the seeded admin
// still must change its password, it changes it **and keeps using the same session**.
//
// This helper is deliberately also an implicit contract check: public.yaml#patchAuthPassword
// promises「其它设备旧会话立即失效，本次会话保留」, so a regression there turns every
// admin-dependent test red instead of only one dedicated assertion.
func (s *stack) unlockAdmin(t *testing.T) string {
	t.Helper()
	csrf, mustChange := s.loginAs(t, adminUsername, adminPassword)
	if !mustChange {
		return csrf
	}
	if resp, payload := s.do(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": adminPassword, "new_password": newPassword,
	}, csrf); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unlock admin (change password): %d %s", resp.StatusCode, payload)
	}
	// 同一会话必须仍然可用（本次会话保留）。
	status, payload := currentSessionStatus(t, s)
	if status != 200 {
		t.Fatalf("current session after password change = %d, want 200 (本次会话保留); body=%s", status, payload)
	}
	return csrf
}

// currentSessionStatus reads /api/auth/session on the current jar.
func currentSessionStatus(t *testing.T, s *stack) (int, string) {
	t.Helper()
	resp, payload := s.do(t, http.MethodGet, "/api/auth/session", nil, "")
	return resp.StatusCode, string(payload)
}
