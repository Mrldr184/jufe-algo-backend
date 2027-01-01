package http

// The private PATCH /api/users/{id} guard rejects removed/unknown JSON members
// before decoding (the runtime binder would otherwise ignore them silently).

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func guardNext() (http.Handler, *[]byte, *bool) {
	var body []byte
	called := false
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}), &body, &called
}

func patchRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/users/0192f0c4-7a3b-7c4d-8e9f-000000000001", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestUserPatchGuardRejectsUnknownFields(t *testing.T) {
	for _, body := range []string{
		`{"name":"张三"}`,
		`{"email":"a@b.com"}`,
		`{"username":"ok","nickname":"x"}`,
	} {
		next, seen, called := guardNext()
		recorder := httptest.NewRecorder()
		(&PrivateHandler{}).StrictUserPatch(next).ServeHTTP(recorder, patchRequest(t, body))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %s = %d, want 400", body, recorder.Code)
		}
		if *called {
			t.Fatalf("body %s reached the handler", body)
		}
		if !strings.Contains(recorder.Body.String(), "INVALID_ARGUMENT") {
			t.Fatalf("body %s problem = %s, want INVALID_ARGUMENT", body, recorder.Body.String())
		}
		if len(*seen) != 0 {
			t.Fatalf("unexpected body read: %s", *seen)
		}
	}
}

func TestUserPatchGuardPassesDeclaredFieldsAndRestoresBody(t *testing.T) {
	const body = `{"username":"newname"}`
	next, seen, called := guardNext()
	recorder := httptest.NewRecorder()
	(&PrivateHandler{}).StrictUserPatch(next).ServeHTTP(recorder, patchRequest(t, body))
	if !*called || recorder.Code != http.StatusNoContent {
		t.Fatalf("declared field did not reach the handler: called=%v status=%d", *called, recorder.Code)
	}
	if !bytes.Equal(*seen, []byte(body)) {
		t.Fatalf("handler body = %q, want the original %q", *seen, body)
	}
}

func TestUserPatchGuardIgnoresOtherRoutes(t *testing.T) {
	next, _, called := guardNext()
	req := httptest.NewRequest(http.MethodPatch, "/api/classes/0192f0c4-7a3b-7c4d-8e9f-000000000001",
		strings.NewReader(`{"name":"x"}`))
	recorder := httptest.NewRecorder()
	(&PrivateHandler{}).StrictUserPatch(next).ServeHTTP(recorder, req)
	if !*called || recorder.Code != http.StatusNoContent {
		t.Fatalf("non-user route must pass through: called=%v status=%d", *called, recorder.Code)
	}
}
