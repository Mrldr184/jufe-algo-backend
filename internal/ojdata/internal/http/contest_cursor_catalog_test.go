package http

import (
	"testing"
	"time"

	"jufe-algo/internal/ojcatalog"
)

// TestCalendarCursorAcceptsExactlyCatalogPlatforms locks cursor platform validation to
// ojcatalog: every canonical code round-trips, unknown or non-canonical spellings fail 400.
func TestCalendarCursorAcceptsExactlyCatalogPlatforms(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	snapshot := now.Add(-time.Minute)
	startAt := now.Add(time.Hour)
	for _, code := range ojcatalog.Codes() {
		raw := encodeCursorForTest(t, calendarCursorKey(false, snapshot, startAt, code, "ext-1"), now)
		got, err := decodeCalendarCursor(raw, now)
		if err != nil {
			t.Fatalf("decode calendar cursor for %s: %v", code, err)
		}
		if got.Platform != code {
			t.Fatalf("decoded platform = %q, want %q", got.Platform, code)
		}
	}
	for _, invalid := range []string{"OTHER", "codeforces", "CODEFORCES "} {
		raw := encodeCursorForTest(t, calendarCursorKey(false, snapshot, startAt, invalid, "ext-1"), now)
		if _, err := decodeCalendarCursor(raw, now); err == nil {
			t.Fatalf("calendar cursor with invalid platform %q accepted", invalid)
		} else {
			requireInvalidArgument(t, err, "invalid platform "+invalid)
		}
	}
}
