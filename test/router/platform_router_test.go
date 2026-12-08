package router_test

// A3 — B-2 regression at the NewRouterPlatform level (task-29 A3), plus the A5
// strength items that belong to the same wiring:
//   · 405 (wrong method on a known path) and 404 (unknown path) must be problem+json,
//     never the ServeMux default text/plain (00 §5.1 #2, 附录 I §4「404/405」).
//   · 405 must not mint a session cookie (A-02 strength item).
//   · 204 must not carry a Content-Type (A-06 strength item).
//
// The public group is mounted exactly like production (a method-pattern mux wrapped by
// the platform chain), so the 404/405 rewriting under test is the real ProblemFallback.

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/httpapi"
)

// newPlatformRouter builds the platform chain with a public group that knows exactly
// the three session operations (mirrors the generated strict handler's shape).
func newPlatformRouter(t *testing.T) *httpapi.Router {
	t.Helper()
	public := http.NewServeMux()
	public.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"user":{},"csrf_token":"x"}`)
	})
	public.HandleFunc("POST /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "abc", Path: "/", HttpOnly: true})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"user":{},"csrf_token":"x"}`)
	})
	public.HandleFunc("DELETE /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(http.StatusNoContent)
	})
	health := httpapi.HealthHandler(httpapi.HealthDeps{Version: "test"})

	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public: public,
		Health: health,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// send issues one request through the platform router.
func send(t *testing.T, router http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// requireProblem asserts the response is an RFC 9457 problem with the given status.
func requireProblem(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body=%q)", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json — the mux default text/plain leaked (00 §5.1 #2)", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code"`) || !strings.Contains(body, `"trace_id"`) {
		t.Fatalf("problem body lacks code/trace_id: %q", body)
	}
	if strings.Contains(strings.ToLower(body), "<html") {
		t.Fatalf("problem body contains HTML: %q", body)
	}
}

// TestPlatform405IsProblem covers B-2: PUT /api/auth/session → 405 + Allow + problem.
func TestPlatform405IsProblem(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodPut, "/api/auth/session")
	requireProblem(t, rec, http.StatusMethodNotAllowed)
	allow := rec.Header().Get("Allow")
	for _, want := range []string{"GET", "POST", "DELETE"} {
		if !strings.Contains(strings.ToUpper(allow), want) {
			t.Fatalf("Allow = %q, want it to list %s (RFC 9110 §10.2.1)", allow, want)
		}
	}
	// A-02 strength item: a rejected method must not hand out a session cookie.
	if cookie := rec.Header().Get("Set-Cookie"); cookie != "" {
		t.Fatalf("405 must not set a cookie, got %q", cookie)
	}
}

// TestPlatform404IsProblem covers B-2: unknown path → 404 problem (not text/plain).
func TestPlatform404IsProblem(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodGet, "/api/nope")
	requireProblem(t, rec, http.StatusNotFound)
	if !strings.Contains(rec.Body.String(), "NOT_FOUND") {
		t.Fatalf("404 problem must carry code NOT_FOUND (00 §5.3): %q", rec.Body.String())
	}
}

// TestPlatformHealthzPostIs405Problem covers B-2 for /healthz (GET-only route).
func TestPlatformHealthzPostIs405Problem(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodPost, "/healthz")
	requireProblem(t, rec, http.StatusMethodNotAllowed)
}

// TestPlatformHealthzIsJSON covers 08:225: healthz stays plain JSON, never problem+json.
func TestPlatformHealthzIsJSON(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodGet, "/healthz")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("healthz Content-Type = %q, want application/json (08:225)", ct)
	}
	body := rec.Body.String()
	for _, member := range []string{"\"status\"", "\"db\"", "\"version\""} {
		if !strings.Contains(body, member) {
			t.Fatalf("healthz body %q missing %s (08:225 status/db/version)", body, member)
		}
	}
}

// TestPlatform204HasNoContentType covers A-06: 204 must be bodiless and typeless.
func TestPlatform204HasNoContentType(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodDelete, "/api/auth/session")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "" {
		t.Fatalf("204 must not set Content-Type, got %q (RFC 9110 §15.3.5)", ct)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("204 must have an empty body, got %q", rec.Body.String())
	}
}

// TestPlatformUnknownMethodOnUnknownPath404 covers the boundary: method+path both
// unknown is a path problem (404), not 405.
func TestPlatformUnknownMethodOnUnknownPath404(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodTrace, "/api/does-not-exist")
	requireProblem(t, rec, http.StatusNotFound)
}
