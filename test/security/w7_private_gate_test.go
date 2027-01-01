package security_test

// W7-04 / S9 — the real platform router order, not a hand-built chain.
//
// The audit found test/security rebuilt the middleware chain by hand, which is how
// the session_version gap once hid. These cases go through httpapi.NewRouterPlatform
// (the production constructor) and pin two facts:
//   - the private tree has a default login gate (anonymous GET/POST -> 401);
//   - CSRF runs BEFORE session_version (《代码怎么组织》): a stale session that also lacks
//     X-CSRF-Token fails with 403 CSRF_FAILED, while the same request with a correct
//     token reaches the version check and fails with 401 UNAUTHENTICATED.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/session"
)

// staleVersions answers with a version that never matches the stamped session.
type staleVersions struct{}

func (staleVersions) SessionVersion(context.Context, string) (int, error) { return 99, nil }

// anyPrincipal satisfies the router's principal guard: these cases only exercise
// the gates before the handler, so the resolved role is irrelevant.
type anyPrincipal struct{}

func (anyPrincipal) Principal(_ context.Context, userID string) (authz.Principal, error) {
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}, nil
}

// gatedRouterFixture is one production router plus a logged-in (stale) session.
type gatedRouterFixture struct {
	router *httpapi.Router
	cookie *http.Cookie
	csrf   string
}

func newGatedRouterFixture(t *testing.T) gatedRouterFixture {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	manager := session.NewManager(memstore.New(), session.Options{CookieName: "jufe_sid", Logger: logger})
	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Private: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
		Sessions:   manager,
		Versions:   staleVersions{},
		Principals: anyPrincipal{},
		Logger:     logger,
	})

	var csrf string
	recorder := httptest.NewRecorder()
	login := manager.LoadAndSave(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		stamped, err := manager.Login(r.Context(), "user-1", 0, false)
		if err != nil {
			t.Errorf("login: %v", err)
		}
		csrf = stamped
	}))
	login.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/login", nil))
	var cookie *http.Cookie
	for _, candidate := range recorder.Result().Cookies() {
		if candidate.Name == manager.Cookie.Name {
			cookie = candidate
		}
	}
	if cookie == nil || csrf == "" {
		t.Fatalf("fixture login did not produce a cookie/token (cookie=%v, token=%q)", cookie, csrf)
	}
	return gatedRouterFixture{router: router, cookie: cookie, csrf: csrf}
}

// send runs one request, optionally carrying the session cookie and CSRF token.
func (f gatedRouterFixture) send(t *testing.T, method, path string, withCookie, withToken bool) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, nil)
	if withCookie {
		request.AddCookie(f.cookie)
	}
	if withToken {
		request.Header.Set(httpapi.CSRFHeaderName, f.csrf)
	}
	recorder := httptest.NewRecorder()
	f.router.ServeHTTP(recorder, request)
	return recorder
}

// requireGateProblem asserts status + problem+json + code.
func requireGateProblem(t *testing.T, label string, recorder *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if recorder.Code != wantStatus {
		t.Fatalf("%s = %d, want %d; body=%s", label, recorder.Code, wantStatus, recorder.Body.String())
	}
	if ct := recorder.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json", label, ct)
	}
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s body not JSON: %v (%s)", label, err, recorder.Body.String())
	}
	if payload.Code != wantCode {
		t.Fatalf("%s code = %q, want %q; body=%s", label, payload.Code, wantCode, recorder.Body.String())
	}
}

// TestPrivateLoginGateOnPlatformRouter pins the anonymous default on the private tree.
func TestPrivateLoginGateOnPlatformRouter(t *testing.T) {
	fixture := newGatedRouterFixture(t)
	requireGateProblem(t, "anonymous GET /api/classes", fixture.send(t, http.MethodGet, "/api/classes", false, false),
		http.StatusUnauthorized, "UNAUTHENTICATED")
	requireGateProblem(t, "anonymous POST /api/classes", fixture.send(t, http.MethodPost, "/api/classes", false, false),
		http.StatusUnauthorized, "UNAUTHENTICATED")
	// An unknown path under /api/ is also gated: route existence must not leak.
	requireGateProblem(t, "anonymous GET /api/unknown", fixture.send(t, http.MethodGet, "/api/unknown", false, false),
		http.StatusUnauthorized, "UNAUTHENTICATED")
}

// TestPrivateCSRFBeforeSessionVersion pins the real middleware order (S9).
// Each case gets a fresh session: the version stage destroys stale sessions.
func TestPrivateCSRFBeforeSessionVersion(t *testing.T) {
	// Stale session + missing token -> CSRF decides first (403), not the version stage.
	noToken := newGatedRouterFixture(t)
	requireGateProblem(t, "stale session POST without token", noToken.send(t, http.MethodPost, "/api/classes", true, false),
		http.StatusForbidden, "CSRF_FAILED")
	// Stale session + correct token -> the version stage decides (401).
	staleToken := newGatedRouterFixture(t)
	requireGateProblem(t, "stale session POST with token", staleToken.send(t, http.MethodPost, "/api/classes", true, true),
		http.StatusUnauthorized, "UNAUTHENTICATED")
	// Safe methods never need a token; the version gate still rejects the stale session.
	staleGet := newGatedRouterFixture(t)
	requireGateProblem(t, "stale session GET", staleGet.send(t, http.MethodGet, "/api/classes", true, false),
		http.StatusUnauthorized, "UNAUTHENTICATED")
}
