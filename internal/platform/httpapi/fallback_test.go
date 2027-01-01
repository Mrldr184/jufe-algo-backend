package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

// stubStrict implements the generated StrictServerInterface so the test can mount
// the REAL generated handler (which is what leaks text/plain 404/405 from its
// inner ServeMux). Using a hand-written stub mux would not prove the fix.
// stubStrict satisfies the generated interface via embedding: contract-first means
// operations land in the spec before their IAM handlers exist, and this test only
// exercises the routing/fallback layer.
type stubStrict struct {
	publicapi.StrictServerInterface
}

func (stubStrict) GetAuthSession(context.Context, publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error) {
	return nil, nil
}

func (stubStrict) PostAuthSession(context.Context, publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	return nil, nil
}

func (stubStrict) DeleteAuthSession(context.Context, publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error) {
	return nil, nil
}

// PatchAuthPassword keeps the stub satisfying the generated interface as the
// public contract grows (contract-first: new operations land before handlers).
func (stubStrict) PatchAuthPassword(context.Context, publicapi.PatchAuthPasswordRequestObject) (publicapi.PatchAuthPasswordResponseObject, error) {
	return publicapi.PatchAuthPassword204Response{}, nil
}

// newPlatformRouterWithGeneratedHandlers mounts the real generated public handler
// under /api/auth/ and a real generated-style handler under /api/.
func newPlatformRouterWithGeneratedHandlers(t *testing.T) *httpapi.Router {
	t.Helper()
	publicHandler := publicapi.Handler(publicapi.NewStrictHandler(stubStrict{}, nil))
	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public:  publicHandler,
		Private: publicHandler, // same shape: its own mux with method patterns
		Health: httpapi.HealthHandler(httpapi.HealthDeps{
			Version:   "test",
			DB:        func(context.Context) error { return nil },
			Migration: func(context.Context) (int64, bool, error) { return 1, true, nil },
			River:     func(context.Context) (int64, error) { return 0, nil },
		}),
		Logger: discardLogger(),
	})
}

// TestPlatformRouter405FromInnerMuxIsProblem covers a method that only the INNER
// generated mux rejects: it must answer problem+json, not `405 text/plain`.
func TestPlatformRouter405FromInnerMuxIsProblem(t *testing.T) {
	router := newPlatformRouterWithGeneratedHandlers(t)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/auth/session", nil))

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (leaked plain text)", got)
	}
	if allow := recorder.Header().Get("Allow"); allow == "" {
		t.Fatal("Allow header must be preserved on the rewritten 405")
	}
	assertCode(t, recorder.Body.String(), problem.MethodNotAllowed)
}

// TestPlatformRouter405UnderPrivatePrefix covers POST /api/users/me style routes:
// the private subtree owns method-scoped routes, so a wrong method is a 405 decided
// by the INNER mux (the leak this task fixes).
func TestPlatformRouter405UnderPrivatePrefix(t *testing.T) {
	private := http.NewServeMux()
	private.HandleFunc("GET /api/users/me", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Private: private,
		Logger:  discardLogger(),
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/users/me", nil))

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q (leaked)", got)
	}
	assertCode(t, recorder.Body.String(), problem.MethodNotAllowed)
}

// TestPlatformRouter404FromInnerMuxIsProblem covers unknown paths under a mounted
// subtree: they must answer problem+json, not `404 text/plain`.
func TestPlatformRouter404FromInnerMuxIsProblem(t *testing.T) {
	router := newPlatformRouterWithGeneratedHandlers(t)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/nope", nil))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q (leaked)", got)
	}
	assertCode(t, recorder.Body.String(), problem.NotFound)
}

// TestPlatformRouter405OnHealthz covers the top-level mux path as well.
func TestPlatformRouter405OnHealthz(t *testing.T) {
	router := newPlatformRouterWithGeneratedHandlers(t)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/healthz", nil))

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type = %q (leaked)", got)
	}
	assertCode(t, recorder.Body.String(), problem.MethodNotAllowed)
}

// TestPlatformRouterKeepsExistingProblemResponses guards the fix against the
// opposite bug: rewriting (or double-writing) a handler's own problem response.
func TestPlatformRouterKeepsExistingProblemResponses(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		problem.Write(w, r, problem.FromError(problem.ErrNotFound("自定义文案")))
	})
	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Private: handler,
		Logger:  discardLogger(),
	})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/anything", nil))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "自定义文案") {
		t.Fatalf("handler problem body must pass through untouched: %s", recorder.Body.String())
	}
}

// TestPlatformRouterDoesNotRewriteNoBodyStatuses keeps 204/304 semantics intact.
func TestPlatformRouterDoesNotRewriteNoBodyStatuses(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		})
		router := httpapi.NewRouterPlatform(httpapi.RouterDeps{Private: handler, Logger: discardLogger()})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/x", nil))
		if recorder.Code != status {
			t.Fatalf("status = %d, want %d", recorder.Code, status)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("status %d must stay body-less, got %q", status, recorder.Body.String())
		}
	}
}

// TestProblemFallbackLeavesLargeBodiesAlone documents the 8 KiB cap: streaming
// responses must not be buffered/rewritten.
func TestProblemFallbackLeavesLargeBodiesAlone(t *testing.T) {
	big := strings.Repeat("x", 32<<10)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(big))
	})
	wrapped := httpapi.ProblemFallback(discardLogger())(handler)
	recorder := httptest.NewRecorder()
	wrapped.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/big", nil))
	if recorder.Body.Len() != len(big) {
		t.Fatalf("body len = %d, want %d (must stream, not truncate)", recorder.Body.Len(), len(big))
	}
}
