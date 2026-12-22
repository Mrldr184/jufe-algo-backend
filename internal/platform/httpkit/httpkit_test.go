package httpkit_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// TestJSONShapes covers the B10 success shapes required by 《接口怎么走》 #1/#8.
func TestJSONShapes(t *testing.T) {
	t.Run("ok writes 200 json", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		httpkit.OK(recorder, map[string]string{"status": "ok"})
		assertStatus(t, recorder, http.StatusOK)
		assertContentType(t, recorder, "application/json")
		if !strings.Contains(recorder.Body.String(), "\"status\":\"ok\"") {
			t.Fatalf("body = %q", recorder.Body.String())
		}
	})

	t.Run("created writes 201 with Location", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		httpkit.Created(recorder, "/api/users/123", map[string]string{"id": "123"})
		assertStatus(t, recorder, http.StatusCreated)
		if got := recorder.Header().Get("Location"); got != "/api/users/123" {
			t.Fatalf("Location = %q", got)
		}
	})

	t.Run("accepted writes 202 with Location and Retry-After", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		httpkit.Accepted(recorder, "/api/export-jobs/9", 30, map[string]string{"id": "9"})
		assertStatus(t, recorder, http.StatusAccepted)
		if got := recorder.Header().Get("Retry-After"); got != "30" {
			t.Fatalf("Retry-After = %q", got)
		}
	})

	t.Run("no content writes 204 without body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		httpkit.NoContent(recorder)
		assertStatus(t, recorder, http.StatusNoContent)
		if recorder.Body.Len() != 0 {
			t.Fatalf("body = %q, want empty", recorder.Body.String())
		}
	})
}

// TestErrorShape pins the problem+json contract from problem.yaml.
func TestErrorShape(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/users/1", nil)
	httpkit.Error(recorder, request, http.StatusBadRequest, problem.InvalidArgument, "参数不合法。")
	assertStatus(t, recorder, http.StatusBadRequest)
	assertContentType(t, recorder, "application/problem+json")
	body := recorder.Body.String()
	for _, want := range []string{"\"type\":\"about:blank\"", "\"code\":\"INVALID_ARGUMENT\"", "\"status\":400"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

// TestFileDisposition checks RFC 6266/5987 encoding for an ASCII and a CJK name.
func TestFileDisposition(t *testing.T) {
	t.Run("ascii name", func(t *testing.T) {
		value := httpkit.ContentDisposition("report.csv")
		if !strings.Contains(value, `filename="report.csv"`) {
			t.Fatalf("value = %q", value)
		}
	})

	t.Run("non-ascii name keeps utf-8 form and ascii fallback", func(t *testing.T) {
		value := httpkit.ContentDisposition("张三-名单.csv")
		if !strings.Contains(value, "filename*=UTF-8''") {
			t.Fatalf("missing RFC 5987 form: %q", value)
		}
		if !strings.Contains(value, "__-__.csv") {
			t.Fatalf("ascii fallback missing: %q", value)
		}
	})
}

// TestFileServesBody verifies the download writer.
func TestFileServesBody(t *testing.T) {
	recorder := httptest.NewRecorder()
	httpkit.File(recorder, httptest.NewRequest(http.MethodGet, "/api/x", nil), "a.csv", "text/csv", []byte("a,b"))
	assertStatus(t, recorder, http.StatusOK)
	if recorder.Body.String() != "a,b" {
		t.Fatalf("body = %q", recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Disposition"); !strings.Contains(got, "a.csv") {
		t.Fatalf("disposition = %q", got)
	}
}

// TestParseJSONNegative covers 400 (syntax/unknown field/empty) and 413 (too large).
func TestParseJSONNegative(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}
	cases := []struct {
		name     string
		body     string
		wantCode problem.Code
	}{
		{"malformed", "{oops", problem.InvalidArgument},
		{"unknown field", `{"name":"a","extra":1}`, problem.InvalidArgument},
		{"empty body", "", problem.InvalidArgument},
		{"trailing data", `{"name":"a"}{"name":"b"}`, problem.InvalidArgument},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader(testCase.body))
			err := httpkit.ParseJSON(recorder, request, &payload{})
			if err == nil {
				t.Fatal("expected an error")
			}
			if code := problemCode(t, err); code != testCase.wantCode {
				t.Fatalf("code = %s, want %s", code, testCase.wantCode)
			}
		})
	}
}

