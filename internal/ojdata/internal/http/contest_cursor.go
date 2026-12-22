package http

// Cursor codecs and page links for contests and the contest calendar.
//
// A continuation key carries the first page's snapshot and the finished bucket of
// the last returned row. Reusing that snapshot for the bucket, phase filter and
// phase mapping keeps a scroll stable when a contest crosses start/end mid-read.
// The key is wrapped by platform/httpkit (base64url JSON, 24h TTL), so callers
// treat the whole cursor as opaque.

import (
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// Cursor versions: contests v3 adds the filter fingerprint to the v2 keyset key;
// the calendar keeps v2. Older shapes are rejected, never reinterpreted.
const (
	contestListCursorVersion = "v3"
	calendarCursorVersion    = "v2"
)

func invalidContestCursor() error { return problem.ErrInvalid("参数 cursor 不合法。") }

func encodeCursorKey(key string, now time.Time) *string {
	encoded, err := httpkit.EncodeCursor(key, now.Add(httpkit.DefaultCursorTTL))
	if err != nil {
		return nil
	}
	return &encoded
}

func cursorFinishedFlag(finished bool) string {
	if finished {
		return "1"
	}
	return "0"
}

func parseCursorFinished(raw string) (bool, bool) {
	switch raw {
	case "0":
		return false, true
	case "1":
		return true, true
	default:
		return false, false
	}
}

func parseCursorTime(raw string) (time.Time, bool) {
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || parsed.IsZero() {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

func validCursorPlatform(platform string) bool {
	switch platform {
	case "CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE":
		return true
	}
	return false
}

func contestCursorKey(finished bool, snapshot, startAt time.Time, id, filters string) string {
	return strings.Join([]string{
		contestListCursorVersion, cursorFinishedFlag(finished),
		snapshot.UTC().Format(time.RFC3339Nano), startAt.UTC().Format(time.RFC3339Nano), id, filters,
	}, "|")
}

func calendarCursorKey(finished bool, snapshot, startAt time.Time, platform, externalID string) string {
	return strings.Join([]string{
		calendarCursorVersion, cursorFinishedFlag(finished),
		snapshot.UTC().Format(time.RFC3339Nano), startAt.UTC().Format(time.RFC3339Nano), platform, externalID,
	}, "|")
}

func validCursorFilters(raw string) bool {
	if len(raw) != 64 {
		return false
	}
	_, err := hex.DecodeString(raw)
	return err == nil
}

func decodeContestCursor(raw string, now time.Time) (*app.ContestCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, "|", 6)
	if len(parts) != 6 || parts[0] != contestListCursorVersion {
		return nil, invalidContestCursor()
	}
	finished, ok := parseCursorFinished(parts[1])
	if !ok {
		return nil, invalidContestCursor()
	}
	snapshot, ok := parseCursorTime(parts[2])
	if !ok {
		return nil, invalidContestCursor()
	}
	startAt, ok := parseCursorTime(parts[3])
	if !ok {
		return nil, invalidContestCursor()
	}
	if _, err := uuid.Parse(parts[4]); err != nil || !validCursorFilters(parts[5]) {
		return nil, invalidContestCursor()
	}
	return &app.ContestCursor{Finished: finished, Snapshot: snapshot, StartAt: startAt,
		ID: parts[4], Filters: parts[5]}, nil
}

func decodeCalendarCursor(raw string, now time.Time) (*app.CalendarCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, now)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(cursor.Key, "|", 6)
	if len(parts) != 6 || parts[0] != calendarCursorVersion {
		return nil, invalidContestCursor()
	}
	finished, ok := parseCursorFinished(parts[1])
	if !ok {
		return nil, invalidContestCursor()
	}
	snapshot, ok := parseCursorTime(parts[2])
	if !ok {
		return nil, invalidContestCursor()
	}
	startAt, ok := parseCursorTime(parts[3])
	if !ok || !validCursorPlatform(parts[4]) {
		return nil, invalidContestCursor()
	}
	return &app.CalendarCursor{Finished: finished, Snapshot: snapshot, StartAt: startAt,
		Platform: parts[4], ExternalID: parts[5]}, nil
}

// ── page links ───────────────────────────────────────────────────────

func contestQueryValues(query app.ContestQuery) url.Values {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(query.Limit))
	if query.Scope == domain.ContestScopeAll {
		values.Set("scope", domain.ContestScopeAll)
	} else {
		values.Set("user_id", query.UserID)
	}
	if query.Platform != "" {
		values.Set("platform", query.Platform)
	}
	if query.Phase != "" {
		values.Set("phase", query.Phase)
	}
	if query.Q != "" {
		values.Set("q", query.Q)
	}
	if query.From != nil {
		values.Set("from", query.From.UTC().Format(time.RFC3339Nano))
	}
	if query.To != nil {
		values.Set("to", query.To.UTC().Format(time.RFC3339Nano))
	}
	if query.Joined {
		values.Set("joined", "true")
	}
	return values
}

func contestPath(query app.ContestQuery, rawCursor string) string {
	values := contestQueryValues(query)
	if rawCursor != "" {
		values.Set("cursor", rawCursor)
	}
	return "/api/contests?" + values.Encode()
}

func contestFirstPath(query app.ContestQuery) string { return contestPath(query, "") }

func contestNextLink(query app.ContestQuery, last app.ContestItem, snapshot, now time.Time) *string {
	finished := domain.ContestFinished(last.Row.EndAt, snapshot)
	key := contestCursorKey(finished, snapshot, last.Row.StartAt, last.Row.ID,
		app.ContestFilterFingerprint(query))
	cursor := encodeCursorKey(key, now)
	if cursor == nil {
		return nil
	}
	link := contestPath(query, *cursor)
	return &link
}

func calendarQueryValues(view app.CalendarQueryView) url.Values {
	values := url.Values{}
	values.Set("limit", strconv.Itoa(view.Limit))
	if !view.From.IsZero() {
		values.Set("from", view.From.UTC().Format(time.RFC3339Nano))
	}
	if !view.To.IsZero() {
		values.Set("to", view.To.UTC().Format(time.RFC3339Nano))
	}
	if view.Platform != "" {
		values.Set("platform", view.Platform)
	}
	if view.Phase != "" {
		values.Set("phase", view.Phase)
	}
	return values
}

func calendarPath(view app.CalendarQueryView, rawCursor string) string {
	values := calendarQueryValues(view)
	if rawCursor != "" {
		values.Set("cursor", rawCursor)
	}
	return "/api/contest-calendar?" + values.Encode()
}

func calendarFirstPath(view app.CalendarQueryView) string { return calendarPath(view, "") }

func calendarNextLink(view app.CalendarQueryView, last app.CalendarEntry, snapshot, now time.Time) *string {
	finished := domain.CalendarFinished(last.EndAt, snapshot)
	key := calendarCursorKey(finished, snapshot, last.StartAt, last.Platform, last.ExternalContestID)
	cursor := encodeCursorKey(key, now)
	if cursor == nil {
		return nil
	}
	link := calendarPath(view, *cursor)
	return &link
}
