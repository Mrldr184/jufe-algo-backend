package http

// Cursor v2 + link tests: the cursor carries the bucket and first-page snapshot,
// legacy/malformed/expired cursors are 400 INVALID_ARGUMENT, and every emitted
// page link keeps the caller's filters (plus the cursor only where it belongs).

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/httpkit"
)

func encodeCursorForTest(t *testing.T, key string, now time.Time) string {
	t.Helper()
	encoded, err := encodeCursorKeyTest(key, now)
	if err != nil || encoded == "" {
		t.Fatalf("encode cursor key: %v", err)
	}
	return encoded
}

func TestDecodeContestCursorV2RoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	snapshot := time.Date(2026, 12, 8, 11, 59, 58, 123456789, time.UTC)
	startAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	id := "0192f0c4-7a3b-7c4d-8e9f-0000000000e1"
	raw := encodeCursorForTest(t, contestCursorKey(true, snapshot, startAt, id), now)
	got, err := decodeContestCursor(raw, now)
	if err != nil {
		t.Fatalf("decode v2 contest cursor: %v", err)
	}
	if !got.Finished || !got.Snapshot.Equal(snapshot) || !got.StartAt.Equal(startAt) || got.ID != id {
		t.Fatalf("decoded cursor = %+v, want finished/snapshot/start/id", got)
	}

	cases := []struct{ name, key string }{
		{"no pipe", "garbage-without-pipe"},
		{"legacy start|id", startAt.UTC().Format(time.RFC3339Nano) + "|" + id},
		{"unknown version", "v3|1|" + snapshot.Format(time.RFC3339Nano) + "|" + startAt.Format(time.RFC3339Nano) + "|" + id},
		{"bad finished flag", "v2|yes|" + snapshot.Format(time.RFC3339Nano) + "|" + startAt.Format(time.RFC3339Nano) + "|" + id},
		{"bad snapshot", "v2|1|not-a-time|" + startAt.Format(time.RFC3339Nano) + "|" + id},
		{"bad start", "v2|1|" + snapshot.Format(time.RFC3339Nano) + "|not-a-time|" + id},
		{"zero snapshot", "v2|1|0001-01-01T00:00:00Z|" + startAt.Format(time.RFC3339Nano) + "|" + id},
		{"bad uuid", "v2|1|" + snapshot.Format(time.RFC3339Nano) + "|" + startAt.Format(time.RFC3339Nano) + "|not-a-uuid"},
		{"missing id", "v2|1|" + snapshot.Format(time.RFC3339Nano) + "|" + startAt.Format(time.RFC3339Nano) + "|"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := encodeCursorForTest(t, tc.key, now)
			if _, err := decodeContestCursor(raw, now); err == nil {
				t.Fatalf("decode accepted invalid cursor %q", tc.key)
			} else {
				requireInvalidArgument(t, err, tc.name)
			}
		})
	}

	expired, err := httpkit.EncodeCursor(contestCursorKey(false, snapshot, startAt, id), now.Add(-time.Second))
	if err != nil {
		t.Fatalf("encode expired: %v", err)
	}
	if _, err := decodeContestCursor(expired, now); err == nil {
		t.Fatal("expired contest cursor accepted")
	} else {
		requireInvalidArgument(t, err, "expired contest cursor")
	}
}

