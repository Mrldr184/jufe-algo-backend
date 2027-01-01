package testutil

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// fakeReporter captures assertion failures so negative paths can be tested.
// Fatalf aborts like *testing.T does, via a panic caught by failureMessage.
type fakeReporter struct {
	helpers int
	message string
}

type fatalFailure struct{ message string }

func (r *fakeReporter) Helper() { r.helpers++ }

func (r *fakeReporter) Fatalf(format string, args ...any) {
	r.message = strings.TrimSpace(fmt.Sprintf(format, args...))
	panic(fatalFailure{message: r.message})
}

func failureMessage(t *testing.T, call func(*fakeReporter)) (*fakeReporter, string) {
	t.Helper()
	reporter := &fakeReporter{}
	var message string
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				failure, ok := recovered.(fatalFailure)
				if !ok {
					panic(recovered)
				}
				message = failure.message
			}
		}()
		call(reporter)
	}()
	if message == "" {
		t.Fatal("expected assertion failure, got none")
	}
	return reporter, message
}

func TestServeReadsResponsesAndRequestID(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Answer", "yes")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/x", nil)
	req.Header.Set("X-Request-ID", "trace-1")
	resp := Serve(t, handler, req)
	if resp.Status != http.StatusCreated || resp.RequestID != "trace-1" {
		t.Fatalf("response = %+v", resp)
	}
	if resp.Header.Get("X-Answer") != "yes" {
		t.Fatalf("header missing: %v", resp.Header)
	}
	if DecodeMap(t, resp)["ok"] != true {
		t.Fatalf("body = %s", resp.Body)
	}
	if !strings.Contains(resp.String(), "status=201") {
		t.Fatalf("String() = %q", resp.String())
	}
}

func TestFromRecorderCopiesBodyAndStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(rec, `{"id":"x"}`)
	resp := FromRecorder(rec)
	if resp.Status != http.StatusAccepted || DecodeMap(t, resp)["id"] != "x" {
		t.Fatalf("response = %+v", resp)
	}
	resp.Body[0] = 'X'
	if rec.Body.String() == string(resp.Body) {
		t.Fatal("FromRecorder must copy the recorded body")
	}
}

func TestJSONBytesAndDecode(t *testing.T) {
	raw := JSONBytes(t, map[string]any{"name": "测试"})
	if got := DecodeMapBytes(t, raw)["name"]; got != "测试" {
		t.Fatalf("decoded = %v", got)
	}
	typed := DecodeJSON[struct {
		Name string `json:"name"`
	}](t, Response{Body: raw})
	if typed.Name != "测试" {
		t.Fatalf("typed = %+v", typed)
	}
}

func TestDoJSONAndSend(t *testing.T) {
	var gotBody, gotHeader, gotMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotHeader = r.Header.Get("X-Test")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	resp := DoJSON(t, server.Client(), http.MethodPost, server.URL+"/api/x", map[string]string{"name": "值"},
		func(req *http.Request) { req.Header.Set("X-Test", "yes") })
	if resp.Status != http.StatusCreated || DecodeMap(t, resp)["ok"] != true {
		t.Fatalf("response = %+v", resp)
	}
	if gotMethod != http.MethodPost || gotHeader != "yes" || gotBody != `{"name":"值"}` {
		t.Fatalf("server saw %s %q %q", gotMethod, gotHeader, gotBody)
	}

	empty := DoJSON(t, server.Client(), http.MethodGet, server.URL+"/api/x", nil, nil)
	if empty.Status != http.StatusCreated {
		t.Fatalf("nil payload status = %d", empty.Status)
	}

	sent := Send(t, nil, http.MethodGet, server.URL+"/api/x", nil, "", nil)
	if sent.Status != http.StatusCreated || !strings.Contains(sent.String(), "201") {
		t.Fatalf("Send response = %+v", sent)
	}
}

func TestRequireStatusAndProblemPass(t *testing.T) {
	resp := Response{Status: http.StatusBadRequest,
		Header: http.Header{"Content-Type": []string{"application/problem+json"}},
		Body:   []byte(`{"status":400,"code":"INVALID_ARGUMENT"}`)}
	RequireProblem(t, resp, http.StatusBadRequest, problem.InvalidArgument)
	RequireStatus(t, resp, http.StatusBadRequest)
	RequireHeader(t, Response{Header: http.Header{"X-A": []string{"value"}}}, "X-A", "value")
	RequireContainsHeader(t, Response{Header: http.Header{"X-A": []string{"a-b-c"}}}, "X-A", "b")
}

