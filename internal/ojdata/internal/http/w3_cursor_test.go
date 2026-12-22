package http

// W3 —— 排行榜游标的编解码边界（契约：非法/过期游标 400 INVALID_ARGUMENT）
// 与翻页链接（self/first/prev/next/last）。

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

const testSnapshotID = "0192f0c4-7a3b-7c4d-8e9f-0000000000aa"

func requireInvalidArgument(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected INVALID_ARGUMENT, got nil", what)
	}
	var coded *problem.Error
	if !errors.As(err, &coded) {
		t.Fatalf("%s: not a problem.Error: %v", what, err)
	}
	if coded.Code != problem.InvalidArgument {
		t.Fatalf("%s: code = %q, want INVALID_ARGUMENT (非法游标 400)", what, coded.Code)
	}
}

// TestDecodeRankCursorAcceptsRoundTrip 覆盖合法游标往返：快照 id + 已返回的最大 rank。
func TestDecodeRankCursorAcceptsRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	encoded := encodeRankCursor(testSnapshotID, 42, now)
	if encoded == nil {
		t.Fatalf("encode cursor returned nil")
	}
	cursor, err := decodeRankCursor(*encoded, now)
	if err != nil {
		t.Fatalf("decode valid cursor: %v", err)
	}
	if cursor.SnapshotID != testSnapshotID || cursor.AfterRank != 42 {
		t.Fatalf("cursor = %+v, want %s/42", cursor, testSnapshotID)
	}
}

// TestDecodeRankCursorRejectsInvalid 覆盖非法/过期/缺快照/负 rank 一律 400。
//
// 分层：编码、过期、格式（含快照 id 必须是 UUID）在解码层判 400；快照是否还在、
// 是否与 scope/period 匹配在 usecase 层判 400（见 test/ojd/rankings_test.go）。
func TestDecodeRankCursorRejectsInvalid(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	encode := func(key string, expiry time.Time) string {
		t.Helper()
		encoded, err := httpkit.EncodeCursor(key, expiry)
		if err != nil {
			t.Fatalf("encode %q: %v", key, err)
		}
		return encoded
	}
	cases := []struct{ name, raw string }{
		{"garbage", "not-a-cursor"},
		{"expired", encode(testSnapshotID+"|10", now.Add(-time.Minute))},
		{"negative-rank", encode(testSnapshotID+"|-5", now.Add(httpkit.DefaultCursorTTL))},
		{"missing-snapshot", encode("42", now.Add(httpkit.DefaultCursorTTL))},
		{"snapshot-not-uuid", encode("snap-1|3", now.Add(httpkit.DefaultCursorTTL))},
		{"rank-not-number", encode(testSnapshotID+"|abc", now.Add(httpkit.DefaultCursorTTL))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeRankCursor(tc.raw, now); err == nil {
				t.Fatalf("cursor %q must be rejected", tc.name)
			} else {
				requireInvalidArgument(t, err, tc.name)
			}
		})
	}
}

// cursorKeyOf returns the decoded keyset key of one page link.
func cursorKeyOf(t *testing.T, link *string, now time.Time) string {
	t.Helper()
	if link == nil {
		t.Fatalf("link is nil")
	}
	parsed, err := url.Parse(*link)
	if err != nil {
		t.Fatalf("parse link %q: %v", *link, err)
	}
	raw := parsed.Query().Get("cursor")
	if raw == "" {
		t.Fatalf("link %q has no cursor", *link)
	}
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		t.Fatalf("decode link cursor: %v", err)
	}
	return cursor.Key
}

func pageOf(ranks ...int) app.RankingPage {
	items := make([]app.RankingRow, 0, len(ranks))
	for _, rank := range ranks {
		items = append(items, app.RankingRow{Rank: rank, UserID: "u" + strings.Repeat("x", rank%3+1)})
	}
	return app.RankingPage{Items: items, SnapshotID: testSnapshotID, Total: 6}
}

