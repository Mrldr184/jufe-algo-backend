package app_test

// 平台赛历抓取用例测试：单平台隔离、只 upsert、预算与可取消。

import (
	"context"
	"errors"
	"testing"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/calendar"
)

type fakeCalendarFetcher struct {
	platform string
	contests []calendar.Contest
	err      error
	calls    int
}

func (f *fakeCalendarFetcher) Platform() string { return f.platform }

func (f *fakeCalendarFetcher) Fetch(ctx context.Context) ([]calendar.Contest, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.contests, f.err
}

type fakeCalendarSink struct {
	entries []ojdataapp.CalendarEntry
	err     error
	calls   int
}

func (s *fakeCalendarSink) UpsertCalendar(_ context.Context, entries []ojdataapp.CalendarEntry) error {
	s.calls++
	if s.err != nil {
		return s.err
	}
	s.entries = append(s.entries, entries...)
	return nil
}

func calendarContest(id, title string, start time.Time, duration time.Duration) calendar.Contest {
	return calendar.Contest{PlatformContestID: id, Title: title, URL: "https://example.test/" + id,
		StartAt: start, EndAt: start.Add(duration), RuleType: "CF", Source: "api"}
}

var calendarStart = time.Date(2026, 12, 12, 15, 5, 0, 0, time.UTC)

func TestCalendarSyncUpsertsMappedEntries(t *testing.T) {
	fetcher := &fakeCalendarFetcher{platform: "CodeForces", contests: []calendar.Contest{
		calendarContest("1900", "Round 1900", calendarStart, 2*time.Hour),
		{PlatformContestID: "", Title: "no id", StartAt: calendarStart},
		{PlatformContestID: "1901", Title: "no start"},
	}}
	sink := &fakeCalendarSink{}
	sync := app.NewCalendarSync([]app.CalendarFetcher{fetcher}, sink, fakeClock{now: calendarStart}, testLogger())
	if err := sync.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if sink.calls != 1 || len(sink.entries) != 1 {
		t.Fatalf("sink calls/entries = %d/%d, want 1/1", sink.calls, len(sink.entries))
	}
	entry := sink.entries[0]
	if entry.Platform != "CODEFORCES" || entry.ExternalContestID != "1900" || entry.Kind != "other" ||
		entry.DurationSeconds != 7200 || !entry.EndAt.Equal(calendarStart.Add(2*time.Hour)) ||
		entry.RuleType != "CF" || entry.Source != "api" || !entry.LastSeenAt.Equal(calendarStart.UTC()) {
		t.Fatalf("entry = %+v, want mapped fields with 7200s duration", entry)
	}
}

func TestCalendarSyncIsolatesFailingPlatform(t *testing.T) {
	good := &fakeCalendarFetcher{platform: "ATCODER", contests: []calendar.Contest{
		calendarContest("abc400", "ABC400", calendarStart, 100*time.Minute),
	}}
	bad := &fakeCalendarFetcher{platform: "CODEFORCES", err: errors.New("calendar: upstream returned a non-2xx status: HTTP 403")}
	sink := &fakeCalendarSink{}
	sync := app.NewCalendarSync([]app.CalendarFetcher{bad, good}, sink, fakeClock{now: calendarStart}, testLogger())
	if err := sync.Run(context.Background()); err != nil {
		t.Fatalf("Run must not fail on a single platform error: %v", err)
	}
	if bad.calls != 1 || good.calls != 1 || sink.calls != 1 || len(sink.entries) != 1 || sink.entries[0].Platform != "ATCODER" {
		t.Fatalf("calls=%d/%d sink=%+v, want both called and only ATCODER persisted", bad.calls, good.calls, sink.entries)
	}
}

func TestCalendarSyncUpsertFailureKeepsOthersGoing(t *testing.T) {
	fetcher := &fakeCalendarFetcher{platform: "LEETCODE", contests: []calendar.Contest{
		calendarContest("lc-1", "Weekly 400", calendarStart, time.Hour),
	}}
	sink := &fakeCalendarSink{err: errors.New("db down")}
	sync := app.NewCalendarSync([]app.CalendarFetcher{fetcher}, sink, fakeClock{now: calendarStart}, testLogger())
	if err := sync.Run(context.Background()); err != nil || sink.calls != 1 {
		t.Fatalf("err=%v upserts=%d, want swallowed with 1 upsert", err, sink.calls)
	}
}

func TestCalendarSyncFiltersPlatforms(t *testing.T) {
	cf := &fakeCalendarFetcher{platform: "CodeForces"}
	at := &fakeCalendarFetcher{platform: "ATCODER"}
	lc := &fakeCalendarFetcher{platform: "LEETCODE"}
	sink := &fakeCalendarSink{}
	sync := app.NewCalendarSync([]app.CalendarFetcher{cf, at, lc}, sink, fakeClock{now: calendarStart}, testLogger())
	if err := sync.RunPlatforms(context.Background(), []string{"codeforces", "atcoder"}); err != nil {
		t.Fatalf("RunPlatforms: %v", err)
	}
	if cf.calls != 1 || at.calls != 1 || lc.calls != 0 {
		t.Fatalf("fetch calls = %d/%d/%d, want 1/1/0", cf.calls, at.calls, lc.calls)
	}
}

func TestCalendarSyncStopsOnCancelledContext(t *testing.T) {
	fetcher := &fakeCalendarFetcher{platform: "CodeForces", contests: []calendar.Contest{
		calendarContest("1900", "Round 1900", calendarStart, time.Hour),
	}}
	sink := &fakeCalendarSink{}
	sync := app.NewCalendarSync([]app.CalendarFetcher{fetcher}, sink, fakeClock{now: calendarStart}, testLogger())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sync.Run(ctx); err != nil || sink.calls != 0 {
		t.Fatalf("err=%v sink=%d, want nil/0 on cancelled ctx", err, sink.calls)
	}
}

func TestCalendarSyncWithoutFetchersIsNoop(t *testing.T) {
	sink := &fakeCalendarSink{}
	if err := app.NewCalendarSync(nil, sink, fakeClock{now: calendarStart}, testLogger()).Run(context.Background()); err != nil || sink.calls != 0 {
		t.Fatalf("err=%v sink=%d, want nil/0", err, sink.calls)
	}
}
