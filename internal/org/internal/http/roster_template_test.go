package http

// Conditional-request tests for GET /api/roster-templates (private.yaml
// getRosterTemplate, W5-R10(b)).
//
// The contract's 200 declares no ETag, so the handler returns a custom response
// object to emit one (roster_template.go). These tests drive the real handler
// and its ResponseObject over an httptest recorder: ETag present and stable,
// If-None-Match hit -> 304 with an empty body, miss -> 200 with the file.

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/problem"
)

// newRosterTemplateHandler wires the handler with an ADMIN session; the template
// operation only needs authz, not the roster service.
func newRosterTemplateHandler() *PrivateHandler {
	return newPrincipalHandler(testActorID, stubUsers{summaries: []orgapp.UserSummary{{
		ID: testActorID, Username: "roster_admin", Name: "名单管理员", Role: "ADMIN", Status: "ACTIVE",
	}}})
}

// serveRosterTemplate runs one template request and records the response.
func serveRosterTemplate(t *testing.T, kind privateapi.RosterBatchKind, ifNoneMatch *string) *httptest.ResponseRecorder {
	t.Helper()
	response, err := newRosterTemplateHandler().GetRosterTemplate(context.Background(),
		privateapi.GetRosterTemplateRequestObject{Params: privateapi.GetRosterTemplateParams{
			Kind: kind, IfNoneMatch: ifNoneMatch,
		}})
	if err != nil {
		t.Fatalf("GetRosterTemplate(%s): %v", kind, err)
	}
	recorder := httptest.NewRecorder()
	if err := response.VisitGetRosterTemplateResponse(recorder); err != nil {
		t.Fatalf("VisitGetRosterTemplateResponse(%s): %v", kind, err)
	}
	return recorder
}

func stringPtr(value string) *string { return &value }

// TestRosterTemplateConditionalGet covers the three contract shapes: no header
// -> 200, matching validator -> 304 (empty body), stale validator -> 200 + ETag.
func TestRosterTemplateConditionalGet(t *testing.T) {
	unconditional := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, nil)
	if unconditional.Code != http.StatusOK {
		t.Fatalf("no header status = %d, want 200", unconditional.Code)
	}
	if ct := unconditional.Header().Get("Content-Type"); ct != rosterTemplateMediaType {
		t.Fatalf("Content-Type = %q, want %q", ct, rosterTemplateMediaType)
	}
	disposition := unconditional.Header().Get("Content-Disposition")
	if !strings.Contains(disposition, "filename=") || !strings.Contains(disposition, "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition = %q, want RFC 6266 filename + filename*", disposition)
	}
	etag := unconditional.Header().Get("ETag")
	if len(etag) < 2 || !strings.HasPrefix(etag, `"sha256-`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("ETag = %q, want a quoted sha256 validator", etag)
	}
	if !bytes.HasPrefix(unconditional.Body.Bytes(), []byte("PK")) {
		t.Fatalf("body prefix = %q, want an xlsx zip", string(unconditional.Body.Bytes()[:min(4, unconditional.Body.Len())]))
	}

	// 命中 → 304，无响应体；再次无条件请求仍下发同一校验器。
	hit := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, stringPtr(etag))
	if hit.Code != http.StatusNotModified {
		t.Fatalf("matching If-None-Match status = %d, want 304", hit.Code)
	}
	if hit.Body.Len() != 0 {
		t.Fatalf("304 body = %d bytes, want empty", hit.Body.Len())
	}
	again := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, nil)
	if again.Header().Get("ETag") != etag {
		t.Fatalf("ETag changed across calls: %q then %q (must be stable)", etag, again.Header().Get("ETag"))
	}

	// 不匹配 → 200 完整文件 + 同一 ETag。
	miss := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, stringPtr(`"sha256-0000000000000000"`))
	if miss.Code != http.StatusOK {
		t.Fatalf("stale If-None-Match status = %d, want 200", miss.Code)
	}
	if miss.Header().Get("ETag") != etag {
		t.Fatalf("stale ETag = %q, want %q", miss.Header().Get("ETag"), etag)
	}
	if miss.Body.Len() == 0 {
		t.Fatal("200 body is empty, want the full template")
	}

	// RFC 9110 §13.1.2: 列表形式与 "*" 同样按命中处理。
	list := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN,
		stringPtr(`"sha256-1111111111111111", `+etag))
	if list.Code != http.StatusNotModified {
		t.Fatalf("list If-None-Match status = %d, want 304", list.Code)
	}
	wildcard := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, stringPtr("*"))
	if wildcard.Code != http.StatusNotModified {
		t.Fatalf("wildcard If-None-Match status = %d, want 304", wildcard.Code)
	}
}

// TestRosterTemplateValidatorIsKindScoped covers the ELECTIVE template: it has a
// different header row, so its validator must differ from ADMIN's.
func TestRosterTemplateValidatorIsKindScoped(t *testing.T) {
	admin := rosterTemplateETag(string(privateapi.RosterBatchKindADMIN))
	elective := rosterTemplateETag(string(privateapi.RosterBatchKindELECTIVE))
	if admin == "" || elective == "" {
		t.Fatalf("validators = %q / %q, want both kinds to have one", admin, elective)
	}
	if admin == elective {
		t.Fatalf("ADMIN and ELECTIVE share ETag %q, want distinct validators", admin)
	}
	adminETag := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, nil).Header().Get("ETag")
	electiveETag := serveRosterTemplate(t, privateapi.RosterBatchKindELECTIVE, nil).Header().Get("ETag")
	if adminETag != admin || electiveETag != elective {
		t.Fatalf("served ETags = %q / %q, want %q / %q", adminETag, electiveETag, admin, elective)
	}
	// 跨 kind 的条件请求不得命中。
	if response := serveRosterTemplate(t, privateapi.RosterBatchKindADMIN, stringPtr(elective)); response.Code != http.StatusOK {
		t.Fatalf("cross-kind If-None-Match status = %d, want 200", response.Code)
	}
}

// TestRosterTemplateUnknownKind keeps the builder's 400 for a kind without a
// template (the validator helper must not hide it).
func TestRosterTemplateUnknownKind(t *testing.T) {
	_, err := newRosterTemplateHandler().GetRosterTemplate(context.Background(),
		privateapi.GetRosterTemplateRequestObject{Params: privateapi.GetRosterTemplateParams{
			Kind: privateapi.RosterBatchKind("STUDENT"),
		}})
	if p := problem.AsError(err); p == nil || p.Status != http.StatusBadRequest || p.Code != problem.InvalidArgument {
		t.Fatalf("unknown kind error = %v, want 400 %s", err, problem.InvalidArgument)
	}
}
