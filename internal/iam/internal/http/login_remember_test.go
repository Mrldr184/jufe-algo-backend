package http

// 独立验证（t14）· 登录 API 的 remember 选项端到端（public.yaml#LoginRequest.remember +
// security.yaml 的长短会话 Cookie 口径）。
//
// 只经公开构造器装配：真实 app.Service + 真实 session.Manager（与 cmd/server 相同的
// NewManager/Options/Login 路径）+ 本协议层的 NewSessionHandler；用户表与密码校验用
// 端口替身。断言只看 HTTP 响应：状态码与 Set-Cookie 属性——remember 缺省/显式 false
// 必须是会话 Cookie（无 Max-Age），remember=true 必须是持久 Cookie（Max-Age ≈ 7 天且
// 不超过 30 天绝对上限）。

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// loginUserReader is the login projection port double.
type loginUserReader struct {
	user app.User
}

func (r loginUserReader) FindForLogin(context.Context, string) (app.User, error) {
	return r.user, nil
}

func (r loginUserReader) FindByID(context.Context, string) (app.User, error) {
	return r.user, nil
}

// loginPasswordVerifier accepts exactly one password for the fixture hash.
func loginPasswordVerifier(password, hash string) (bool, error) {
	return hash == "fixture-hash" && password == "fixture-password-123", nil
}

// rememberLoginStack assembles the real handler around a real session manager.
type rememberLoginStack struct {
	handler *SessionHandler
	manager *session.Manager
}

func newRememberLoginStack(t *testing.T) *rememberLoginStack {
	t.Helper()
	manager := session.NewManager(memstore.New(), session.Options{
		CookieName: "jufe_sid", Secure: true, Clock: clock.System{},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	user := app.User{
		ID: "0192f0c4-7a3b-7c4d-8e9f-0123456789ab", Username: "jufe_user", Name: "用户",
		Role: "STUDENT", Status: "ACTIVE", PasswordHash: "fixture-hash", SessionVersion: 3,
	}
	service := app.NewService(loginUserReader{user: user},
		app.NewPasswordAuthenticator(loginUserReader{user: user}, loginPasswordVerifier), manager)
	return &rememberLoginStack{handler: NewSessionHandler(service), manager: manager}
}

// login performs one POST /api/auth/session through the real middleware chain and
// returns the response recorder (the session cookie is in its header).
func (s *rememberLoginStack) login(t *testing.T, remember *bool) *httptest.ResponseRecorder {
	t.Helper()
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := publicapi.LoginRequest{Username: "jufe_user", Password: "fixture-password-123", Remember: remember}
		response, err := s.handler.PostAuthSession(r.Context(),
			publicapi.PostAuthSessionRequestObject{Body: &body})
		if err != nil {
			problem.Write(w, r, problem.FromError(err))
			return
		}
		if err := response.VisitPostAuthSessionResponse(w); err != nil {
			t.Errorf("render login response: %v", err)
		}
	})
	recorder := httptest.NewRecorder()
	s.manager.LoadAndSave(login).ServeHTTP(recorder,
		httptest.NewRequest(http.MethodPost, "/api/auth/session", nil))
	return recorder
}

// sessionCookie extracts the session cookie a browser would keep.
func sessionCookie(t *testing.T, recorder *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "jufe_sid" && cookie.Value != "" {
			return cookie
		}
	}
	t.Fatal("login response did not set the session cookie")
	return nil
}

// TestAPILoginWithoutRememberIsSessionCookie covers the contract default: remember is
// optional and its absence must keep the browser-session cookie (ADR-001 shape).
func TestAPILoginWithoutRememberIsSessionCookie(t *testing.T) {
	stack := newRememberLoginStack(t)
	recorder := stack.login(t, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", recorder.Code, recorder.Body.String())
	}
	cookie := sessionCookie(t, recorder)
	if cookie.MaxAge != 0 {
		t.Fatalf("MaxAge = %d, want 0 (remember defaults to false)", cookie.MaxAge)
	}
	if !cookie.Expires.IsZero() {
		t.Fatalf("Expires = %v, want zero for a session cookie", cookie.Expires)
	}
}

// TestAPILoginWithRememberFalseIsSessionCookie covers the explicit opt-out value.
func TestAPILoginWithRememberFalseIsSessionCookie(t *testing.T) {
	remember := false
	stack := newRememberLoginStack(t)
	recorder := stack.login(t, &remember)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	cookie := sessionCookie(t, recorder)
	if cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
		t.Fatalf("remember=false cookie = MaxAge %d Expires %v, want a session cookie",
			cookie.MaxAge, cookie.Expires)
	}
}

// TestAPILoginWithRememberTrueIsPersistentCookie covers the opt-in: the API must
// translate remember=true into the persistent 7 day cookie (≤ the 30 day cap).
func TestAPILoginWithRememberTrueIsPersistentCookie(t *testing.T) {
	remember := true
	stack := newRememberLoginStack(t)
	recorder := stack.login(t, &remember)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	cookie := sessionCookie(t, recorder)
	if cookie.MaxAge <= 0 {
		t.Fatalf("MaxAge = %d, want a persistent cookie for remember=true", cookie.MaxAge)
	}
	maxAge := time.Duration(cookie.MaxAge) * time.Second
	const (
		rememberIdle     = 7 * 24 * time.Hour
		rememberLifetime = 30 * 24 * time.Hour
	)
	if maxAge < rememberIdle-2*time.Minute || maxAge > rememberIdle+2*time.Minute {
		t.Fatalf("MaxAge = %v, want about %v", maxAge, rememberIdle)
	}
	if maxAge > rememberLifetime {
		t.Fatalf("MaxAge = %v, must not exceed the %v absolute cap", maxAge, rememberLifetime)
	}
	if cookie.Expires.IsZero() {
		t.Fatal("a persistent cookie must carry Expires")
	}
}
