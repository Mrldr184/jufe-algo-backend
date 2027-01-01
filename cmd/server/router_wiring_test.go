package main

// Composition-root regression lock for the session_version gap (F-1).
//
// The earlier W1 test passed because it rebuilt the middleware chain by hand: that
// copy contained RequireCurrentVersion while the assembled binary did not. This test
// calls the SAME builder cmd/server uses and asserts two things: the builder carries a
// version reader, and the router it feeds actually builds (NewRouterPlatform refuses
// deps that would silently skip the check).

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/session"
)

// staticVersions implements session.VersionReader for the wiring test.
type staticVersions int

// SessionVersion reports a fixed version.
func (s staticVersions) SessionVersion(context.Context, string) (int, error) { return int(s), nil }

// staticPrincipals implements httpapi.PrincipalSource: every session user is a
// STUDENT, which is all the routing probes below need.
type staticPrincipals struct{}

// Principal implements httpapi.PrincipalSource.
func (staticPrincipals) Principal(_ context.Context, userID string) (authz.Principal, error) {
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}, nil
}

// TestRouterDepsWireSessionVersion is the combination-root lock.
func TestRouterDepsWireSessionVersion(t *testing.T) {
	manager := session.NewManager(memstore.New(), session.Options{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	deps := newRouterDeps(nil, nil, nil, manager, staticVersions(0), staticPrincipals{}, logger, nil)
	if deps.Versions == nil {
		t.Fatal("newRouterDeps dropped Versions: session revocation would be skipped")
	}
	if deps.Sessions == nil {
		t.Fatal("newRouterDeps dropped Sessions")
	}
	if deps.Principals == nil {
		t.Fatal("newRouterDeps dropped Principals: every private handler would answer 401")
	}
	// Panics if the deps would build a router without session_version enforcement
	// or without a principal source.
	_ = httpapi.NewRouterPlatform(deps)
}

// privateProbeUUID is a syntactically valid id for path parameters. The login gate
// runs before route decoding, so the exact value never reaches a handler here.
const privateProbeUUID = "01930000-0000-7000-8000-000000000001"

// privateProbePaths are the shape of the private contract: the nine GETs that used
// to answer anonymously (roster list/template, class list/detail/members,
// bulletins list/detail, culture asset) plus representative writes.
var privateProbePaths = []struct{ method, path string }{
	{http.MethodGet, "/api/classes"},
	{http.MethodGet, "/api/classes/" + privateProbeUUID},
	{http.MethodGet, "/api/classes/" + privateProbeUUID + "/members"},
	{http.MethodGet, "/api/roster-imports"},
	{http.MethodGet, "/api/roster-templates?kind=ADMIN"},
	{http.MethodGet, "/api/bulletins"},
	{http.MethodGet, "/api/bulletins/" + privateProbeUUID},
	{http.MethodGet, "/api/culture/assets/" + privateProbeUUID},
	{http.MethodPost, "/api/classes"},
	{http.MethodPatch, "/api/classes/" + privateProbeUUID},
	{http.MethodDelete, "/api/classes/" + privateProbeUUID},
	{http.MethodPost, "/api/roster-imports"},
	{http.MethodPost, "/api/bulletins"},
	{http.MethodPost, "/api/culture/assets"},
	{http.MethodPost, "/api/tasks"},
}

// TestPrivateRoutesRequireUserInProductionComposition is the composition-root lock
// for the default login gate (P0). It builds the router through the SAME helper
// cmd/server uses, so a production root that dropped Sessions (and with it the
// gate) turns this test red instead of shipping anonymous reads.
func TestPrivateRoutesRequireUserInProductionComposition(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: logger})

	reached := false
	private := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	router := httpapi.NewRouterPlatform(newRouterDeps(nil, private, nil, manager, staticVersions(0), staticPrincipals{}, logger, nil))

	for _, probe := range privateProbePaths {
		reached = false
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(probe.method, probe.path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401 (private login gate missing)", probe.method, probe.path, recorder.Code)
		}
		if reached {
			t.Fatalf("%s %s reached the private handler without a session", probe.method, probe.path)
		}
		if ct := recorder.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("%s %s Content-Type = %q, want application/problem+json", probe.method, probe.path, ct)
		}
		if body := recorder.Body.String(); !strings.Contains(body, "\"code\":\"UNAUTHENTICATED\"") {
			t.Fatalf("%s %s body = %s, want code UNAUTHENTICATED", probe.method, probe.path, body)
		}
	}

	// Authenticated requests must still reach the private handler (the gate is not
	// a wall): the same router + a real session cookie answers 200 from the stub.
	request := httptest.NewRequest(http.MethodGet, "/api/classes", nil)
	request.AddCookie(loginCookie(t, manager))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK || !reached {
		t.Fatalf("authenticated private request = %d reached=%v, want 200/true", recorder.Code, reached)
	}
}

// loginCookie establishes a real session through the production LoadAndSave chain.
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
