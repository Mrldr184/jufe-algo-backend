package contractkit_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"jufe-algo/test/contractkit"
)

// sprintf keeps the fake reporter signature close to testing.T.Errorf.
func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

// fakeReporter records Errorf calls so a test can prove that a mutation is
// actually caught (negative verification, requirement C).
type fakeReporter struct {
	failures []string
}

func (f *fakeReporter) Helper() {}

func (f *fakeReporter) Errorf(format string, args ...any) {
	f.failures = append(f.failures, strings.TrimSpace(sprintf(format, args...)))
}

// TestLoadSpec validates that the merged document (root + external refs) loads
// and passes kin-openapi Validate — this is the base of every other assertion.
func TestLoadSpec(t *testing.T) {
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	again, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("second LoadSpec: %v", err)
	}
	if doc != again {
		t.Fatal("LoadSpec must return the cached shared document")
	}
	if _, err := contractkit.FindOperation(doc, "getAuthSession"); err != nil {
		t.Fatalf("FindOperation(getAuthSession): %v", err)
	}
	ref, err := contractkit.FindOperation(doc, "postAuthSession")
	if err != nil {
		t.Fatalf("FindOperation(postAuthSession): %v", err)
	}
	if ref.Method != http.MethodPost || ref.Path != "/api/auth/session" {
		t.Fatalf("postAuthSession resolved to %s %s, want POST /api/auth/session", ref.Method, ref.Path)
	}
	if _, err := contractkit.FindOperation(doc, "noSuchOperation"); err == nil {
		t.Fatalf("FindOperation(noSuchOperation) must fail for unknown operationId")
	}
}

// TestCheckResponseAcceptsValidSession pins the happy path: a body matching
// components/schemas/Session passes schema validation.
func TestCheckResponseAcceptsValidSession(t *testing.T) {
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	// must_change_password is required by public.yaml components.schemas.Session
	// (seed/temporary-password verdict), so the happy-path fixture carries it.
	body := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo","must_change_password":false}`)
	header := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, body); err != nil {
		t.Fatalf("valid session body rejected: %v", err)
	}

	// Negative verification C.1: csrf_token as a number must fail schema validation.
	bad := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT"},"csrf_token":123}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, bad); err == nil {
		t.Fatalf("csrf_token as number must be rejected by schema (negative verification)")
	}

	// Negative verification C.2: undeclared status must fail.
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusTeapot, header, body); err == nil {
		t.Fatalf("status 418 is not declared for postAuthSession and must fail")
	}

	// Negative verification C.4: the new required member must be enforced both ways.
	// (a) true is a legal value — the boolean is not value-constrained.
	withTrue := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo","must_change_password":true}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, withTrue); err != nil {
		t.Fatalf("must_change_password=true must be accepted: %v", err)
	}
	// (b) omitting it must fail, otherwise the fixture could silently drop it again.
	withoutFlag := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo"}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, withoutFlag); err == nil {
		t.Fatalf("session body without must_change_password must be rejected (required member)")
	}

	// Negative verification C.3: wrong Content-Type must fail.
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, http.Header{"Content-Type": []string{"text/plain"}}, body); err == nil {
		t.Fatalf("text/plain must be rejected for a declared application/json response")
	}
}

