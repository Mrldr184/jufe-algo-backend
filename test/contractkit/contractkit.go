// Package contractkit is the contract-test base: it validates real HTTP
// responses against the repository OpenAPI document with kin-openapi (schema
// level), and provides the project-wide RFC 9457 problem + cursor Page assertions.
//
// Design rules (《测试怎么做》 / 《接口怎么走》):
//   - Every failure reports operationId, request path, status and a body snippet,
//     so a red CI build points straight at the offending endpoint.
//   - Check* functions return error (pure, testable); Assert* functions report on a
//     Reporter so negative tests can use a fake reporter to prove mutations are caught.
//   - Nothing here touches production code; only test/** imports this package.
package contractkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
)

// Reporter is the failure sink. *testing.T satisfies it; tests that need to prove
// "this must fail" pass a fake reporter instead.
type Reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// snippetMax bounds body excerpts in failure messages (logs stay readable).
const snippetMax = 420

// SpecPath returns an absolute path to api/openapi/root.yaml by walking up from
// this source file, so tests never depend on the working directory.
func SpecPath() (string, error) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("contractkit: cannot locate source file")
	}
	dir := filepath.Dir(thisFile)
	for i := 0; i < 8; i++ {
		candidate := filepath.Join(dir, "api", "openapi", "root.yaml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("contractkit: api/openapi/root.yaml not found above %s", filepath.Dir(thisFile))
}

var (
	specOnce sync.Once
	specDoc  *openapi3.T
	specErr  error
)

// LoadSpec returns the process-wide validated contract (root.yaml + external refs).
// Loading and validating the merged document is expensive and every caller only
// reads it, so the result is cached with sync.Once. Mutating callers must not touch
// the returned document; loadSpecFresh (or LoadSpecFresh) yields an independent copy.
func LoadSpec() (*openapi3.T, error) {
	specOnce.Do(func() { specDoc, specErr = loadSpecFresh() })
	return specDoc, specErr
}

// LoadSpecFresh bypasses the cache and loads a private copy of the contract. Tests
// that intentionally mutate the document must use this instead of LoadSpec.
func LoadSpecFresh() (*openapi3.T, error) { return loadSpecFresh() }

func loadSpecFresh() (*openapi3.T, error) {
	path, err := SpecPath()
	if err != nil {
		return nil, err
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("contractkit: load %s: %w", path, err)
	}
	if err := doc.Validate(loader.Context); err != nil {
		return nil, fmt.Errorf("contractkit: spec invalid (%s): %w", path, err)
	}
	return doc, nil
}

// OperationRef is the resolved location of an operationId in the document.
type OperationRef struct {
	OperationID string
	Path        string
	Method      string
	Operation   *openapi3.Operation
}

// FindOperation resolves an operationId to its path item + method.
func FindOperation(doc *openapi3.T, operationID string) (*OperationRef, error) {
	if doc == nil || doc.Paths == nil {
		return nil, errors.New("contractkit: nil document or paths")
	}
	var found []*OperationRef
	for path, item := range doc.Paths.Map() {
		if item == nil {
			continue
		}
		for method, op := range item.Operations() {
			if op.OperationID == operationID {
				found = append(found, &OperationRef{OperationID: operationID, Path: path, Method: strings.ToUpper(method), Operation: op})
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return nil, fmt.Errorf("contractkit: operationId %q not found in spec", operationID)
	default:
		names := make([]string, 0, len(found))
		for _, f := range found {
			names = append(names, f.Method+" "+f.Path)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("contractkit: operationId %q is ambiguous (%s); 《接口怎么走》 requires unique operationId", operationID, strings.Join(names, ", "))
	}
}

// mediaType narrows a Content-Type header to its media type (drops ;charset=...).
func mediaType(contentType string) string {
	if i := strings.IndexByte(contentType, ';'); i >= 0 {
		contentType = contentType[:i]
	}
	return strings.TrimSpace(strings.ToLower(contentType))
}

// contentTypes lists the media types declared for a response/request body.
func contentTypes(content openapi3.Content) []string {
	out := make([]string, 0, len(content))
	for mt := range content {
		out = append(out, mt)
	}
	sort.Strings(out)
	return out
}

func snippet(body []byte) string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "<empty body>"
	}
	if len(text) > snippetMax {
		return text[:snippetMax] + "…(truncated)"
	}
	return text
}

// decodeJSON decodes into a generic value while keeping object keys stable for
// error reports; json.Number keeps integer/decimal lexemes so integer schemas
// are validated strictly (401 must not be accepted as 401.5).
func decodeJSON(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// CheckResponse validates one real response body/headers against the schema that
// the OpenAPI document declares for operationID + status.
func CheckResponse(doc *openapi3.T, operationID string, status int, header http.Header, body []byte) error {
	ref, err := FindOperation(doc, operationID)
	if err != nil {
		return err
	}
	responseRef := ref.Operation.Responses.Status(status)
	if responseRef == nil {
		return fmt.Errorf("%s %s (operationId=%s): status %d is not declared; declared statuses: %v",
			ref.Method, ref.Path, operationID, status, declaredStatuses(ref.Operation))
	}
	if responseRef.Value == nil {
		return fmt.Errorf("%s %s (operationId=%s): status %d response is empty", ref.Method, ref.Path, operationID, status)
	}
	response := responseRef.Value

	actualCT := mediaType(header.Get("Content-Type"))
	if len(response.Content) == 0 {
		if len(bytes.TrimSpace(body)) != 0 && actualCT != "" {
			return fmt.Errorf("%s %s (operationId=%s): status %d declares no body but got Content-Type %q and %d bytes: %s",
				ref.Method, ref.Path, operationID, status, actualCT, len(body), snippet(body))
		}
		return nil
	}
	if actualCT == "" {
		return fmt.Errorf("%s %s (operationId=%s): status %d missing Content-Type, want one of %v; body: %s",
			ref.Method, ref.Path, operationID, status, contentTypes(response.Content), snippet(body))
	}
	media, ok := response.Content[actualCT]
	if !ok {
		return fmt.Errorf("%s %s (operationId=%s): status %d Content-Type %q is not declared, want one of %v; body: %s",
			ref.Method, ref.Path, operationID, status, actualCT, contentTypes(response.Content), snippet(body))
	}
	if media.Schema == nil || media.Schema.Value == nil {
		return fmt.Errorf("%s %s (operationId=%s): status %d media type %q has no schema", ref.Method, ref.Path, operationID, status, actualCT)
	}
	value, err := decodeJSON(body)
	if err != nil {
		return fmt.Errorf("%s %s (operationId=%s): status %d body is not valid JSON (%v); body: %s",
			ref.Method, ref.Path, operationID, status, err, snippet(body))
	}
	if err := media.Schema.Value.VisitJSON(value, openapi3.MultiErrors()); err != nil {
		return fmt.Errorf("%s %s (operationId=%s): status %d body violates schema %s: %v; body: %s",
			ref.Method, ref.Path, operationID, status, media.Schema.Ref, err, snippet(body))
	}
	return nil
}

func declaredStatuses(op *openapi3.Operation) []string {
	if op == nil || op.Responses == nil {
		return nil
	}
	out := make([]string, 0, len(op.Responses.Map()))
	for status := range op.Responses.Map() {
		out = append(out, status)
	}
	sort.Strings(out)
	return out
}

// AssertResponse reports a located failure when the response deviates from the
// OpenAPI schema for operationID + status.
func AssertResponse(t Reporter, doc *openapi3.T, operationID string, status int, header http.Header, body []byte) {
	t.Helper()
	if err := CheckResponse(doc, operationID, status, header, body); err != nil {
		t.Errorf("OpenAPI response contract violated: %v", err)
	}
}

// ProblemSchema resolves components.schemas.Problem; when the merged document
// hoists it under a different name the first application/problem+json response
// schema is used (root.yaml pulls Problem in through errors.yaml responses).
func ProblemSchema(doc *openapi3.T) (*openapi3.Schema, error) {
	if doc == nil {
		return nil, errors.New("contractkit: nil document")
	}
	if doc.Components != nil && doc.Components.Schemas != nil {
		if ref, ok := doc.Components.Schemas["Problem"]; ok && ref != nil && ref.Value != nil {
			return ref.Value, nil
		}
	}
	for _, item := range doc.Paths.Map() {
		for _, op := range item.Operations() {
			for _, responseRef := range op.Responses.Map() {
				if responseRef == nil || responseRef.Value == nil {
					continue
				}
				if media, ok := responseRef.Value.Content["application/problem+json"]; ok && media.Schema != nil && media.Schema.Value != nil {
					return media.Schema.Value, nil
				}
			}
		}
	}
	return nil, errors.New("contractkit: no application/problem+json schema found in spec")
}

// requiredProblemMembers are the RFC 9457 members fixed by 《接口怎么走》 #2 plus the
// project extension members (code/trace_id). detail/instance are listed as
// required by the project contract even though RFC 9457 marks them optional.
var requiredProblemMembers = []string{"type", "title", "status", "detail", "instance", "code", "trace_id"}

// CheckProblem validates an RFC 9457 problem+json response: media type, schema
// (components/problem.yaml, additionalProperties:false), required members,
// status/body consistency, and the expected business code.
func CheckProblem(doc *openapi3.T, operationID string, status int, header http.Header, body []byte, wantCode string) error {
	actualCT := mediaType(header.Get("Content-Type"))
	if actualCT != "application/problem+json" {
		return fmt.Errorf("operationId=%s: Content-Type = %q, want application/problem+json (《接口怎么走》 #2); body: %s",
			operationID, actualCT, snippet(body))
	}
	value, err := decodeJSON(body)
	if err != nil {
		return fmt.Errorf("operationId=%s: problem body is not valid JSON (%v); body: %s", operationID, err, snippet(body))
	}
	object, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("operationId=%s: problem body is %T, want JSON object; body: %s", operationID, value, snippet(body))
	}
	for _, member := range requiredProblemMembers {
		raw, present := object[member]
		if !present {
			return fmt.Errorf("operationId=%s status %d: problem member %q missing (required by problem.yaml / 《接口怎么走》 #2); body: %s",
				operationID, status, member, snippet(body))
		}
		switch member {
		case "status":
			number, ok := raw.(json.Number)
			if !ok {
				return fmt.Errorf("operationId=%s status %d: problem.status = %v (%T), want integer (RFC 9457 §4.2.3); body: %s",
					operationID, status, raw, raw, snippet(body))
			}
			parsed, err := number.Int64()
			if err != nil || int(parsed) != status {
				return fmt.Errorf("operationId=%s: problem.status = %s but response line is %d (RFC 9457 §4.2.3); body: %s",
					operationID, number.String(), status, snippet(body))
			}
		default:
			text, ok := raw.(string)
			if !ok || strings.TrimSpace(text) == "" {
				return fmt.Errorf("operationId=%s status %d: problem.%s = %v, want non-empty string; body: %s",
					operationID, status, member, raw, snippet(body))
			}
		}
	}
	rawCode := object["code"]
	code, _ := rawCode.(string)
	if wantCode != "" && code != wantCode {
		return fmt.Errorf("operationId=%s status %d: problem.code = %q, want %q (《接口怎么走》 字典); body: %s",
			operationID, status, code, wantCode, snippet(body))
	}
	if schema, err := ProblemSchema(doc); err == nil && schema != nil {
		if err := schema.VisitJSON(value, openapi3.MultiErrors()); err != nil {
			return fmt.Errorf("operationId=%s status %d: problem body violates components/problem.yaml: %v; body: %s",
				operationID, status, err, snippet(body))
		}
	}
	return nil
}

// AssertProblem reports a located failure when the response is not a conforming
// problem+json body for wantCode.
func AssertProblem(t Reporter, doc *openapi3.T, operationID string, status int, header http.Header, body []byte, wantCode string) {
	t.Helper()
	if err := CheckProblem(doc, operationID, status, header, body, wantCode); err != nil {
		t.Errorf("problem contract violated: %v", err)
	}
}

// pageMembers are the cursor-Page members fixed by 《接口怎么走》 #5 / page.yaml.
var pageMembers = []string{"items", "self", "first", "prev", "next", "last"}

// CheckPage validates a cursor Page body: all six members present, items is an
// array, self/first are non-empty strings, prev/next are a non-empty string or
// null, last is always a string (empty string when a forward-only keyset cannot
// locate the last page; never null), and no total member (offset pagination banned).
func CheckPage(operationID string, body []byte) error {
	value, err := decodeJSON(body)
	if err != nil {
		return fmt.Errorf("operationId=%s: page body is not valid JSON (%v); body: %s", operationID, err, snippet(body))
	}
	object, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("operationId=%s: page body is %T, want JSON object; body: %s", operationID, value, snippet(body))
	}
	for _, member := range pageMembers {
		if _, present := object[member]; !present {
			return fmt.Errorf("operationId=%s: page member %q missing (《接口怎么走》 #5 requires items/self/first/prev/next/last); body: %s",
				operationID, member, snippet(body))
		}
	}
	if _, isArray := object["items"].([]any); !isArray {
		return fmt.Errorf("operationId=%s: page.items = %v (%T), want array; body: %s", operationID, object["items"], object["items"], snippet(body))
	}
	for _, member := range []string{"self", "first"} {
		value, ok := object[member].(string)
		if !ok || value == "" {
			return fmt.Errorf("operationId=%s: page.%s = %v (%T), want a non-empty URL string; body: %s", operationID, member, object[member], object[member], snippet(body))
		}
	}
	for _, member := range []string{"prev", "next"} {
		value := object[member]
		if value == nil {
			continue
		}
		text, ok := value.(string)
		if !ok || text == "" {
			return fmt.Errorf("operationId=%s: page.%s = %v (%T), want a non-empty URL string or null; body: %s", operationID, member, value, value, snippet(body))
		}
	}
	if last, ok := object["last"].(string); !ok {
		return fmt.Errorf("operationId=%s: page.last = %v (%T), want a string (empty string when the last page is unknown; never null); body: %s", operationID, object["last"], object["last"], snippet(body))
	} else if last != "" {
		// A non-empty last must be a same-origin relative page URL, not a bare
		// cursor or a placeholder; the empty string is the only "unknown" value.
		if !strings.HasPrefix(last, "/") {
			return fmt.Errorf("operationId=%s: page.last = %q, want a relative page URL or the empty string when unknown", operationID, last)
		}
	}
	if _, present := object["total"]; present {
		return fmt.Errorf("operationId=%s: page must not expose total (cursor pagination only, 《接口怎么走》 #5); body: %s", operationID, snippet(body))
	}
	return nil
}

// AssertPage reports a located failure for cursor Page contract violations.
func AssertPage(t Reporter, operationID string, body []byte) {
	t.Helper()
	if err := CheckPage(operationID, body); err != nil {
		t.Errorf("page contract violated: %v", err)
	}
}
