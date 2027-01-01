package contract_test

// L4 contract layer: process-cached specs, helpers, and real router fallback checks.
// Pure validator self-checks live in test/contractkit; real HTTP responses are
// validated beside the handlers (test/api, test/w5, internal/*).

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/test/contractkit"
)

// contractFile caches one standalone contract document (private.yaml/public.yaml)
// loaded and validated once per test process; root.yaml is cached in contractkit.LoadSpec.
type contractFile struct {
	once sync.Once
	doc  *openapi3.T
	err  error
}

var contractFiles sync.Map // filename -> *contractFile

func loadContractFile(t *testing.T, name string) *openapi3.T {
	t.Helper()
	actual, _ := contractFiles.LoadOrStore(name, &contractFile{})
	entry := actual.(*contractFile)
	entry.once.Do(func() {
		root, err := contractkit.SpecPath()
		if err != nil {
			entry.err = err
			return
		}
		loader := openapi3.NewLoader()
		loader.IsExternalRefsAllowed = true
		doc, err := loader.LoadFromFile(filepath.Join(filepath.Dir(root), name))
		if err != nil {
			entry.err = fmt.Errorf("load %s: %w", name, err)
			return
		}
		if err := doc.Validate(loader.Context); err != nil {
			entry.err = fmt.Errorf("%s invalid: %w", name, err)
			return
		}
		entry.doc = doc
	})
	if entry.err != nil {
		t.Fatalf("contract file: %v", entry.err)
	}
	return entry.doc
}

func spec(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := contractkit.LoadSpec()
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	return doc
}

func privateSpec(t *testing.T) *openapi3.T {
	t.Helper()
	return loadContractFile(t, "private.yaml")
}

func publicSpec(t *testing.T) *openapi3.T {
	t.Helper()
	return loadContractFile(t, "public.yaml")
}

func schemaOf(t *testing.T, doc *openapi3.T, name string) *openapi3.Schema {
	t.Helper()
	ref, ok := doc.Components.Schemas[name]
	if !ok || ref == nil || ref.Value == nil {
		t.Fatalf("schema %q missing from contract", name)
	}
	return ref.Value
}

func opOf(t *testing.T, doc *openapi3.T, operationID, method, path string) *openapi3.Operation {
	t.Helper()
	ref, err := contractkit.FindOperation(doc, operationID)
	if err != nil {
		t.Fatalf("operationId %q: %v", operationID, err)
	}
	if ref.Method != method || ref.Path != path {
		t.Fatalf("%s = %s %s, want %s %s", operationID, ref.Method, ref.Path, method, path)
	}
	return ref.Operation
}

func parameterOf(t *testing.T, doc *openapi3.T, operationID, in, name string) *openapi3.Parameter {
	t.Helper()
	ref, err := contractkit.FindOperation(doc, operationID)
	if err != nil {
		t.Fatalf("operationId %q: %v", operationID, err)
	}
	match := func(params openapi3.Parameters) *openapi3.Parameter {
		for _, param := range params {
			if param != nil && param.Value != nil && param.Value.In == in && param.Value.Name == name {
				return param.Value
			}
		}
		return nil
	}
	if param := match(ref.Operation.Parameters); param != nil {
		return param
	}
	if item, ok := doc.Paths.Map()[ref.Path]; ok && item != nil {
		if param := match(item.Parameters); param != nil {
			return param
		}
	}
	t.Fatalf("%s does not declare %s parameter %q", operationID, in, name)
	return nil
}

func responseSchema(t *testing.T, operationID string, op *openapi3.Operation, status int) *openapi3.Schema {
	t.Helper()
	response := op.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s declares no %d response", operationID, status)
	}
	media := response.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("%s %d has no application/json schema", operationID, status)
	}
	return media.Schema.Value
}

func requestSchema(t *testing.T, operationID string, op *openapi3.Operation) *openapi3.Schema {
	t.Helper()
	if op.RequestBody == nil || op.RequestBody.Value == nil {
		t.Fatalf("%s declares no request body", operationID)
	}
	media, ok := op.RequestBody.Value.Content["application/json"]
	if !ok || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("%s request body has no application/json schema", operationID)
	}
	return media.Schema.Value
}

func requireRequired(t *testing.T, schema *openapi3.Schema, label string, want ...string) {
	t.Helper()
	for _, member := range want {
		if !slices.Contains(schema.Required, member) {
			t.Errorf("%s.required is missing %q (required: %v)", label, member, schema.Required)
		}
	}
}

