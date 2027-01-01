package testutil

// Shared HTTP test helpers: one response shape plus lightweight status/problem
// assertions. Spec-level checks stay in test/contractkit; these helpers only
// remove repeated recorder/JSON boilerplate from handler and integration tests.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// Reporter is the failure sink for assertion helpers; *testing.T satisfies it.
type Reporter interface {
	Helper()
	Fatalf(format string, args ...any)
}

// Response is one fully read HTTP response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	// RequestID is the X-Request-ID attached to the request, when recorded.
	RequestID string
}

func (r Response) String() string {
	return fmt.Sprintf("status=%d headers=%v body=%s", r.Status, r.Header, string(r.Body))
}

// Serve executes req against handler and reads the complete response.
func Serve(t Reporter, handler http.Handler, req *http.Request) Response {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	result := recorder.Result()
	defer func() { _ = result.Body.Close() }()
	body, err := io.ReadAll(result.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", req.Method, req.URL.Path, err)
	}
	return Response{
		Status:    result.StatusCode,
		Header:    result.Header,
		Body:      body,
		RequestID: req.Header.Get("X-Request-ID"),
	}
}

// FromRecorder adapts an existing httptest.ResponseRecorder to Response.
func FromRecorder(recorder *httptest.ResponseRecorder) Response {
	return Response{
		Status:    recorder.Code,
		Header:    recorder.Header(),
		Body:      append([]byte(nil), recorder.Body.Bytes()...),
		RequestID: recorder.Header().Get("X-Request-ID"),
	}
}

// JSONBytes marshals v for a request body, failing the test on unsupported values.
func JSONBytes(t Reporter, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal JSON body: %v", err)
	}
	return raw
}

// Send executes one HTTP request against target and reads the full response.
// mutate may attach cookies/headers before the request is sent.
func Send(t Reporter, client *http.Client, method, target string, body io.Reader, contentType string, mutate func(*http.Request)) Response {
	t.Helper()
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, target, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if mutate != nil {
		mutate(req)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, target, err)
	}
	return Response{
		Status:    resp.StatusCode,
		Header:    resp.Header,
		Body:      payload,
		RequestID: req.Header.Get("X-Request-ID"),
	}
}

// DoJSON sends payload as JSON when non-nil; mutate may add headers/cookies.
func DoJSON(t Reporter, client *http.Client, method, target string, payload any, mutate func(*http.Request)) Response {
	t.Helper()
	if payload == nil {
		return Send(t, client, method, target, nil, "", mutate)
	}
	return Send(t, client, method, target, bytes.NewReader(JSONBytes(t, payload)), "application/json", mutate)
}

// DecodeJSONBytes decodes a response body into T.
func DecodeJSONBytes[T any](t Reporter, body []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode body: %v; body=%s", err, body)
	}
	return out
}

// DecodeJSON decodes a Response body into T.
func DecodeJSON[T any](t Reporter, resp Response) T {
	t.Helper()
	return DecodeJSONBytes[T](t, resp.Body)
}

// DecodeMapBytes decodes a response body into a generic JSON object.
func DecodeMapBytes(t Reporter, body []byte) map[string]any {
	t.Helper()
	return DecodeJSONBytes[map[string]any](t, body)
}

// DecodeMap decodes a Response body into a generic JSON object.
func DecodeMap(t Reporter, resp Response) map[string]any {
	t.Helper()
	return DecodeJSON[map[string]any](t, resp)
}

// RequireStatus fails with the full response when the status differs.
func RequireStatus(t Reporter, resp Response, want int) {
	t.Helper()
	if resp.Status != want {
		t.Fatalf("status = %d, want %d; %s", resp.Status, want, resp)
	}
}

// RequireProblem asserts a problem+json response with the expected status and
// code; any media-type parameters are accepted.
func RequireProblem(t Reporter, resp Response, status int, code string) {
	t.Helper()
	RequireStatus(t, resp, status)
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/problem+json") {
		t.Fatalf("content-type = %q, want application/problem+json; body=%s", got, resp.Body)
	}
	requireProblemBody(t, "", resp, status, code)
}

// RequireProblemExact is RequireProblem with an exact Content-Type match.
func RequireProblemExact(t Reporter, resp Response, status int, code string) {
	t.Helper()
	if resp.Status != status {
		t.Fatalf("status = %d, want %d; body=%s", resp.Status, status, resp.Body)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("content-type = %q, want application/problem+json; body=%s", got, resp.Body)
	}
	requireProblemBody(t, "", resp, status, code)
}

// RequireProblemLabeled is an exact-Content-Type problem assertion with a label.
func RequireProblemLabeled(t Reporter, label string, resp Response, status int, code string) {
	t.Helper()
	if resp.Status != status {
		t.Fatalf("%s = %d, want %d; body=%s", label, resp.Status, status, resp.Body)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json; body=%s", label, got, resp.Body)
	}
	requireProblemBody(t, label, resp, status, code)
}

func requireProblemBody(t Reporter, label string, resp Response, status int, code string) {
	t.Helper()
	var body struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		t.Fatalf("%sdecode problem: %v; body=%s", labelPrefix(label), err, resp.Body)
	}
	if body.Status != status || body.Code != code {
		t.Fatalf("%sproblem = %d/%s, want %d/%s; body=%s", labelPrefix(label), body.Status, body.Code, status, code, resp.Body)
	}
}

func labelPrefix(label string) string {
	if label == "" {
		return ""
	}
	return label + " "
}

// RequireHeader asserts one exact response header value.
func RequireHeader(t Reporter, resp Response, name, want string) {
	t.Helper()
	if got := resp.Header.Get(name); got != want {
		t.Fatalf("header %s = %q, want %q; body=%s", name, got, want, resp.Body)
	}
}

// RequireContainsHeader asserts a header exists and contains a substring.
func RequireContainsHeader(t Reporter, resp Response, name, want string) {
	t.Helper()
	if got := resp.Header.Get(name); !strings.Contains(got, want) {
		t.Fatalf("header %s = %q, want substring %q; body=%s", name, got, want, resp.Body)
	}
}

// RequireProblemError asserts err is a boundary problem with matching status/code.
func RequireProblemError(t Reporter, err error, wantStatus int, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem %d %s, got nil", wantStatus, wantCode)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error is not a problem error: %v", err)
	}
	if boundary.Status != wantStatus || boundary.Code != wantCode {
		t.Fatalf("problem = %d/%s, want %d/%s (err=%v)", boundary.Status, boundary.Code, wantStatus, wantCode, err)
	}
}

// RequireProblemStatus asserts err is a boundary problem with matching status.
func RequireProblemStatus(t Reporter, err error, wantStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem status %d, got nil", wantStatus)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error is not a problem error: %v", err)
	}
	if boundary.Status != wantStatus {
		t.Fatalf("problem status = %d, want %d (code %s)", boundary.Status, wantStatus, boundary.Code)
	}
}

// RequireProblemCode asserts err is a boundary problem with matching code.
func RequireProblemCode(t Reporter, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", wantCode)
	}
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a problem.Error", err)
	}
	if boundary.Code != wantCode {
		t.Fatalf("code = %q, want %q (detail=%s)", boundary.Code, wantCode, boundary.Detail)
	}
}
