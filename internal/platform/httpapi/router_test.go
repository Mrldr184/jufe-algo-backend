package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// recordingMetrics captures ObserveHTTP calls (proves the clock is injected).
type recordingMetrics struct {
	called  int
	elapsed time.Duration
}

func (m *recordingMetrics) ObserveHTTP(method, route string, status int, elapsed time.Duration) {
	m.called++
	m.elapsed = elapsed
}

// staticVersionReader reports a fixed version (0) so routing tests satisfy the
// fail-fast guard without a database.
type staticVersionReader int

// SessionVersion implements session.VersionReader.
func (s staticVersionReader) SessionVersion(context.Context, string) (int, error) { return int(s), nil }

// staticPrincipalSource hands every session user the same principal so routing
// tests satisfy the fail-fast guard without IAM.
type staticPrincipalSource struct{}

// Principal implements httpapi.PrincipalSource.
func (staticPrincipalSource) Principal(_ context.Context, userID string) (authz.Principal, error) {
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}, nil
}

// newTestRouter builds the platform router with stub handlers.
func newTestRouter(t *testing.T, metrics httpapi.MetricsRecorder, clk clock.Clock) *httpapi.Router {
	t.Helper()
	manager := session.NewManager(memstore.New(), session.Options{
		CookieName: "jufe_sid",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ok := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"area":"` + r.URL.Path + `"}`))
	}
	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public:  http.HandlerFunc(ok),
		Private: http.HandlerFunc(ok),
		Health: httpapi.HealthHandler(httpapi.HealthDeps{
			Version:   "test",
			DB:        func(context.Context) error { return nil },
			Migration: func(context.Context) (int64, bool, error) { return 1, true, nil },
			River:     func(context.Context) (int64, error) { return 0, nil },
		}),
		Sessions: manager,
		// Static readers: no revocation or lookup happens in these routing tests,
		// and the router refuses to build without them (fail-fast guard).
		Versions:   staticVersionReader(0),
		Principals: staticPrincipalSource{},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics:    metrics,
		Clock:      clk,
	})
}

// TestRouterMountsRouteGroups pins the 《代码怎么组织》 split and the default private
// login gate: public groups answer anonymously, the private group is 401 (not 404)
// before the stub handler runs.
func TestRouterMountsRouteGroups(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/auth/session", http.StatusOK},
		{http.MethodGet, "/api/plugin/claims", http.StatusOK},
		{http.MethodGet, "/api/users", http.StatusUnauthorized},
	}
	for _, testCase := range cases {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(testCase.method, testCase.path, nil))
		if recorder.Code != testCase.want {
			t.Fatalf("%s %s status = %d, want %d (body=%s)",
				testCase.method, testCase.path, recorder.Code, testCase.want, recorder.Body.String())
		}
	}
}

// loginCookie establishes a real scs session and returns its cookie, so a test can
// exercise the authenticated branch through the production LoadAndSave chain.
func loginCookie(t *testing.T, manager *session.Manager) *http.Cookie {
	t.Helper()
	recorder := httptest.NewRecorder()
	login := manager.LoadAndSave(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if _, err := manager.Login(r.Context(), "user-1", 0, false); err != nil {
			t.Errorf("login: %v", err)
		}
	}))
	login.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/login", nil))
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == manager.Cookie.Name {
			return cookie
		}
	}
	t.Fatal("login did not set a session cookie")
	return nil
}

// TestRouterPrivateGroupPassesAuthenticatedRequests proves the gate is a gate and
// not a wall: a real session reaches the private mux (the stub answers 200).
func TestRouterPrivateGroupPassesAuthenticatedRequests(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{
		CookieName: "jufe_sid",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}
	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Private:    http.HandlerFunc(ok),
		Sessions:   manager,
		Versions:   staticVersionReader(0),
		Principals: staticPrincipalSource{},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.AddCookie(loginCookie(t, manager))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("authenticated private request = %d, want 200 (body=%s)", recorder.Code, recorder.Body.String())
	}
}

// TestRouterHealthzIsOutsideAPI pins that /healthz is mounted outside /api.
func TestRouterHealthzIsOutsideAPI(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), `"status":"ok"`) {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

// TestRouterUnknownPathIs404Problem covers problem+json for unmatched routes.
func TestRouterUnknownPathIs404Problem(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q", got)
	}
	assertCode(t, recorder.Body.String(), problem.NotFound)
}

// TestRouterWrongMethodIs405Problem covers the 405 rewrite + Allow header.
func TestRouterWrongMethodIs405Problem(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
	assertCode(t, recorder.Body.String(), problem.MethodNotAllowed)
	if allow := recorder.Header().Get("Allow"); allow == "" {
		t.Fatal("405 must advertise Allow")
	}
}

// TestRouterRequestIDHeader pins the trace id contract (《接口怎么走》).
func TestRouterRequestIDHeader(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.Header.Set("X-Request-ID", "trace-abc")
	router.ServeHTTP(recorder, request)
	if got := recorder.Header().Get("X-Request-ID"); got != "trace-abc" {
		t.Fatalf("X-Request-ID = %q", got)
	}
}

// TestRouterUnsafeRequestIDIsReplaced keeps untrusted ids out of logs.
func TestRouterUnsafeRequestIDIsReplaced(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	request.Header.Set("X-Request-ID", "bad id with spaces")
	router.ServeHTTP(recorder, request)
	if got := recorder.Header().Get("X-Request-ID"); got == "bad id with spaces" || got == "" {
		t.Fatalf("unsafe id must be replaced, got %q", got)
	}
}

// TestRouterMetricsUsesInjectedClock proves time.Now() is gone from middleware:
// with a Fixed clock the recorded elapsed must be exactly zero.
func TestRouterMetricsUsesInjectedClock(t *testing.T) {
	metrics := &recordingMetrics{}
	clk := clock.NewFixed(time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	router := newTestRouter(t, metrics, clk)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if metrics.called != 1 {
		t.Fatalf("ObserveHTTP calls = %d, want 1", metrics.called)
	}
	if metrics.elapsed != 0 {
		t.Fatalf("elapsed = %v, want 0 with a fixed clock (time.Now() would be non-deterministic)", metrics.elapsed)
	}
}

// TestRequireUserRejectsAnonymous covers the private-route 401.
func TestRequireUserRejectsAnonymous(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: discardLogger()})
	chain := manager.LoadAndSave(httpapi.RequireUser(manager)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	recorder := httptest.NewRecorder()
	chain.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
	assertCode(t, recorder.Body.String(), problem.Unauthenticated)
	// F13 consistency: the platform login gate and IAM's getAuthSession must render
	// the same unauthenticated detail (errors.yaml Unauthenticated example).
	var payload struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode RequireUser problem: %v (%s)", err, recorder.Body.String())
	}
	if payload.Detail != "请先登录。" {
		t.Fatalf("RequireUser detail = %q, want 请先登录。", payload.Detail)
	}
}

var _ = context.Background