func requireRequiredExact(t *testing.T, schema *openapi3.Schema, label string, want ...string) {
	t.Helper()
	requireRequired(t, schema, label, want...)
	if len(schema.Required) != len(want) {
		t.Errorf("%s.required = %v, want exactly %v", label, schema.Required, want)
	}
}

func requireOptional(t *testing.T, schema *openapi3.Schema, label string, optional ...string) {
	t.Helper()
	for _, member := range optional {
		if slices.Contains(schema.Required, member) {
			t.Errorf("%s.%s must stay optional", label, member)
		}
	}
}

func requireProperties(t *testing.T, schema *openapi3.Schema, label string, want ...string) {
	t.Helper()
	for _, member := range want {
		if _, ok := schema.Properties[member]; !ok {
			t.Errorf("%s.%s missing from contract", label, member)
		}
	}
}

func requireAbsentProperties(t *testing.T, schema *openapi3.Schema, label string, retired ...string) {
	t.Helper()
	for _, member := range retired {
		if _, ok := schema.Properties[member]; ok {
			t.Errorf("%s.%s still declared (retired member must stay gone)", label, member)
		}
	}
}

func requireClosed(t *testing.T, schema *openapi3.Schema, label string) {
	t.Helper()
	if schema.AdditionalProperties.Has == nil || *schema.AdditionalProperties.Has {
		t.Errorf("%s must explicitly set additionalProperties:false", label)
	}
}

func requireStatuses(t *testing.T, operationID string, op *openapi3.Operation, want ...string) {
	t.Helper()
	got := make([]string, 0, len(op.Responses.Map()))
	present := make(map[string]bool, len(op.Responses.Map()))
	for status := range op.Responses.Map() {
		got = append(got, status)
		present[status] = true
	}
	expected := make(map[string]bool, len(want))
	for _, status := range want {
		expected[status] = true
		if !present[status] {
			t.Errorf("%s does not declare status %s (declared: %v)", operationID, status, got)
		}
	}
	for _, status := range got {
		if !expected[status] {
			t.Errorf("%s declares unexpected status %s (declared: %v)", operationID, status, got)
		}
	}
}

func requireNoContent(t *testing.T, operationID string, op *openapi3.Operation, status int) {
	t.Helper()
	response := op.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s does not declare status %d", operationID, status)
	}
	if len(response.Value.Content) != 0 {
		t.Fatalf("%s %d must declare no body, got %v", operationID, status, response.Value.Content)
	}
}

// requireProblemResponse keeps failure responses on problem+json (never text/plain).
func requireProblemResponse(t *testing.T, operationID string, op *openapi3.Operation, statuses ...int) {
	t.Helper()
	for _, status := range statuses {
		response := op.Responses.Status(status)
		if response == nil || response.Value == nil {
			t.Fatalf("%s does not declare status %d", operationID, status)
		}
		media := response.Value.Content["application/problem+json"]
		if media == nil || media.Schema == nil || media.Schema.Value == nil {
			t.Errorf("%s %d must declare application/problem+json schema", operationID, status)
		}
	}
}

func requireCSRF(t *testing.T, doc *openapi3.T, operationID string) {
	t.Helper()
	if param := parameterOf(t, doc, operationID, "header", "X-CSRF-Token"); !param.Required {
		t.Errorf("%s: X-CSRF-Token must be required on unsafe methods", operationID)
	}
}

func requireStringLimits(t *testing.T, operationID, name string, param *openapi3.Parameter, minLen, maxLen uint64) {
	t.Helper()
	if param.Schema == nil || param.Schema.Value == nil {
		t.Fatalf("%s.%s has no schema", operationID, name)
	}
	requireStringLimitsSchema(t, operationID+"."+name, param.Schema.Value, minLen, maxLen)
}

func requireStringLimitsSchema(t *testing.T, label string, schema *openapi3.Schema, minLen, maxLen uint64) {
	t.Helper()
	if schema == nil || schema.Type == nil || !schema.Type.Is("string") {
		t.Fatalf("%s must be a string", label)
	}
	gotMax := uint64(0)
	if schema.MaxLength != nil {
		gotMax = *schema.MaxLength
	}
	if schema.MinLength != minLen || (maxLen > 0 && gotMax != maxLen) {
		t.Errorf("%s length = %d..%d, want %d..%d", label, schema.MinLength, gotMax, minLen, maxLen)
	}
}

