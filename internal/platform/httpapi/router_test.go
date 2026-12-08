package httpapi_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"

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

// newTestRouter builds the W1 platform router with stub handlers.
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
		// Static reader: no revocation happens in these routing tests, and the router
		// refuses to build without one (fail-fast guard).
		Versions: staticVersionReader(0),
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Metrics:  metrics,
		Clock:    clk,
	})
}

// TestRouterMountsRouteGroups pins the 00 §3.3 split.
func TestRouterMountsRouteGroups(t *testing.T) {
	router := newTestRouter(t, nil, nil)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/auth/session"},
		{http.MethodGet, "/api/plugin/claims"},
		{http.MethodGet, "/api/users"},
	}
	for _, testCase := range cases {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(testCase.method, testCase.path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s %s status = %d", testCase.method, testCase.path, recorder.Code)
		}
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

// TestRouterRequestIDHeader pins the trace id contract (00 §5.4).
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
}

var _ = context.Background
