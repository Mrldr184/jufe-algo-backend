//go:build integration

package app_test

// 扫描与赛历同步的 L3 集成测试（真 PostgreSQL，-p 1）：并发扫描不重复建单；
// 退避/需重绑在 SQL 侧生效；赛历只 upsert 不删、单平台失败隔离。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/calendar"
	"jufe-algo/internal/platform/clock"
)

type w3cCalendarFetcher struct {
	platform string
	contests []calendar.Contest
	err      error
}

func (f *w3cCalendarFetcher) Platform() string { return f.platform }

func (f *w3cCalendarFetcher) Fetch(context.Context) ([]calendar.Contest, error) {
	return f.contests, f.err
}

func TestIntegrationScanDueIsConcurrencySafe(t *testing.T) {
	stack := w3cOpen(t, nil)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_a", "", false)
	stack.seedBinding(t, w3cUserA, "ATCODER", "at_a", "", false)
	stack.seedBinding(t, w3cUserB, "CODEFORCES", "cf_b", "", false)
	var wg sync.WaitGroup
	results := make([]int, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = stack.pipeline.ScanDue(stack.ctx)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("scan %d: %v", i, errs[i])
		}
	}
	if results[0]+results[1] != 3 || stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`) != 3 ||
		stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE river_job_id IS NOT NULL`) != 3 ||
		stack.enqueuer.calls() != 3 {
		t.Fatalf("created=%d crons=%d river=%d enqueue=%d, want 3/3/3/3",
			results[0]+results[1], stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`),
			stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE river_job_id IS NOT NULL`), stack.enqueuer.calls())
	}
	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil || created != 0 || stack.count(t, `SELECT count(*) FROM oj.sync_jobs`) != 3 {
		t.Fatalf("third scan = (%d, %v) rows=%d, want 0/nil/3", created, err, stack.count(t, `SELECT count(*) FROM oj.sync_jobs`))
	}
}

func TestIntegrationScanDueRespectsBackoff(t *testing.T) {
	stack := w3cOpen(t, nil)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_a", "", false)
	stack.seedBinding(t, w3cUserB, "CODEFORCES", "cf_b", "", false)
	stack.exec(t, `UPDATE oj.sync_states SET consecutive_failure = 2, next_retry_at = now() + interval '1 hour'
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3cUserB))
	stack.seedBinding(t, w3cUserB, "ATCODER", "at_b", "", false)
	stack.exec(t, `UPDATE oj.sync_states SET needs_rebind = true
		WHERE user_id = $1 AND platform = 'ATCODER'`, uuid.MustParse(w3cUserB))

	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil || created != 1 || stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'ATCODER'`) != 0 {
		t.Fatalf("scan = (%d, %v) atcoder=%d, want 1/nil/0", created, err, stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'ATCODER'`))
	}
	stack.exec(t, `UPDATE oj.sync_states SET next_retry_at = now() - interval '1 second'
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3cUserB))
	created, err = stack.pipeline.ScanDue(stack.ctx)
	if err != nil || created != 1 || stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`) != 2 {
		t.Fatalf("second scan = (%d, %v) crons=%d, want 1/nil/2", created, err, stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`))
	}
}

func TestIntegrationScanDueSkipsPluginPlatforms(t *testing.T) {
	stack := w3cOpen(t, nil)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_a", "", false)
	stack.exec(t, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'LUOGU', 'lg_a', 1, now())`, uuid.New(), uuid.MustParse(w3cUserA))
	stack.exec(t, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1, 'LUOGU', 'PLUGIN', 'IDLE')`, uuid.MustParse(w3cUserA))
	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil || created != 1 || stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'LUOGU'`) != 0 {
		t.Fatalf("scan = (%d, %v) luogu=%d, want 1/nil/0", created, err, stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'LUOGU'`))
	}
}

func TestIntegrationCalendarSyncUpsertsWithoutDeleting(t *testing.T) {
	stack := w3cOpen(t, nil)
	start := time.Date(2026, 12, 20, 15, 5, 0, 0, time.UTC)
	cf := &w3cCalendarFetcher{platform: "CodeForces", contests: []calendar.Contest{{
		PlatformContestID: "1900", Title: "Round 1900", URL: "https://codeforces.com/contest/1900",
		StartAt: start, EndAt: start.Add(2 * time.Hour), RuleType: "CF", Source: "api"}}}
	stack.exec(t, `INSERT INTO ojdata.contest_calendar
		(id, platform, external_contest_id, title, start_at, duration_seconds, end_at, rule_type, kind, source)
		VALUES ($1, 'CODEFORCES', 'old-1800', 'Old Round', $2, 7200, $3, 'CF', 'other', 'api')`,
		uuid.New(), start.Add(-30*24*time.Hour), start.Add(-30*24*time.Hour).Add(2*time.Hour))
	sync := app.NewCalendarSync([]app.CalendarFetcher{cf}, stack.ojd.Contests, clock.System{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar`) != 2 {
		t.Fatal("calendar rows after first run = want 2 (new + old preserved)")
	}
	var kind string
	var duration int
	var firstSeen time.Time
	if err := stack.pool.QueryRow(stack.ctx, `SELECT kind, duration_seconds, first_seen_at FROM ojdata.contest_calendar
		WHERE platform = 'CODEFORCES' AND external_contest_id = '1900'`).Scan(&kind, &duration, &firstSeen); err != nil {
		t.Fatalf("load calendar row: %v", err)
	}
	if kind != "other" || duration != 7200 {
		t.Fatalf("calendar row = %s/%ds, want other/7200", kind, duration)
	}

	cf.contests[0].Title = "Round 1900 (updated)"
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	var title string
	var againFirstSeen time.Time
	if err := stack.pool.QueryRow(stack.ctx, `SELECT title, first_seen_at FROM ojdata.contest_calendar
		WHERE platform = 'CODEFORCES' AND external_contest_id = '1900'`).Scan(&title, &againFirstSeen); err != nil {
		t.Fatalf("reload calendar row: %v", err)
	}
	if stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar`) != 2 ||
		title != "Round 1900 (updated)" || !againFirstSeen.Equal(firstSeen) {
		t.Fatalf("second run rows/title/first_seen = %d/%q/%v, want 2/updated/%v",
			stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar`), title, againFirstSeen, firstSeen)
	}
}

func TestIntegrationCalendarFailureKeepsOldRows(t *testing.T) {
	stack := w3cOpen(t, nil)
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	broken := &w3cCalendarFetcher{platform: "CODEFORCES", err: errors.New("calendar: HTTP 403")}
	healthy := &w3cCalendarFetcher{platform: "ATCODER", contests: []calendar.Contest{{
		PlatformContestID: "abc410", Title: "ABC410", URL: "https://atcoder.jp/contests/abc410",
		StartAt: start, EndAt: start.Add(100 * time.Minute), RuleType: "abc", Source: "html"}}}
	sync := app.NewCalendarSync([]app.CalendarFetcher{broken, healthy}, stack.ojd.Contests, clock.System{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("Run must isolate failing platform: %v", err)
	}
	if stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar WHERE platform = 'ATCODER'`) != 1 ||
		stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar WHERE platform = 'CODEFORCES'`) != 0 {
		t.Fatal("calendar rows = want 1 ATCODER and 0 CODEFORCES")
	}
}