func requireNullableStringLimits(t *testing.T, label string, schema *openapi3.Schema, minLen, maxLen uint64) {
	t.Helper()
	requireType(t, label, schema, "string", "null")
	gotMax := uint64(0)
	if schema.MaxLength != nil {
		gotMax = *schema.MaxLength
	}
	if schema.MinLength != minLen || gotMax != maxLen {
		t.Errorf("%s length = %d..%d, want %d..%d", label, schema.MinLength, gotMax, minLen, maxLen)
	}
}

func requireEnumExact(t *testing.T, label string, schema *openapi3.Schema, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(schema.Enum))
	for _, value := range schema.Enum {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s enum contains non-string %v", label, value)
		}
		got[text] = true
	}
	if len(got) != len(want) {
		t.Fatalf("%s enum = %v, want exactly %v", label, schema.Enum, want)
	}
	for _, value := range want {
		if !got[value] {
			t.Fatalf("%s enum = %v, want %q", label, schema.Enum, value)
		}
	}
}

func requireEnumContains(t *testing.T, label string, schema *openapi3.Schema, want ...string) {
	t.Helper()
	got := make(map[string]bool, len(schema.Enum))
	for _, value := range schema.Enum {
		if text, ok := value.(string); ok {
			got[text] = true
		}
	}
	for _, value := range want {
		if !got[value] {
			t.Errorf("%s enum does not accept %q (enum: %v)", label, value, schema.Enum)
		}
	}
}

func requireType(t *testing.T, label string, schema *openapi3.Schema, types ...string) {
	t.Helper()
	if schema == nil || schema.Type == nil {
		t.Fatalf("%s has no type", label)
	}
	for _, typ := range types {
		if !schema.Type.Includes(typ) {
			t.Errorf("%s type = %v, want %v", label, schema.Type, types)
		}
	}
}

func requireIntegerSchema(t *testing.T, label string, schema *openapi3.Schema) {
	t.Helper()
	if schema == nil || schema.Type == nil || !schema.Type.Is("integer") {
		t.Fatalf("%s must be an integer, got %v", label, schema)
	}
}

func requireNullableType(t *testing.T, label string, schema *openapi3.Schema, typ string) {
	t.Helper()
	if schema == nil || schema.Type == nil {
		t.Fatalf("%s has no type", label)
	}
	if types := schema.Type.Slice(); len(types) != 2 || !schema.Type.Includes(typ) || !schema.Type.IncludesNull() {
		t.Errorf("%s type = %v, want [%s null]", label, types, typ)
	}
}

func requireFormat(t *testing.T, label string, schema *openapi3.Schema, want string) {
	t.Helper()
	if schema == nil || schema.Format != want {
		t.Errorf("%s format = %q, want %q", label, schema.Format, want)
	}
}

func requireNullableEnumExact(t *testing.T, label string, schema *openapi3.Schema, want ...string) {
	t.Helper()
	if schema == nil || schema.Type == nil || !schema.Type.Includes("string") || !schema.Type.IncludesNull() {
		t.Fatalf("%s must be string|null, got %v", label, schema)
	}
	got := make(map[string]bool, len(want))
	sawNull := false
	for _, value := range schema.Enum {
		if value == nil {
			sawNull = true
			continue
		}
		text, ok := value.(string)
		if !ok {
			t.Fatalf("%s enum contains non-string %v", label, value)
		}
		got[text] = true
	}
	if !sawNull || len(got) != len(want) {
		t.Fatalf("%s enum = %v, want %v plus null", label, schema.Enum, want)
	}
	for _, value := range want {
		if !got[value] {
			t.Fatalf("%s enum = %v, want %q", label, schema.Enum, value)
		}
	}
}

func requireArrayItemsRef(t *testing.T, doc *openapi3.T, label string, schema *openapi3.Schema, refName string) {
	t.Helper()
	if schema == nil || schema.Type == nil || !schema.Type.Is("array") ||
		schema.Items == nil || schema.Items.Value == nil {
		t.Fatalf("%s must be an array with item schema", label)
	}
	want := schemaOf(t, doc, refName)
	if schema.Items.Value != want && !strings.HasSuffix(schema.Items.Ref, "/"+refName) {
		t.Errorf("%s items ref = %q, want %s", label, schema.Items.Ref, refName)
	}
}