// TestAssertProblemCatchesMutations is the required reverse verification: the
// same response passes before mutation and is reported (located) after it.
func TestAssertProblemCatchesMutations(t *testing.T) {
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	valid := []byte(`{"type":"about:blank","title":"Unauthenticated","status":401,"detail":"请先登录。","instance":"/api/auth/session","code":"UNAUTHENTICATED","trace_id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab"}`)
	header := http.Header{"Content-Type": []string{"application/problem+json"}}

	ok := &fakeReporter{}
	contractkit.AssertProblem(ok, doc, "getAuthSession", http.StatusUnauthorized, header, valid, "UNAUTHENTICATED")
	if len(ok.failures) != 0 {
		t.Fatalf("valid problem body reported failures: %v", ok.failures)
	}

	cases := []struct {
		name     string
		body     string
		wantCode string
	}{
		{"status-as-string", `{"type":"about:blank","title":"Unauthenticated","status":"401","detail":"x","instance":"/api/auth/session","code":"UNAUTHENTICATED","trace_id":"t"}`, "UNAUTHENTICATED"},
		{"code-removed", `{"type":"about:blank","title":"Unauthenticated","status":401,"detail":"x","instance":"/api/auth/session","trace_id":"t"}`, "UNAUTHENTICATED"},
		{"trace-id-removed", `{"type":"about:blank","title":"Unauthenticated","status":401,"detail":"x","instance":"/api/auth/session","code":"UNAUTHENTICATED"}`, "UNAUTHENTICATED"},
		{"wrong-code", string(valid), "NOT_FOUND"},
		{"status-mismatch", `{"type":"about:blank","title":"Unauthenticated","status":403,"detail":"x","instance":"/api/auth/session","code":"UNAUTHENTICATED","trace_id":"t"}`, "UNAUTHENTICATED"},
		{"unknown-member", `{"type":"about:blank","title":"Unauthenticated","status":401,"detail":"x","instance":"/api/auth/session","code":"UNAUTHENTICATED","trace_id":"t","extra":"boom"}`, "UNAUTHENTICATED"},
	}
	for _, tc := range cases {
		reporter := &fakeReporter{}
		contractkit.AssertProblem(reporter, doc, "getAuthSession", http.StatusUnauthorized, header, []byte(tc.body), tc.wantCode)
		if len(reporter.failures) == 0 {
			t.Fatalf("mutation %q was NOT caught by AssertProblem (negative verification failed)", tc.name)
		}
		if !strings.Contains(reporter.failures[0], "operationId=") || !strings.Contains(reporter.failures[0], "body:") {
			t.Fatalf("mutation %q failure message lacks locator (operationId/status/body): %q", tc.name, reporter.failures[0])
		}
	}

	// Wrong media type must also fail.
	reporter := &fakeReporter{}
	contractkit.AssertProblem(reporter, doc, "getAuthSession", http.StatusUnauthorized,
		http.Header{"Content-Type": []string{"application/json"}}, valid, "UNAUTHENTICATED")
	if len(reporter.failures) == 0 {
		t.Fatalf("application/json must be rejected for problem+json")
	}
}

// TestProblemSchemaExists proves the shared problem schema resolves from the
// merged document (root.yaml pulls it in through errors.yaml responses).
func TestProblemSchemaExists(t *testing.T) {
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("LoadSpec: %v", err)
	}
	schema, err := contractkit.ProblemSchema(doc)
	if err != nil || schema == nil {
		t.Fatalf("ProblemSchema: schema=%v err=%v", schema, err)
	}
}

// TestAssertPage verifies the cursor-Page helper with a synthetic body (the
// helper must work independently of any concrete list operation).
func TestAssertPage(t *testing.T) {
	good := []byte(`{"items":[],"self":"/api/x?limit=20","first":"/api/x?limit=20","prev":null,"next":null,"last":"/api/x?limit=20"}`)
	reporter := &fakeReporter{}
	contractkit.AssertPage(reporter, "listSomething", good)
	if len(reporter.failures) != 0 {
		t.Fatalf("valid page reported failures: %v", reporter.failures)
	}

	forwardOnly := []byte(`{"items":[],"self":"/api/x?limit=20","first":"/api/x?limit=20","prev":null,"next":null,"last":""}`)
	reporter = &fakeReporter{}
	contractkit.AssertPage(reporter, "listSomething", forwardOnly)
	if len(reporter.failures) != 0 {
		t.Fatalf("valid forward-only page (last=\"\") reported failures: %v", reporter.failures)
	}
	for _, bad := range [][]byte{
		[]byte(`{"items":[],"self":"/api/x?limit=20","first":"/api/x?limit=20","prev":null,"next":null,"last":7}`),
		[]byte(`{"items":[],"self":"","first":"/api/x?limit=20","prev":null,"next":null,"last":""}`),
		[]byte(`{"items":[],"self":"/api/x?limit=20","first":"/api/x?limit=20","prev":null,"next":null,"last":null}`),
		[]byte(`{"items":[],"self":"/api/x?limit=20","first":"/api/x?limit=20","prev":"","next":null,"last":""}`),
	} {
		reporter = &fakeReporter{}
		contractkit.AssertPage(reporter, "listSomething", bad)
		if len(reporter.failures) == 0 {
			t.Fatalf("malformed page links must be rejected: %s", bad)
		}
	}

	badTotal := []byte(`{"items":[],"self":"s","first":"f","prev":null,"next":null,"last":"l","total":3}`)
	reporter = &fakeReporter{}
	contractkit.AssertPage(reporter, "listSomething", badTotal)
	if len(reporter.failures) == 0 {
		t.Fatalf("page with total must be rejected (cursor pagination only)")
	}

	missing := []byte(`{"items":[]}`)
	reporter = &fakeReporter{}
	contractkit.AssertPage(reporter, "listSomething", missing)
	if len(reporter.failures) == 0 {
		t.Fatalf("page missing members must be rejected")
	}
}