func TestDecodeCalendarCursorV2RoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	snapshot := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	startAt := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	externalID := "ext|with|pipes"
	raw := encodeCursorForTest(t, calendarCursorKey(false, snapshot, startAt, "CODEFORCES", externalID), now)
	got, err := decodeCalendarCursor(raw, now)
	if err != nil {
		t.Fatalf("decode v2 calendar cursor: %v", err)
	}
	if got.Finished || !got.Snapshot.Equal(snapshot) || !got.StartAt.Equal(startAt) ||
		got.Platform != "CODEFORCES" || got.ExternalID != externalID {
		t.Fatalf("decoded calendar cursor = %+v", got)
	}

	legacy := encodeCursorForTest(t, startAt.UTC().Format(time.RFC3339Nano)+"|CODEFORCES|"+externalID, now)
	if _, err := decodeCalendarCursor(legacy, now); err == nil {
		t.Fatal("legacy calendar cursor accepted")
	} else {
		requireInvalidArgument(t, err, "legacy calendar cursor")
	}
	badPlatform := encodeCursorForTest(t, calendarCursorKey(false, snapshot, startAt, "OTHER", "ext"), now)
	if _, err := decodeCalendarCursor(badPlatform, now); err == nil {
		t.Fatal("calendar cursor with an unknown platform accepted")
	} else {
		requireInvalidArgument(t, err, "bad cursor platform")
	}
	badFlag := encodeCursorForTest(t, strings.Replace(calendarCursorKey(true, snapshot, startAt, "CODEFORCES", "e"), "v2|1", "v2|true", 1), now)
	if _, err := decodeCalendarCursor(badFlag, now); err == nil {
		t.Fatal("calendar cursor with a non-bit finished flag accepted")
	} else {
		requireInvalidArgument(t, err, "bad calendar cursor flag")
	}
	expired, err := httpkit.EncodeCursor(calendarCursorKey(false, snapshot, startAt, "CODEFORCES", "e"), now.Add(-time.Second))
	if err != nil {
		t.Fatalf("encode expired calendar: %v", err)
	}
	if _, err := decodeCalendarCursor(expired, now); err == nil {
		t.Fatal("expired calendar cursor accepted")
	} else {
		requireInvalidArgument(t, err, "expired calendar cursor")
	}
}

func parsePageLink(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse link %q: %v", raw, err)
	}
	return parsed
}

func TestContestLinksPreserveFiltersAndPinCursor(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	snapshot := now.Add(-15 * time.Minute)
	userID := uuid.NewString()
	query := app.ContestQuery{UserID: userID, Platform: "ATCODER", Phase: "RUNNING", Limit: 2}
	openEnd := now.Add(time.Hour)
	last := app.ContestItem{Row: app.ContestRow{ID: uuid.NewString(), StartAt: now.Add(-time.Hour), EndAt: &openEnd}, Phase: domain.PhaseRunning}
	next := contestNextLink(query, last, snapshot, now)
	if next == nil {
		t.Fatal("contest next link is nil")
	}
	parsed := parsePageLink(t, *next)
	for key, want := range map[string]string{"user_id": userID, "platform": "ATCODER", "phase": "RUNNING", "limit": "2"} {
		if got := parsed.Query().Get(key); got != want {
			t.Fatalf("next link %s = %q, want %q (%s)", key, got, want, *next)
		}
	}
	cursor, err := decodeContestCursor(parsed.Query().Get("cursor"), now)
	if err != nil {
		t.Fatalf("decode next cursor: %v", err)
	}
	if cursor.Finished || !cursor.Snapshot.Equal(snapshot) || !cursor.StartAt.Equal(last.Row.StartAt) || cursor.ID != last.Row.ID {
		t.Fatalf("next cursor = %+v, want bucket/snapshot/start/id", cursor)
	}

	closedEnd := snapshot.Add(-time.Minute)
	finished := app.ContestItem{Row: app.ContestRow{ID: uuid.NewString(), StartAt: now.Add(-2 * time.Hour), EndAt: &closedEnd}, Phase: domain.PhaseFinished}
	finNext := contestNextLink(query, finished, snapshot, now)
	if finNext == nil {
		t.Fatal("finished contest next link is nil")
	}
	finCursor, err := decodeContestCursor(parsePageLink(t, *finNext).Query().Get("cursor"), now)
	if err != nil || !finCursor.Finished {
		t.Fatalf("finished next cursor = %+v, %v; want Finished=true", finCursor, err)
	}

	self := parsePageLink(t, contestPath(query, "opaque-cursor"))
	if self.Query().Get("cursor") != "opaque-cursor" || self.Query().Get("platform") != "ATCODER" || self.Query().Get("phase") != "RUNNING" {
		t.Fatalf("self link lost filters/cursor: %s", self.String())
	}
	first := parsePageLink(t, contestFirstPath(query))
	if first.Query().Get("cursor") != "" || first.Query().Get("platform") != "ATCODER" || first.Query().Get("phase") != "RUNNING" || first.Query().Get("user_id") != userID {
		t.Fatalf("first link = %s, want filters without cursor", first.String())
	}
}

