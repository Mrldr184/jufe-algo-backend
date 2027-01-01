package httpkit_test

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

var fixedNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// TestCursorRoundTrip covers the happy path.
func TestCursorRoundTrip(t *testing.T) {
	encoded, err := httpkit.EncodeCursor("0192f0c4-7a3b-7c4d-8e9f-0123456789ab", fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	cursor, err := httpkit.DecodeCursor(encoded, fixedNow)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if cursor.Key != "0192f0c4-7a3b-7c4d-8e9f-0123456789ab" {
		t.Fatalf("key = %q", cursor.Key)
	}
}

// TestCursorInvalid covers 非法输入（B12 正反用例）. 每一例都必须是 400 而非 500。
func TestCursorInvalid(t *testing.T) {
	cases := []struct{ name, raw string }{
		{"not base64", "!!!"},
		{"not json", "bm90LWpzb24"},
		{"empty key", encodeRaw(t, `{"v":1,"e":9999999999,"k":""}`)},
		{"bad version", encodeRaw(t, `{"v":99,"e":9999999999,"k":"x"}`)},
		{"too long", strings.Repeat("a", 600)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := httpkit.DecodeCursor(testCase.raw, fixedNow)
			if err == nil {
				t.Fatal("expected error")
			}
			if code := problemCode(t, err); code != problem.InvalidArgument {
				t.Fatalf("code = %s, want INVALID_ARGUMENT", code)
			}
		})
	}
}

// TestCursorExpired covers 过期（B12 边界）. 过期游标必须是 400 且提示重新开始。
func TestCursorExpired(t *testing.T) {
	encoded, err := httpkit.EncodeCursor("k", fixedNow.Add(-time.Second))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	_, err = httpkit.DecodeCursor(encoded, fixedNow)
	if err == nil {
		t.Fatal("expected expiry error")
	}
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Code != problem.InvalidArgument {
		t.Fatalf("err = %v, want INVALID_ARGUMENT", err)
	}
	if !strings.Contains(boundary.Detail, "过期") {
		t.Fatalf("detail = %q", boundary.Detail)
	}
}

// TestEmptyCursorIsFirstPage documents that absent cursor is not an error.
func TestEmptyCursorIsFirstPage(t *testing.T) {
	cursor, err := httpkit.DecodeCursor("", fixedNow)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cursor.Key != "" {
		t.Fatalf("key = %q", cursor.Key)
	}
}

// TestPageLinks checks the six members and that null links are really null.
func TestPageLinks(t *testing.T) {
	base, err := url.Parse("https://example.test/api/users?limit=20&sort=-created_at")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	page := httpkit.NewPage(base, 20, []string{"a"}, httpkit.PageCursors{Current: "c2", Next: "c3", Prev: "c1"})
	if page.Self == "" || page.First == "" {
		t.Fatalf("required links missing: %+v", page.Links)
	}
	if page.Last != "" {
		t.Fatalf("last must be the empty string when the caller cannot name the last page, got %q", page.Last)
	}
	if page.Next == nil || !strings.Contains(*page.Next, "cursor=c3") {
		t.Fatalf("next = %v", page.Next)
	}
	if page.Prev == nil || !strings.Contains(*page.Prev, "cursor=c1") {
		t.Fatalf("prev = %v", page.Prev)
	}
	if !strings.Contains(page.Self, "sort=-created_at") {
		t.Fatalf("self must preserve non-cursor params: %q", page.Self)
	}
	if strings.Contains(page.First, "cursor=") {
		t.Fatalf("first must not carry a cursor: %q", page.First)
	}
}

// TestPageEmptyNeighboursAreNull pins prev/next null semantics (ADK: 首页 prev=null).
func TestPageEmptyNeighboursAreNull(t *testing.T) {
	base, _ := url.Parse("https://example.test/api/users")
	page := httpkit.NewPage(base, 20, []string{}, httpkit.PageCursors{})
	if page.Prev != nil || page.Next != nil {
		t.Fatalf("prev/next must be nil, got %v %v", page.Prev, page.Next)
	}
	if page.Items == nil {
		t.Fatal("items must be an empty array, never null")
	}
}

