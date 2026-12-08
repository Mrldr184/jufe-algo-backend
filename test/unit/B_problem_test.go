package unit_test

// Group B — RFC 9457 problem contract, derived from
// api/openapi/components/problem.yaml (fixed members, defaults, required set),
// 00 §5.1 #2 (errors only, no internal leakage) and 00 §5.4 (trace id plumbing).
// Tests call only the exported problem.Write / problem.WriteError API.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// writeProblem renders p for a request to target and decodes the body.
func writeProblem(t *testing.T, ctx context.Context, target string, p problem.Problem) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	problem.Write(rec, req, p)

	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (problem.yaml / 00 §5.1 #2)", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return rec, body
}

// TestProblemDefaults covers problem.yaml: type defaults to about:blank, title is
// derived from the status text, instance defaults to the request path, and status is
// written on the response line.
func TestProblemDefaults(t *testing.T) {
	rec, body := writeProblem(t, nil, "/api/auth/session", problem.Problem{Status: http.StatusUnauthorized, Code: "UNAUTHENTICATED"})

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("response status = %d, want 401 (problem.status must equal the response line)", rec.Code)
	}
	if body["type"] != "about:blank" {
		t.Fatalf("type = %v, want about:blank (problem.yaml default)", body["type"])
	}
	if body["title"] != "Unauthorized" {
		t.Fatalf("title = %v, want %q (http.StatusText)", body["title"], "Unauthorized")
	}
	if body["instance"] != "/api/auth/session" {
		t.Fatalf("instance = %v, want the request path", body["instance"])
	}
	if body["code"] != "UNAUTHENTICATED" {
		t.Fatalf("code = %v, want the caller-provided code", body["code"])
	}
}

// TestProblemExplicitValuesWin covers problem.yaml: caller-provided type/title/instance
// are never overwritten by defaults.
func TestProblemExplicitValuesWin(t *testing.T) {
	_, body := writeProblem(t, nil, "/api/ignored", problem.Problem{
		Status:   http.StatusForbidden,
		Type:     "https://errors.jufe/forbidden",
		Title:    "Forbidden by policy",
		Instance: "/api/explicit",
		Code:     "PERMISSION_DENIED",
	})
	if body["type"] != "https://errors.jufe/forbidden" {
		t.Fatalf("type = %v, want the explicit value", body["type"])
	}
	if body["title"] != "Forbidden by policy" {
		t.Fatalf("title = %v, want the explicit value", body["title"])
	}
	if body["instance"] != "/api/explicit" {
		t.Fatalf("instance = %v, want the explicit value", body["instance"])
	}
}

// TestProblemZeroStatusFallsBackTo500 covers the boundary where a caller forgets
// Status: it must degrade to 500 rather than emitting a 0 status (invalid HTTP).
func TestProblemZeroStatusFallsBackTo500(t *testing.T) {
	rec, body := writeProblem(t, nil, "/api/x", problem.Problem{Code: "INTERNAL"})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("response status = %d, want 500 when Status is unset", rec.Code)
	}
	if status, ok := body["status"].(float64); !ok || int(status) != http.StatusInternalServerError {
		t.Fatalf("problem.status = %v, want 500", body["status"])
	}
	if body["title"] != "Internal Server Error" {
		t.Fatalf("title = %v, want the 500 status text", body["title"])
	}
}

// TestProblemTraceIDFromContext covers 00 §5.4 / problem.yaml: trace_id comes from the
// request context, falls back to "unknown", and an explicit value wins.
func TestProblemTraceIDFromContext(t *testing.T) {
	ctx := problem.WithTraceID(context.Background(), "trace-from-ctx")
	_, body := writeProblem(t, ctx, "/api/x", problem.Problem{Status: http.StatusBadRequest, Code: "INVALID_ARGUMENT"})
	if body["trace_id"] != "trace-from-ctx" {
		t.Fatalf("trace_id = %v, want the context value", body["trace_id"])
	}

	_, body = writeProblem(t, nil, "/api/x", problem.Problem{Status: http.StatusBadRequest, Code: "INVALID_ARGUMENT"})
	if body["trace_id"] != "unknown" {
		t.Fatalf("trace_id = %v, want unknown when the context carries none", body["trace_id"])
	}

	_, body = writeProblem(t, ctx, "/api/x", problem.Problem{Status: http.StatusBadRequest, Code: "INVALID_ARGUMENT", TraceID: "explicit"})
	if body["trace_id"] != "explicit" {
		t.Fatalf("trace_id = %v, want the explicit value to win", body["trace_id"])
	}
}

// TestProblemMetadataOmittedWhenEmpty covers problem.yaml: metadata is optional and
// must not be serialized when there is nothing to add.
func TestProblemMetadataOmittedWhenEmpty(t *testing.T) {
	_, body := writeProblem(t, nil, "/api/x", problem.Problem{Status: http.StatusBadRequest, Code: "INVALID_ARGUMENT"})
	if _, present := body["metadata"]; present {
		t.Fatalf("metadata must be omitted when nil, got %v", body["metadata"])
	}

	_, body = writeProblem(t, nil, "/api/x", problem.Problem{
		Status:   http.StatusBadRequest,
		Code:     "INVALID_ARGUMENT",
		Metadata: map[string]any{"field": "limit", "max": float64(100)},
	})
	meta, ok := body["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("metadata = %v, want an object", body["metadata"])
	}
	if meta["field"] != "limit" {
		t.Fatalf("metadata.field = %v, want limit", meta["field"])
	}
}

// TestProblemEmptyMetadataMapIsOmitted covers the A5/B-03 strength item: an empty
// (non-nil) metadata map must serialize like a nil one, otherwise clients see an
// unstable "metadata":{} for the same semantic case.
func TestProblemEmptyMetadataMapIsOmitted(t *testing.T) {
	_, body := writeProblem(t, nil, "/api/x", problem.Problem{
		Status:   http.StatusBadRequest,
		Code:     "INVALID_ARGUMENT",
		Metadata: map[string]any{},
	})
	if _, present := body["metadata"]; present {
		t.Fatalf("empty metadata map must be omitted (problem.yaml: 无则省略), got %v", body["metadata"])
	}
}

// TestInternalErrorDoesNotLeak covers 00 §5.1 #2 / problem.yaml description: a 500 only
// carries the generic INTERNAL code and a user-facing detail — never driver/SQL/stack text.
func TestInternalErrorDoesNotLeak(t *testing.T) {
	generic := "服务内部错误，请稍后重试。"
	req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
	rec := httptest.NewRecorder()
	problem.WriteError(rec, req, http.StatusInternalServerError, "INTERNAL", generic)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["detail"] != generic {
		t.Fatalf("detail = %v, want the generic message", body["detail"])
	}
	raw := strings.ToLower(rec.Body.String())
	for _, leaked := range []string{"goroutine", "stack", "select ", "sql:", "pgx", "password", "c:\\", "/home/", "0x"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("500 body leaks internal detail %q: %s", leaked, rec.Body.String())
		}
	}
}

// TestProblemRequiredMembers covers problem.yaml required: [type,title,status,code,trace_id].
func TestProblemRequiredMembers(t *testing.T) {
	_, body := writeProblem(t, nil, "/api/x", problem.Problem{Status: http.StatusNotFound, Code: "NOT_FOUND"})
	for _, key := range []string{"type", "title", "code", "trace_id"} {
		value, ok := body[key].(string)
		if !ok || value == "" {
			t.Fatalf("required member %q = %v, want a non-empty string", key, body[key])
		}
	}
	if _, ok := body["status"].(float64); !ok {
		t.Fatalf("required member status = %v, want a number", body["status"])
	}
}