func TestRequireHelpersReportFailures(t *testing.T) {
	reporter := &fakeReporter{}
	RequireStatus(reporter, Response{Status: http.StatusOK}, http.StatusOK)
	if reporter.helpers == 0 {
		t.Fatal("assertion helper must call Helper()")
	}

	_, message := failureMessage(t, func(r *fakeReporter) {
		RequireStatus(r, Response{Status: http.StatusNoContent}, http.StatusOK)
	})
	if !strings.Contains(message, "status = 204, want 200") {
		t.Fatalf("status failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireProblem(r, Response{Status: http.StatusBadRequest, Header: http.Header{},
			Body: []byte(`{"status":400,"code":"INVALID_ARGUMENT"}`)}, http.StatusBadRequest, problem.InvalidArgument)
	})
	if !strings.Contains(message, "application/problem+json") {
		t.Fatalf("content-type failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireProblem(r, Response{Status: http.StatusBadRequest,
			Header: http.Header{"Content-Type": []string{"application/problem+json"}},
			Body:   []byte(`{"status":400,"code":"NOT_FOUND"}`)}, http.StatusBadRequest, problem.InvalidArgument)
	})
	if !strings.Contains(message, "400/NOT_FOUND, want 400/INVALID_ARGUMENT") {
		t.Fatalf("code failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireProblem(r, Response{Status: http.StatusBadRequest,
			Header: http.Header{"Content-Type": []string{"application/problem+json"}},
			Body:   []byte("not json")}, http.StatusBadRequest, problem.InvalidArgument)
	})
	if !strings.Contains(message, "decode problem") {
		t.Fatalf("decode failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireProblemLabeled(r, "ctx", Response{Status: http.StatusBadRequest,
			Header: http.Header{"Content-Type": []string{"application/problem+json"}},
			Body:   []byte(`{"status":400,"code":"NOT_FOUND"}`)}, http.StatusBadRequest, problem.InvalidArgument)
	})
	if !strings.Contains(message, "ctx problem = 400/NOT_FOUND, want 400/INVALID_ARGUMENT") {
		t.Fatalf("labeled failure = %q", message)
	}

	withParams := Response{Status: http.StatusBadRequest,
		Header: http.Header{"Content-Type": []string{"application/problem+json; charset=utf-8"}},
		Body:   []byte(`{"status":400,"code":"INVALID_ARGUMENT"}`)}
	RequireProblem(t, withParams, http.StatusBadRequest, problem.InvalidArgument)
	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireProblemExact(r, withParams, http.StatusBadRequest, problem.InvalidArgument)
	})
	if !strings.Contains(message, "content-type") {
		t.Fatalf("exact content-type failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireHeader(r, Response{Header: http.Header{"X-A": []string{"no"}}}, "X-A", "yes")
	})
	if !strings.Contains(message, "header X-A") {
		t.Fatalf("header failure = %q", message)
	}

	_, message = failureMessage(t, func(r *fakeReporter) {
		RequireContainsHeader(r, Response{Header: http.Header{"X-A": []string{"no"}}}, "X-A", "yes")
	})
	if !strings.Contains(message, "substring") {
		t.Fatalf("substring failure = %q", message)
	}
}

func TestRequireProblemErrorHelpers(t *testing.T) {
	err := problem.ErrForbidden("no").WithStatus(http.StatusForbidden)
	RequireProblemError(t, err, http.StatusForbidden, problem.PermissionDenied)
	RequireProblemStatus(t, err, http.StatusForbidden)
	RequireProblemCode(t, err, problem.PermissionDenied)

	for name, call := range map[string]func(*fakeReporter){
		"nil": func(r *fakeReporter) { RequireProblemError(r, nil, 403, problem.PermissionDenied) },
		"plain": func(r *fakeReporter) {
			RequireProblemError(r, errors.New("boom"), 403, problem.PermissionDenied)
		},
		"status": func(r *fakeReporter) { RequireProblemStatus(r, err, http.StatusNotFound) },
		"code":   func(r *fakeReporter) { RequireProblemCode(r, err, problem.NotFound) },
	} {
		_, message := failureMessage(t, call)
		if name == "" || message == "" {
			t.Fatalf("%s: empty failure", name)
		}
	}
}