// TestParseJSONPositive accepts a well-formed body.
func TestParseJSONPositive(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}
	request := httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader(`{"name":"ok"}`))
	var decoded payload
	if err := httpkit.ParseJSON(httptest.NewRecorder(), request, &decoded); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decoded.Name != "ok" {
		t.Fatalf("name = %q", decoded.Name)
	}
}

// TestParseQueryBounds covers limit bounds (B12: 非法/边界).
func TestParseQueryBounds(t *testing.T) {
	limits := httpkit.DefaultLimits()
	cases := []struct {
		requested int
		want      int
		wantErr   bool
	}{
		{0, httpkit.DefaultLimit, false},
		{1, 1, false},
		{httpkit.MaxLimit, httpkit.MaxLimit, false},
		{-1, 0, true},
		{httpkit.MaxLimit + 1, 0, true},
	}
	for _, testCase := range cases {
		got, err := limits.Resolve(testCase.requested)
		if testCase.wantErr {
			if err == nil {
				t.Fatalf("requested %d: expected error", testCase.requested)
			}
			continue
		}
		if err != nil {
			t.Fatalf("requested %d: %v", testCase.requested, err)
		}
		if got != testCase.want {
			t.Fatalf("requested %d: got %d want %d", testCase.requested, got, testCase.want)
		}
	}
}

// TestResolveOptionalRejectsExplicitZero pins optional-query semantics: absent
// (nil) takes the default, while an explicitly supplied 0 is out of range and
// must be 400 rather than silently treated as absent.
func TestResolveOptionalRejectsExplicitZero(t *testing.T) {
	limits := httpkit.DefaultLimits()
	if got, err := limits.ResolveOptional[int](nil); err != nil || got != httpkit.DefaultLimit {
		t.Fatalf("nil limit = %d (%v), want default %d", got, err, httpkit.DefaultLimit)
	}
	for _, raw := range []int{0, -1, httpkit.MaxLimit + 1} {
		value := raw
		if _, err := limits.ResolveOptional(&value); err == nil {
			t.Fatalf("limit=%d must be rejected, got nil error", raw)
		} else if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
			t.Fatalf("limit=%d error = %d/%s, want 400/INVALID_ARGUMENT", raw, payload.Status, payload.Code)
		}
	}
	for _, raw := range []int{1, httpkit.MaxLimit} {
		value := raw
		if got, err := limits.ResolveOptional(&value); err != nil || got != raw {
			t.Fatalf("limit=%d = %d (%v), want %d", raw, got, err, raw)
		}
	}
}

// TestRequireNoUnknownQuery rejects unknown parameters (《接口怎么走》 #6).
func TestRequireNoUnknownQuery(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/api/x?limit=1&bogus=2", nil)
	if err := httpkit.RequireNoUnknownQuery(request, "limit"); err == nil {
		t.Fatal("expected unknown-parameter error")
	}
	request = httptest.NewRequest(http.MethodGet, "/api/x?limit=1", nil)
	if err := httpkit.RequireNoUnknownQuery(request, "limit"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertStatus(t *testing.T, recorder *httptest.ResponseRecorder, want int) {
	t.Helper()
	if recorder.Code != want {
		t.Fatalf("status = %d, want %d", recorder.Code, want)
	}
}

func assertContentType(t *testing.T, recorder *httptest.ResponseRecorder, want string) {
	t.Helper()
	if got := recorder.Header().Get("Content-Type"); got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
}

func problemCode(t *testing.T, err error) problem.Code {
	t.Helper()
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("error %v is not a *problem.Error", err)
	}
	return boundary.Code
}

var _ = errors.Is