// TestRankLinksPinSnapshot 覆盖页链接：next/prev/last 都带同一个快照 id。
func TestRankLinksPinSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	query := app.RankingQuery{Scope: "CLASS", ScopeID: "0192f0c4-7a3b-7c4d-8e9f-0000000000bb",
		Period: "WEEK", Limit: 2}
	page := pageOf(3, 4)

	if got := cursorKeyOf(t, rankNextLink(query, page, now), now); got != testSnapshotID+"|4" {
		t.Fatalf("next key = %q, want %q", got, testSnapshotID+"|4")
	}
	if got := cursorKeyOf(t, rankPrevLink(query, page, now), now); got != testSnapshotID+"|0" {
		t.Fatalf("prev key = %q, want %q（第 3 名回退 2 行应回到第 1 页）", got, testSnapshotID+"|0")
	}
	last := rankingLastPath(query, page, now)
	if last == nil {
		t.Fatal("last = nil, want the real last-page URL of a 6-row snapshot")
	}
	parsed, err := url.Parse(*last)
	if err != nil {
		t.Fatalf("parse last: %v", err)
	}
	lastCursor := parsed.Query().Get("cursor")
	if lastCursor == "" {
		t.Fatalf("last = %q, want a paginated link", *last)
	}
	cursor, err := httpkit.DecodeCursor(lastCursor, now)
	if err != nil {
		t.Fatalf("decode last cursor: %v", err)
	}
	if cursor.Key != testSnapshotID+"|4" {
		t.Fatalf("last key = %q, want %q（total 6 - limit 2）", cursor.Key, testSnapshotID+"|4")
	}
	for name, want := range map[string]string{"scope": "CLASS", "period": "WEEK", "limit": "2",
		"scope_id": "0192f0c4-7a3b-7c4d-8e9f-0000000000bb"} {
		if got := parsed.Query().Get(name); got != want {
			t.Fatalf("last link %s = %q, want %q", name, got, want)
		}
	}
}

// TestRankLinksAtEdges 覆盖首页/末页：没有 prev/next；单页时真实末页就是首页 URL。
func TestRankLinksAtEdges(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	query := app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2}
	single := app.RankingPage{Items: []app.RankingRow{{Rank: 1}, {Rank: 2}}, SnapshotID: testSnapshotID, Total: 2}
	if next := rankNextLink(query, single, now); next != nil {
		t.Fatalf("last page must not advertise next, got %q", *next)
	}
	if prev := rankPrevLink(query, single, now); prev != nil {
		t.Fatalf("first page must not advertise prev, got %q", *prev)
	}
	if last := rankingLastPath(query, single, now); last == nil || *last != rankingFirstPath(query) || strings.Contains(*last, "cursor=") {
		t.Fatalf("single-page last = %v, want the first page URL (also the last page)", last)
	}
	empty := app.RankingPage{Items: nil, SnapshotID: testSnapshotID}
	if next := rankNextLink(query, empty, now); next != nil {
		t.Fatalf("empty page must not advertise next")
	}
	if prev := rankPrevLink(query, empty, now); prev != nil {
		t.Fatalf("empty page must not advertise prev")
	}
}

// TestRankingSelfPathEchoesCursor 覆盖 self：原样带回请求里的游标与筛选。
func TestRankingSelfPathEchoesCursor(t *testing.T) {
	query := app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
		Cursor: &app.RankingCursor{SnapshotID: testSnapshotID, AfterRank: 4}}
	self := rankingSelfPath(query, "raw-cursor-value")
	parsed, err := url.Parse(self)
	if err != nil {
		t.Fatalf("parse self: %v", err)
	}
	if got := parsed.Query().Get("cursor"); got != "raw-cursor-value" {
		t.Fatalf("self cursor = %q, want the request cursor", got)
	}
	if first := rankingFirstPath(query); strings.Contains(first, "cursor=") {
		t.Fatalf("first = %q, want a cursor-free URL", first)
	}
}