func requirePageItemsRef(t *testing.T, doc *openapi3.T, pageName, refName string) {
	t.Helper()
	page := schemaOf(t, doc, pageName)
	want := schemaOf(t, doc, refName)
	candidates := []*openapi3.Schema{page}
	for _, sub := range page.AllOf {
		if sub != nil && sub.Value != nil {
			candidates = append(candidates, sub.Value)
		}
	}
	for _, schema := range candidates {
		prop := schema.Properties["items"]
		if prop == nil || prop.Value == nil || prop.Value.Items == nil || prop.Value.Items.Value == nil {
			continue
		}
		if prop.Value.Items.Value == want || strings.HasSuffix(prop.Value.Items.Ref, "/"+refName) {
			return
		}
	}
	t.Errorf("%s.items must reference %s", pageName, refName)
}

func requirePropertyRef(t *testing.T, doc *openapi3.T, label string, parent *openapi3.Schema, prop, refName string) {
	t.Helper()
	ref := parent.Properties[prop]
	if ref == nil || ref.Value == nil {
		t.Fatalf("%s.%s missing", label, prop)
	}
	want := schemaOf(t, doc, refName)
	if ref.Value != want && !strings.HasSuffix(ref.Ref, "/"+refName) {
		t.Errorf("%s.%s ref = %q, want %s", label, prop, ref.Ref, refName)
	}
}

func requireResponseRef(t *testing.T, doc *openapi3.T, operationID string, status int, schemaName string) {
	t.Helper()
	opRef, err := contractkit.FindOperation(doc, operationID)
	if err != nil {
		t.Fatalf("operationId %q: %v", operationID, err)
	}
	response := opRef.Operation.Responses.Status(status)
	if response == nil || response.Value == nil {
		t.Fatalf("%s declares no %d response", operationID, status)
	}
	media := response.Value.Content.Get("application/json")
	if media == nil || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("%s %d has no application/json schema", operationID, status)
	}
	want := schemaOf(t, doc, schemaName)
	if media.Schema.Value != want && !strings.HasSuffix(media.Schema.Ref, "/"+schemaName) {
		t.Errorf("%s %d response ref = %q, want %s", operationID, status, media.Schema.Ref, schemaName)
	}
}

func requireOneOfRefAndNull(t *testing.T, doc *openapi3.T, label string, schema *openapi3.Schema, refName string) {
	t.Helper()
	if schema == nil || len(schema.OneOf) != 2 {
		t.Fatalf("%s must be oneOf [%s, null], got %d branches", label, refName, len(schema.OneOf))
	}
	want := schemaOf(t, doc, refName)
	sawRef, sawNull := false, false
	for _, branch := range schema.OneOf {
		if branch == nil || branch.Value == nil {
			continue
		}
		if branch.Value == want || strings.HasSuffix(branch.Ref, "/"+refName) {
			sawRef = true
		}
		if branch.Value.Type != nil && branch.Value.Type.Is("null") {
			sawNull = true
		}
	}
	if !sawRef || !sawNull {
		t.Errorf("%s oneOf must be [%s, null]", label, refName)
	}
}

// newPlatformRouter mounts the production platform chain with the three session
// operations so 404/405 rewriting is real.
func newPlatformRouter(t *testing.T) *httpapi.Router {
	t.Helper()
	public := http.NewServeMux()
	writeSession := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"user":{"id":"0192f0c4-7a3b-7c4d-8e9f-0123456789ab","username":"s20230001","name":"张三","role":"STUDENT","student_id":"2023123456","avatar_url":""},"csrf_token":"Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZmdoaWo","must_change_password":false}`)
	}
	public.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, _ *http.Request) { writeSession(w) })
	public.HandleFunc("POST /api/auth/session", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Path: "/", HttpOnly: true})
		writeSession(w)
	})
	public.HandleFunc("DELETE /api/auth/session", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "jufe_sid", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(http.StatusNoContent)
	})
	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public: public,
		Health: httpapi.HealthHandler(httpapi.HealthDeps{Version: "test"}),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// TestRouterFallbackProblems covers the real 404/405 ProblemFallback output:
// problem+json media type, RFC 9457 members and stable codes.
func TestRouterFallbackProblems(t *testing.T) {
	router := newPlatformRouter(t)
	doc := spec(t)
	for _, tc := range []struct {
		method, path, code string
		status             int
	}{
		{http.MethodGet, "/api/nope", "NOT_FOUND", http.StatusNotFound},
		{http.MethodPut, "/api/auth/session", "METHOD_NOT_ALLOWED", http.StatusMethodNotAllowed},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
		contractkit.AssertProblem(t, doc, fmt.Sprintf("router-fallback %d %s %s", tc.status, tc.method, tc.path),
			rec.Code, rec.Header(), rec.Body.Bytes(), tc.code)
	}
}