func TestCalendarLinksPreserveFiltersAndPinCursor(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	snapshot := now.Add(-time.Hour)
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	view := app.CalendarQueryView{From: from, To: to, Platform: "ATCODER", Phase: "UPCOMING", Limit: 3}
	last := app.CalendarEntry{Platform: "ATCODER", ExternalContestID: "ext-1",
		StartAt: now.Add(time.Hour), EndAt: now.Add(2 * time.Hour)}
	next := calendarNextLink(view, last, snapshot, now)
	if next == nil {
		t.Fatal("calendar next link is nil")
	}
	parsed := parsePageLink(t, *next)
	for key, want := range map[string]string{"from": "2026-12-01T00:00:00Z", "to": "2026-12-10T00:00:00Z",
		"platform": "ATCODER", "phase": "UPCOMING", "limit": "3"} {
		if got := parsed.Query().Get(key); got != want {
			t.Fatalf("calendar next link %s = %q, want %q (%s)", key, got, want, *next)
		}
	}
	cursor, err := decodeCalendarCursor(parsed.Query().Get("cursor"), now)
	if err != nil {
		t.Fatalf("decode calendar next cursor: %v", err)
	}
	if cursor.Finished || !cursor.Snapshot.Equal(snapshot) || !cursor.StartAt.Equal(last.StartAt) ||
		cursor.Platform != last.Platform || cursor.ExternalID != last.ExternalContestID {
		t.Fatalf("calendar next cursor = %+v", cursor)
	}

	finishedLast := last
	finishedLast.EndAt = snapshot.Add(-time.Minute)
	finNext := calendarNextLink(view, finishedLast, snapshot, now)
	if finNext == nil {
		t.Fatal("finished calendar next link is nil")
	}
	finCursor, err := decodeCalendarCursor(parsePageLink(t, *finNext).Query().Get("cursor"), now)
	if err != nil || !finCursor.Finished {
		t.Fatalf("finished calendar cursor = %+v, %v; want Finished=true", finCursor, err)
	}

	self := parsePageLink(t, calendarPath(view, "opaque-cursor"))
	if self.Query().Get("cursor") != "opaque-cursor" || self.Query().Get("from") != "2026-12-01T00:00:00Z" || self.Query().Get("phase") != "UPCOMING" {
		t.Fatalf("calendar self link lost filters/cursor: %s", self.String())
	}
	first := parsePageLink(t, calendarFirstPath(view))
	if first.Query().Get("cursor") != "" || first.Query().Get("from") != "2026-12-01T00:00:00Z" || first.Query().Get("to") != "2026-12-10T00:00:00Z" || first.Query().Get("platform") != "ATCODER" || first.Query().Get("phase") != "UPCOMING" {
		t.Fatalf("calendar first link = %s, want filters without cursor", first.String())
	}
	if got, want := calendarFirstPath(app.CalendarQueryView{From: from, To: to, Limit: 50}),
		"/api/contest-calendar?from=2026-12-01T00%3A00%3A00Z&limit=50&to=2026-12-10T00%3A00%3A00Z"; got != want {
		t.Fatalf("calendar golden link = %q, want %q", got, want)
	}
	if got, want := contestFirstPath(app.ContestQuery{UserID: "u", Phase: "FINISHED", Limit: 20}),
		"/api/contests?limit=20&phase=FINISHED&user_id=u"; got != want {
		t.Fatalf("contests golden link = %q, want %q", got, want)
	}
	if got := calendarFirstPath(app.CalendarQueryView{Limit: 50}); got != "/api/contest-calendar?limit=50" {
		t.Fatalf("default calendar link = %q", got)
	}
}
