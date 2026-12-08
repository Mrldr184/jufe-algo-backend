package main

// Composition-root request-error lock (08 §1.5: every 4xx is problem+json).
//
// The generated router wrapper reports path/header binding failures through its own
// hook (StdHTTPServerOptions.ErrorHandlerFunc), NOT through the strict-server
// RequestErrorHandlerFunc. The generated Handler() shortcut keeps the text/plain
// default, so an invalid UUID path parameter or a missing Idempotency-Key header
// leaked `400 text/plain` even though the strict options were set. These tests call
// the SAME builder the binary uses, with no domain constructed: binding failures
// never reach a handler.

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// newTestPrivateMux mounts the real merged private surface.
func newTestPrivateMux(t *testing.T) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Nil handler slots are fine: every request below fails during binding, before
	// the generated strict handler delegates to a domain.
	return newPrivateHandler(privateHandlers{}, logger)
}

// TestPrivateMuxInvalidUUIDIsProblem covers the path-parameter branch.
func TestPrivateMuxInvalidUUIDIsProblem(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestPrivateMux(t).ServeHTTP(rec,
		httptest.NewRequest(http.MethodGet, "/api/export-jobs/not-a-uuid", nil))
	assertProblemInvalid(t, rec, "参数 id")
}

// TestPrivateMuxMissingIdempotencyKeyIsProblem covers the required-header branch:
// POST /api/export-jobs must answer 400 problem+json, never text/plain.
func TestPrivateMuxMissingIdempotencyKeyIsProblem(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/api/export-jobs", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-CSRF-Token", "test-token")
	rec := httptest.NewRecorder()
	newTestPrivateMux(t).ServeHTTP(rec, request)
	assertProblemInvalid(t, rec, "Idempotency-Key")
}

// TestPrivateMuxMissingCSRFTokenIsProblem covers the CSRF header the contract
// declares for every private write.
func TestPrivateMuxMissingCSRFTokenIsProblem(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/api/export-jobs", strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "export-test-key-0001")
	rec := httptest.NewRecorder()
	newTestPrivateMux(t).ServeHTTP(rec, request)
	assertProblemInvalid(t, rec, "X-CSRF-Token")
}

// assertProblemInvalid checks the wire shape of a generated binding failure.
func assertProblemInvalid(t *testing.T, rec *httptest.ResponseRecorder, wantDetail string) {
	t.Helper()
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %q)", rec.Code, rec.Body.String())
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.Contains(contentType, "application/problem+json") {
		t.Fatalf("Content-Type = %q, want application/problem+json (body: %q)",
			contentType, rec.Body.String())
	}
	var payload struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode problem body %q: %v", rec.Body.String(), err)
	}
	if payload.Status != http.StatusBadRequest {
		t.Fatalf("problem status = %d, want 400", payload.Status)
	}
	if payload.Code != string(problem.InvalidArgument) {
		t.Fatalf("code = %q, want %q", payload.Code, problem.InvalidArgument)
	}
	if !strings.Contains(payload.Detail, wantDetail) {
		t.Fatalf("detail = %q, want it to mention %q", payload.Detail, wantDetail)
	}
}
