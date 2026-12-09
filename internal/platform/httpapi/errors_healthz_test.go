package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
)

// TestErrorEncoderMapsBoundaryErrors covers 错误映射正例 (B11).
func TestErrorEncoderMapsBoundaryErrors(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   problem.Code
	}{
		{"invalid", problem.ErrInvalid("bad"), http.StatusBadRequest, problem.InvalidArgument},
		{"unauthenticated", problem.ErrUnauthenticated("login"), http.StatusUnauthorized, problem.Unauthenticated},
		{"forbidden", problem.ErrForbidden("nope"), http.StatusForbidden, problem.PermissionDenied},
		{"csrf", problem.ErrCSRF("token"), http.StatusForbidden, problem.CSRFFailed},
		{"conflict", problem.ErrConflict(problem.AlreadyExists, "dup"), http.StatusConflict, problem.AlreadyExists},
		{"precondition", problem.ErrConflict(problem.FailedPrecondition, "state"), http.StatusConflict, problem.FailedPrecondition},
		{"rate limited", problem.ErrRateLimited("slow down"), http.StatusTooManyRequests, problem.RateLimited},
		{"internal", problem.ErrInternal("boom"), http.StatusInternalServerError, problem.Internal},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/api/x", nil)
			httpapi.ErrorEncoder(discardLogger())(recorder, request, testCase.err)
			if recorder.Code != testCase.status {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.status)
			}
			if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Fatalf("Content-Type = %q", got)
			}
			assertCode(t, recorder.Body.String(), testCase.code)
		})
	}
}

// TestErrorEncoderHidesUnknownErrors is the negative case that matters for security:
// an unknown error must not leak its message to the client.
func TestErrorEncoderHidesUnknownErrors(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	httpapi.ErrorEncoder(discardLogger())(recorder, request, errors.New("pq: password authentication failed for user \"algo\""))
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", recorder.Code)
	}
	body := recorder.Body.String()
	assertCode(t, body, problem.Internal)
	if strings.Contains(body, "password") || strings.Contains(body, "pq:") {
		t.Fatalf("internal detail leaked: %s", body)
	}
}

// TestProblemFallbackRewritesPlainTextErrors pins the single 404/405 rewriting
// implementation (B20 + I-24). It drives ProblemFallback directly with a handler
// that emits the same plain-text shape net/http's ServeMux would.
func TestProblemFallbackRewritesPlainTextErrors(t *testing.T) {
	t.Run("404", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "404 page not found", http.StatusNotFound)
		})
		recorder := httptest.NewRecorder()
		httpapi.ProblemFallback(discardLogger())(handler).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/nope", nil))
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("status = %d", recorder.Code)
		}
		assertCode(t, recorder.Body.String(), problem.NotFound)
	})
	t.Run("405 keeps Allow", func(t *testing.T) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "405 method not allowed", http.StatusMethodNotAllowed)
		})
		recorder := httptest.NewRecorder()
		httpapi.ProblemFallback(discardLogger())(handler).ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/tasks", nil))
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", recorder.Code)
		}
		// I-24: an early skeleton used this code before it was added to the dictionary.
		assertCode(t, recorder.Body.String(), problem.MethodNotAllowed)
		if got := recorder.Header().Get("Allow"); got != "GET, HEAD" {
			t.Fatalf("Allow = %q, want preserved", got)
		}
	})
}

// TestHealthzThreeStates covers B17 (200 ok / 503 degraded).
func TestHealthzThreeStates(t *testing.T) {
	ok := func(ctx context.Context) error { return nil }
	broken := func(ctx context.Context) error { return errors.New("down") }
	migrationOK := func(ctx context.Context) (int64, bool, error) { return 1, true, nil }
	migrationBehind := func(ctx context.Context) (int64, bool, error) { return 0, false, nil }
	riverOK := func(ctx context.Context) (int64, error) { return 3, nil }
	riverBroken := func(ctx context.Context) (int64, error) { return 0, errors.New("river down") }

	cases := []struct {
		name       string
		deps       httpapi.HealthDeps
		status     int
		wantStatus string
	}{
		{"all healthy", httpapi.HealthDeps{DB: ok, Migration: migrationOK, River: riverOK}, http.StatusOK, `"status":"ok"`},
		{"db down", httpapi.HealthDeps{DB: broken, Migration: migrationOK, River: riverOK}, http.StatusServiceUnavailable, `"db":"down"`},
		{"migration behind", httpapi.HealthDeps{DB: ok, Migration: migrationBehind, River: riverOK}, http.StatusServiceUnavailable, `"ok":false`},
		{"river error", httpapi.HealthDeps{DB: ok, Migration: migrationOK, River: riverBroken}, http.StatusServiceUnavailable, `"status":"degraded"`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			httpapi.HealthHandler(testCase.deps)(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if recorder.Code != testCase.status {
				t.Fatalf("status = %d, want %d (body=%s)", recorder.Code, testCase.status, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), testCase.wantStatus) {
				t.Fatalf("body = %s, want %s", recorder.Body.String(), testCase.wantStatus)
			}
		})
	}
}

// TestHealthzShape asserts the 08 §2.3 field set is present.
func TestHealthzShape(t *testing.T) {
	recorder := httptest.NewRecorder()
	deps := httpapi.HealthDeps{
		Version:   "test",
		DB:        func(context.Context) error { return nil },
		Migration: func(context.Context) (int64, bool, error) { return 1, true, nil },
		River:     func(context.Context) (int64, error) { return 0, nil },
	}
	httpapi.HealthHandler(deps)(recorder, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	for _, field := range []string{`"status"`, `"db"`, `"migration"`, `"river"`, `"version"`} {
		if !strings.Contains(recorder.Body.String(), field) {
			t.Fatalf("missing %s in %s", field, recorder.Body.String())
		}
	}
}
