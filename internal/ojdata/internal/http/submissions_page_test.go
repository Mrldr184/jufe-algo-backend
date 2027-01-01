package http

// OJD 提交分页链接（L4 HTTP 适配层）：next/first/self 保留全部筛选，
// cursor 可从 next URL 原样请求，limit 校验按契约返回 400。

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

func TestSubmissionPageURLPreservesFilters(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	query := app.SubmissionQuery{
		UserID: "u1", Platform: "CODEFORCES", Verdict: "AC", ContestID: "c-42",
		From: &from, To: &to, Limit: 7,
	}
	parsed, err := url.Parse(submissionPageURL(query, "opaque-cursor"))
	if err != nil {
		t.Fatalf("parse page URL: %v", err)
	}
	if parsed.Path != "/api/submissions" {
		t.Fatalf("path = %q, want /api/submissions", parsed.Path)
	}
	values := parsed.Query()
	want := map[string]string{
		"limit": "7", "user_id": "u1", "platform": "CODEFORCES", "verdict": "AC",
		"contest_id": "c-42", "from": from.Format(time.RFC3339Nano),
		"to": to.Format(time.RFC3339Nano), "cursor": "opaque-cursor",
	}
	for key, expected := range want {
		if got := values.Get(key); got != expected {
			t.Errorf("query %s = %q, want %q", key, got, expected)
		}
	}
	if first := submissionPageURL(query, ""); first == "" {
		t.Fatal("first page URL must not be empty")
	}
}

func TestSubmissionNextLinkCarriesFiltersAndCursor(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	query := app.SubmissionQuery{UserID: "u1", Platform: "CODEFORCES", Verdict: "AC", Limit: 2}
	last := app.Submission{ID: "sub-2", SubmittedAt: now.Add(-time.Hour)}
	link := submissionNextLink(query, last, now)
	if link == nil {
		t.Fatal("next link = nil")
	}
	parsed, err := url.Parse(*link)
	if err != nil {
		t.Fatalf("parse next link: %v", err)
	}
	values := parsed.Query()
	if values.Get("platform") != "CODEFORCES" || values.Get("verdict") != "AC" ||
		values.Get("user_id") != "u1" || values.Get("limit") != "2" {
		t.Fatalf("next link dropped filters: %s", *link)
	}
	if values.Get("cursor") == "" {
		t.Fatalf("next link has no cursor: %s", *link)
	}
}

func TestSubmissionQueryLimitValidation(t *testing.T) {
	principal := app.Principal{UserID: "u1", Role: "STUDENT"}
	for _, raw := range []int{0, 101, -1} {
		limit := raw
		_, err := submissionQuery(principal, privateapi.GetSubmissionsParams{Limit: &limit}, time.Now())
		if err == nil {
			t.Fatalf("limit=%d must be rejected", raw)
			continue
		}
		if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
			t.Fatalf("limit=%d error = %d/%s, want 400/INVALID_ARGUMENT", raw, payload.Status, payload.Code)
		}
	}
	query, err := submissionQuery(principal, privateapi.GetSubmissionsParams{}, time.Now())
	if err != nil || query.Limit != 20 {
		t.Fatalf("default limit = %d (%v), want 20", query.Limit, err)
	}
	limit := 5
	query, err = submissionQuery(principal, privateapi.GetSubmissionsParams{Limit: &limit}, time.Now())
	if err != nil || query.Limit != 5 {
		t.Fatalf("limit = %d (%v), want 5", query.Limit, err)
	}
}

func TestSubmissionQueryMapsFiltersAndCursor(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	from := now.Add(-24 * time.Hour)
	to := now
	userID := openapi_types.UUID(uuid.MustParse("0192f0c4-7a3b-7c4d-8e9f-000000000001"))
	platform := privateapi.Platform("codeforces")
	verdict := privateapi.Verdict("ac")
	contestID := "c-42"
	limit := 5
	cursorRaw, err := httpkit.EncodeCursor(now.Add(-time.Minute).Format(time.RFC3339Nano)+"|sub-1", now.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	query, err := submissionQuery(app.Principal{UserID: "viewer", Role: "STUDENT"}, privateapi.GetSubmissionsParams{
		Limit: &limit, Cursor: &cursorRaw, UserId: &userID, Platform: &platform,
		Verdict: &verdict, ContestId: &contestID, From: &from, To: &to,
	}, now)
	if err != nil {
		t.Fatalf("submissionQuery: %v", err)
	}
	if query.UserID != userID.String() || query.Platform != "CODEFORCES" || query.Verdict != "ac" ||
		query.ContestID != contestID || query.Limit != limit || query.CursorID != "sub-1" ||
		query.CursorAt == nil || query.From == nil || query.To == nil {
		t.Fatalf("query = %+v, want all filters and decoded cursor", query)
	}
	if !query.From.Equal(from) || !query.To.Equal(to) || !query.CursorAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("query times = %+v", query)
	}

	badCursor, err := httpkit.EncodeCursor("no-separator", now.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode bad cursor: %v", err)
	}
	_, err = submissionQuery(app.Principal{UserID: "viewer"}, privateapi.GetSubmissionsParams{Cursor: &badCursor}, now)
	if payload := problem.FromError(err); payload.Status != 400 || payload.Code != problem.InvalidArgument {
		t.Fatalf("malformed cursor error = %d/%s, want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
	}
}
