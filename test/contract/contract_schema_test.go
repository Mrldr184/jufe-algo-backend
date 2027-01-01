package contract_test

// 契约测试基座接入点。
//
// 背景： 期间 test/contract 被拆成 test/{router,security,unit,integration}，
// 本文件因此以「合入点」形式存在：用 test/contractkit 的 kin-openapi 基座，对**真实生产代码**
// 产生的响应做 schema 级校验（而不是手写字段循环），保证 `go test ./test/contract/...` 仍是一条
// 可执行的契约门禁。
//
// 覆盖边界（如实说明）：
//   - 404/405/problem 由 internal/platform/httpapi 的 ProblemFallback 产出，**可 import**，因此校验的是
//     真实响应；
//   - /api/auth/session 的 handler 在 internal/iam，其真实响应的会话/CSRF 行为由 test/security 覆盖；
//     本文只校验 public.yaml 的 Session schema 与示例体，避免在契约包里重复搭业务栈；
//   - GET /healthz 按 root.yaml 注释「不属于本契约 operation」，不做 OpenAPI 校验。

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/test/contractkit"
)

// newPlatformRouter mounts the production platform chain with the three session
// operations (same shape as the generated strict handler) so 404/405 rewriting is real.
func newPlatformRouter(t *testing.T) *httpapi.Router {
	t.Helper()
	public := http.NewServeMux()
	public.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, sessionExample)
	})
	public.HandleFunc("POST /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Path: "/", HttpOnly: true})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, sessionExample)
	})
	public.HandleFunc("DELETE /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(http.StatusNoContent)
	})
	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public: public,
		Health: httpapi.HealthHandler(httpapi.HealthDeps{Version: "test"}),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// sessionExample is the shape pinned by public.yaml components.schemas.Session.
// must_change_password is a required member (public.yaml#Session.required) since the
// seed/temporary-password verdict landed, hence it appears here too.
const sessionExample = `{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo","must_change_password":false}`

func send(t *testing.T, router http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func spec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	return doc
}

// loadContractFile loads and validates one standalone contract document
// (private.yaml or public.yaml) referenced by root.yaml.
func loadContractFile(t *testing.T, name string) *openapi3.T {
	t.Helper()
	root, err := contractkit.SpecPath()
	if err != nil {
		t.Fatalf("locate contract: %v", err)
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(filepath.Join(filepath.Dir(root), name))
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		t.Fatalf("%s invalid: %v", name, err)
	}
	return doc
}

// TestUnknownPath404IsSchemaValidProblem covers 《接口怎么走》 #2 + 《测试怎么做》 for the real
// ProblemFallback output, validated against the shared components/problem.yaml schema.
func TestUnknownPath404IsSchemaValidProblem(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodGet, "/api/nope")
	contractkit.AssertProblem(t, spec(t), "router-fallback 404 GET /api/nope", rec.Code, rec.Header(), rec.Body.Bytes(), "NOT_FOUND")
}

// TestWrongMethod405IsSchemaValidProblem covers the 405 fallback (problem+json, not text/plain).
func TestWrongMethod405IsSchemaValidProblem(t *testing.T) {
	rec := send(t, newPlatformRouter(t), http.MethodPut, "/api/auth/session")
	contractkit.AssertProblem(t, spec(t), "router-fallback 405 PUT /api/auth/session", rec.Code, rec.Header(), rec.Body.Bytes(), "METHOD_NOT_ALLOWED")
}

// TestSessionExampleMatchesSpecSchema proves the documented Session shape really is
// schema-valid (postAuthSession 200 / getAuthSession 200 共用 components.schemas.Session).
func TestSessionExampleMatchesSpecSchema(t *testing.T) {
	doc := spec(t)
	header := http.Header{"Content-Type": []string{"application/json"}}
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, []byte(sessionExample)); err != nil {
		t.Fatalf("documented Session example violates spec: %v", err)
	}
	if err := contractkit.CheckResponse(doc, "getAuthSession", http.StatusOK, header, []byte(sessionExample)); err != nil {
		t.Fatalf("documented Session example violates getAuthSession 200: %v", err)
	}

	// Both values of the boolean member are legal; only its absence is a contract
	// violation (public.yaml#Session.required lists it).
	mustChange := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo","must_change_password":true}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, mustChange); err != nil {
		t.Fatalf("must_change_password=true must be schema-valid: %v", err)
	}

	// Reverse verification: dropping the member must be rejected, so this test cannot
	// silently pass if the fixture and the spec drift apart again.
	missing := []byte(`{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo"}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, missing); err == nil {
		t.Fatalf("session body without must_change_password must be rejected (required member)")
	}
}

// TestMutationIsCaught is the in-tree reverse verification: a response that drops a
// required member or changes a type must be rejected, with a locatable message.
func TestMutationIsCaught(t *testing.T) {
	doc := spec(t)
	header := http.Header{"Content-Type": []string{"application/json"}}

	mutated := []byte(`{"user":{"id":"not-a-uuid","username":"s","name":"n","role":"STUDENT"},"csrf_token":123}`)
	if err := contractkit.CheckResponse(doc, "postAuthSession", http.StatusOK, header, mutated); err == nil {
		t.Fatalf("mutated response must be rejected (negative verification C)")
	}
}
