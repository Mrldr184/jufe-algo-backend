package problem_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// TestStatusForEveryCode keeps the code -> status table complete (00 §5.3).
func TestStatusForEveryCode(t *testing.T) {
	cases := []struct {
		code   problem.Code
		status int
	}{
		{problem.InvalidArgument, http.StatusBadRequest},
		{problem.Unauthenticated, http.StatusUnauthorized},
		{problem.PermissionDenied, http.StatusForbidden},
		{problem.CSRFFailed, http.StatusForbidden},
		{problem.NotFound, http.StatusNotFound},
		// I-24: an early skeleton used this code before it was added to the dictionary.
		{problem.MethodNotAllowed, http.StatusMethodNotAllowed},
		{problem.NotAcceptable, http.StatusNotAcceptable},
		{problem.AlreadyExists, http.StatusConflict},
		{problem.FailedPrecondition, http.StatusConflict},
		{problem.IdempotencyInProgress, http.StatusConflict},
		{problem.Gone, http.StatusGone},
		{problem.PayloadTooLarge, http.StatusRequestEntityTooLarge},
		{problem.UnsupportedMediaType, http.StatusUnsupportedMediaType},
		{problem.Unprocessable, http.StatusUnprocessableEntity},
		{problem.ExportTooLarge, http.StatusUnprocessableEntity},
		{problem.IdempotencyKeyReused, http.StatusUnprocessableEntity},
		{problem.UpgradeRequired, http.StatusUpgradeRequired},
		{problem.RateLimited, http.StatusTooManyRequests},
		{problem.Internal, http.StatusInternalServerError},
		{problem.Unavailable, http.StatusServiceUnavailable},
	}
	seen := make(map[problem.Code]bool, len(cases))
	for _, testCase := range cases {
		seen[testCase.code] = true
		if got := problem.StatusFor(testCase.code); got != testCase.status {
			t.Fatalf("%s: status = %d, want %d", testCase.code, got, testCase.status)
		}
	}
	if len(seen) != len(cases) {
		t.Fatalf("duplicate codes in table: %d unique of %d", len(seen), len(cases))
	}
}

// TestStatusForUnknownFallsBackTo500 keeps unknown codes from producing bad statuses.
func TestStatusForUnknownFallsBackTo500(t *testing.T) {
	if got := problem.StatusFor(problem.Code("NOPE")); got != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", got)
	}
}

// TestFromErrorMapsBoundaryError passes through code/status/metadata.
func TestFromErrorMapsBoundaryError(t *testing.T) {
	boundary := problem.ErrInvalid("bad").WithMetadata(map[string]any{"field": "limit"})
	payload := problem.FromError(boundary)
	if payload.Status != http.StatusBadRequest || payload.Code != problem.InvalidArgument {
		t.Fatalf("payload = %+v", payload)
	}
	if payload.Detail != "bad" {
		t.Fatalf("detail = %q", payload.Detail)
	}
	if payload.Metadata["field"] != "limit" {
		t.Fatalf("metadata = %v", payload.Metadata)
	}
}

// TestFromErrorHidesUnknownErrors is the security assertion: no leak of internals.
func TestFromErrorHidesUnknownErrors(t *testing.T) {
	leaky := fmt.Errorf("connect failed: %w", errors.New("password=hunter2"))
	payload := problem.FromError(leaky)
	if payload.Status != http.StatusInternalServerError || payload.Code != problem.Internal {
		t.Fatalf("payload = %+v", payload)
	}
	if strings.Contains(payload.Detail, "hunter2") || strings.Contains(payload.Detail, "connect") {
		t.Fatalf("internal detail leaked: %q", payload.Detail)
	}
}

// TestFromErrorHandlesNil keeps a nil error from panicking the boundary.
func TestFromErrorHandlesNil(t *testing.T) {
	payload := problem.FromError(nil)
	if payload.Status != http.StatusInternalServerError {
		t.Fatalf("status = %d", payload.Status)
	}
}

// TestAsErrorIgnoresWrappedNonBoundary keeps errors.As behaviour explicit.
func TestAsErrorIgnoresWrappedNonBoundary(t *testing.T) {
	if problem.AsError(errors.New("plain")) != nil {
		t.Fatal("plain error must not be treated as a boundary error")
	}
	wrapped := fmt.Errorf("wrap: %w", problem.ErrForbidden("no"))
	if problem.AsError(wrapped) == nil {
		t.Fatal("wrapped boundary error must be found")
	}
}

// TestWriteDefaults checks the about:blank/title/instance defaults end to end.
func TestWriteDefaults(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	problem.Write(recorder, request, problem.Problem{Status: http.StatusBadRequest, Code: problem.InvalidArgument})
	body := recorder.Body.String()
	for _, want := range []string{`"type":"about:blank"`, `"title":"Bad Request"`, `"instance":"/api/x"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}
