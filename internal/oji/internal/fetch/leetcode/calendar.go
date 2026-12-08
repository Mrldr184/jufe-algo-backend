package leetcode

// Submission calendar parsing (08 §5.1).
//
// The endpoint returns a JSON object keyed by the Unix second of each day's
// 00:00 UTC, mapping to that day's submission count. Some deployments wrap the
// object in a JSON string, so both shapes are accepted. Keys that are not
// integers and non-positive counts are ignored; two keys that fall on the same
// calendar day are summed. The result is sorted by date so replay is byte-for-byte
// deterministic.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/fetch"
)

// shanghaiOffsetSeconds is China Standard Time (no DST since 1991).
const shanghaiOffsetSeconds = 8 * 60 * 60

// fetchCalendar pulls and parses the user's submission calendar.
func (f *Fetcher) fetchCalendar(ctx context.Context, slug string) ([]fetch.DailyStat, error) {
	body, err := f.do(ctx, requestSpec{
		method:   http.MethodGet,
		endpoint: f.calendarEndpoint(slug),
		headers:  jsonHeaders(slug),
	})
	if err != nil {
		return nil, err
	}
	return parseCalendar(body)
}

// parseCalendar folds the raw day map into sorted Shanghai-calendar DailyStats.
func parseCalendar(body []byte) ([]fetch.DailyStat, error) {
	counts, err := decodeCalendar(body)
	if err != nil {
		return nil, err
	}
	byDay := make(map[time.Time]int32, len(counts))
	for key, count := range counts {
		day, ok := calendarDay(key)
		if !ok || count <= 0 {
			continue
		}
		byDay[day] = addSubmits(byDay[day], count)
	}
	days := make([]time.Time, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	stats := make([]fetch.DailyStat, 0, len(days))
	for _, day := range days {
		stats = append(stats, fetch.DailyStat{Date: shanghaiDay(day), Submits: byDay[day]})
	}
	return stats, nil
}

// decodeCalendar accepts both the plain object and the quoted-string shape.
func decodeCalendar(body []byte) (map[string]int64, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("leetcode: empty submission calendar")
	}
	if trimmed[0] == '"' {
		var inner string
		if err := json.Unmarshal(trimmed, &inner); err != nil {
			return nil, fmt.Errorf("leetcode: decode quoted calendar: %w", err)
		}
		trimmed = bytes.TrimSpace([]byte(inner))
		if len(trimmed) == 0 {
			return map[string]int64{}, nil
		}
	}
	var counts map[string]int64
	if err := json.Unmarshal(trimmed, &counts); err != nil {
		return nil, fmt.Errorf("leetcode: decode submission calendar: %w", err)
	}
	return counts, nil
}

// calendarDay maps a calendar key to the UTC midnight of that date; non-integer
// keys are skipped (the rest of the map is still usable).
func calendarDay(key string) (time.Time, bool) {
	seconds, err := strconv.ParseInt(strings.TrimSpace(key), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	utc := time.Unix(seconds, 0).UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC), true
}

// shanghaiDay anchors the same calendar date at 00:00 Asia/Shanghai.
func shanghaiDay(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, shanghaiZone())
}

// shanghaiZone returns a fresh fixed +08:00 location (no package-level state).
func shanghaiZone() *time.Location {
	return time.FixedZone("Asia/Shanghai", shanghaiOffsetSeconds)
}

// addSubmits sums counts for one day and saturates at int32.
func addSubmits(current int32, count int64) int32 {
	total := int64(current) + count
	if total > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(total)
}