// TestPageLastOnlyWhenKnown pins last semantics: a real last cursor renders the
// last-page URL, while forward-only keysets return the empty string instead of
// aliasing first/self or making the property nullable.
func TestPageLastOnlyWhenKnown(t *testing.T) {
	base, _ := url.Parse("https://example.test/api/rankings?limit=2")
	page := httpkit.NewPage(base, 2, []string{"a", "b"}, httpkit.PageCursors{Current: "c2", Last: "last-cursor"})
	if !strings.Contains(page.Last, "cursor=last-cursor") {
		t.Fatalf("last = %q, want a cursor link", page.Last)
	}
	if strings.Contains(page.Last, "c2") {
		t.Fatalf("last = %q must not echo self", page.Last)
	}

	noLast := httpkit.NewPage(base, 2, []string{"a", "b"}, httpkit.PageCursors{Current: "c2", Next: "c3"})
	if noLast.Last != "" {
		t.Fatalf("forward-only last = %q, want empty string (not a URL)", noLast.Last)
	}
	raw, err := json.Marshal(noLast)
	if err != nil {
		t.Fatalf("marshal forward-only page: %v", err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal forward-only page: %v", err)
	}
	if string(wire["last"]) != `""` {
		t.Fatalf("forward-only JSON last = %s, want empty string (never null/first/self)", wire["last"])
	}
	if noLast.First == "" || strings.Contains(noLast.First, "cursor=") {
		t.Fatalf("first = %q, want first page without cursor", noLast.First)
	}
	if noLast.Self == "" || !strings.Contains(noLast.Self, "cursor=c2") {
		t.Fatalf("self = %q, want current cursor", noLast.Self)
	}
}

// TestResolveOptionalDetailPreservesLegacyDetail pins the parameterised helper
// used by endpoints whose 400 message predates the shared wording.
func TestResolveOptionalDetailPreservesLegacyDetail(t *testing.T) {
	limits := httpkit.DefaultLimits()
	if got, err := limits.ResolveOptionalDetail[int](nil, "limit 必须在 1..100。"); err != nil || got != httpkit.DefaultLimit {
		t.Fatalf("nil limit = %d (%v), want default %d", got, err, httpkit.DefaultLimit)
	}
	for _, raw := range []int{0, -1, httpkit.MaxLimit + 1} {
		value := raw
		_, err := limits.ResolveOptionalDetail(&value, "limit 必须在 1..100。")
		boundary := problem.AsError(err)
		if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument ||
			boundary.Detail != "limit 必须在 1..100。" {
			t.Fatalf("limit=%d error = %+v, want 400/INVALID_ARGUMENT with legacy detail", raw, boundary)
		}
	}
	for _, raw := range []int{1, httpkit.MaxLimit} {
		value := raw
		if got, err := limits.ResolveOptionalDetail(&value, "limit 必须在 1..100。"); err != nil || got != raw {
			t.Fatalf("limit=%d = %d (%v), want %d", raw, got, err, raw)
		}
	}
}

// TestBuildLinksExactFormat locks the byte format shared by iam and team pages:
// sorted query keys, limit always present, cursor absent when empty, filters kept.
func TestBuildLinksExactFormat(t *testing.T) {
	base, err := url.Parse("/api/team-applications?scope=REVIEW&status=APPROVED")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	links := httpkit.BuildLinks(base, 20, httpkit.PageCursors{
		Current: "cur-1", Next: "next-2",
	})
	if links.First != "/api/team-applications?limit=20&scope=REVIEW&status=APPROVED" {
		t.Fatalf("first = %q", links.First)
	}
	if links.Self != "/api/team-applications?cursor=cur-1&limit=20&scope=REVIEW&status=APPROVED" {
		t.Fatalf("self = %q", links.Self)
	}
	if links.Next == nil || *links.Next != "/api/team-applications?cursor=next-2&limit=20&scope=REVIEW&status=APPROVED" {
		t.Fatalf("next = %v", links.Next)
	}
	if links.Prev != nil || links.Last != "" {
		t.Fatalf("prev/last = %v/%q, want nil/empty", links.Prev, links.Last)
	}

	first := httpkit.BuildLinks(base, 20, httpkit.PageCursors{})
	if first.Self != first.First {
		t.Fatalf("self = %q, first = %q; absent cursor means first page", first.Self, first.First)
	}
	if strings.Contains(first.Self, "cursor=") {
		t.Fatalf("empty cursor must not appear: %q", first.Self)
	}

	withOldCursor, _ := url.Parse("/api/teams?cursor=old&keyword=web&limit=99&status=ACTIVE")
	link := httpkit.LinkFor(withOldCursor, 20, "")
	if link != "/api/teams?keyword=web&limit=20&status=ACTIVE" {
		t.Fatalf("LinkFor dropped cursor/limit = %q", link)
	}
}

// encodeRaw builds an unsigned cursor payload for negative tests.
func encodeRaw(t *testing.T, raw string) string {
	t.Helper()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}
