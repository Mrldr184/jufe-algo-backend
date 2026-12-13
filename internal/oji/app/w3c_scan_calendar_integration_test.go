//go:build integration

package app_test

// W3c-08/10 的 L3 集成测试（真 PostgreSQL，-p 1）：
//   · 并发扫描不重复建单（活跃部分唯一键）+ 每行都有 river_job_id；
//   · 赛历抓取 → OJD upsert：只 upsert 不删、重复跑幂等、单平台失败隔离。
//
// 复用 w3c_pipeline_integration_test.go 的 w3cStack（同一 package + build tag）。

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

// w3cCalendarFetcher is one scripted calendar source.
type w3cCalendarFetcher struct {
	platform string
	contests []calendar.Contest
	err      error
}

func (f *w3cCalendarFetcher) Platform() string { return f.platform }

func (f *w3cCalendarFetcher) Fetch(context.Context) ([]calendar.Contest, error) {
	return f.contests, f.err
}

// TestIntegrationScanDueIsConcurrencySafe covers 并发扫描：同一到期账号只建一单。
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
	if created := results[0] + results[1]; created != 3 {
		t.Fatalf("created = %d across two concurrent scans, want exactly 3（不重复建单）", created)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`); got != 3 {
		t.Fatalf("oj.sync_jobs CRON rows = %d, want 3", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE river_job_id IS NOT NULL`); got != 3 {
		t.Fatalf("jobs with river_job_id = %d, want 3（建单与入队同事务）", got)
	}
	if stack.enqueuer.calls() != 3 {
		t.Fatalf("enqueue calls = %d, want 3", stack.enqueuer.calls())
	}

	// 第三轮：活跃唯一键仍在，重复扫描不再建单也不入队。
	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil || created != 0 {
		t.Fatalf("third scan = (%d, %v), want (0, nil)", created, err)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs`); got != 3 {
		t.Fatalf("oj.sync_jobs rows = %d after rescan, want 3", got)
	}
}

// TestIntegrationScanDueRespectsBackoff covers 退避与「需重绑」在 SQL 侧真的生效：
// 未到 next_retry_at 的绑定本轮不建单，到期后才重新进扫描；needs_rebind 的绑定永不
// 自动重试（永久错误只能靠用户换绑解除）。
func TestIntegrationScanDueRespectsBackoff(t *testing.T) {
	stack := w3cOpen(t, nil)
	// A：从未成功、没有退避 → 到期。
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_a", "", false)
	// B/CODEFORCES：连续失败 2 次、下一次在 1h 后 → 本轮跳过。
	stack.seedBinding(t, w3cUserB, "CODEFORCES", "cf_b", "", false)
	stack.exec(t, `UPDATE oj.sync_states SET consecutive_failure = 2, next_retry_at = now() + interval '1 hour'
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3cUserB))
	// B/ATCODER：永久错误 → 需重绑，永不自动重试。
	stack.seedBinding(t, w3cUserB, "ATCODER", "at_b", "", false)
	stack.exec(t, `UPDATE oj.sync_states SET needs_rebind = true
		WHERE user_id = $1 AND platform = 'ATCODER'`, uuid.MustParse(w3cUserB))

	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil {
		t.Fatalf("ScanDue: %v", err)
	}
	if created != 1 {
		t.Fatalf("created = %d, want 1（只有无退避的 A 到期）", created)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'ATCODER'`); got != 0 {
		t.Fatalf("ATCODER jobs = %d, want 0（需重绑的绑定不自动重试）", got)
	}

	// 退避到期后 B 重新进入扫描；A 的 CRON 作业仍活跃，幂等不重复建单。
	stack.exec(t, `UPDATE oj.sync_states SET next_retry_at = now() - interval '1 second'
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3cUserB))
	created, err = stack.pipeline.ScanDue(stack.ctx)
	if err != nil {
		t.Fatalf("second ScanDue: %v", err)
	}
	if created != 1 {
		t.Fatalf("second created = %d, want 1（退避到期后重试）", created)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE kind = 'CRON'`); got != 2 {
		t.Fatalf("CRON rows = %d, want 2", got)
	}
}

// TestIntegrationScanDueSkipsPluginPlatforms covers 跳过插件平台（洛谷/QOJ 只走插件）。
func TestIntegrationScanDueSkipsPluginPlatforms(t *testing.T) {
	stack := w3cOpen(t, nil)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_a", "", false)
	stack.exec(t, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'LUOGU', 'lg_a', 1, now())`, uuid.New(), uuid.MustParse(w3cUserA))
	stack.exec(t, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1, 'LUOGU', 'PLUGIN', 'IDLE')`, uuid.MustParse(w3cUserA))

	created, err := stack.pipeline.ScanDue(stack.ctx)
	if err != nil {
		t.Fatalf("ScanDue: %v", err)
	}
	if created != 1 {
		t.Fatalf("created = %d, want 1（只有 SERVER 平台被扫描）", created)
	}
	if got := stack.count(t, `SELECT count(*) FROM oj.sync_jobs WHERE platform = 'LUOGU'`); got != 0 {
		t.Fatalf("LUOGU jobs = %d, want 0（插件平台不排服务端抓取）", got)
	}
}

// TestIntegrationCalendarSyncUpsertsWithoutDeleting covers 赛历 upsert 幂等与保留旧行。
func TestIntegrationCalendarSyncUpsertsWithoutDeleting(t *testing.T) {
	stack := w3cOpen(t, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	start := time.Date(2026, 12, 20, 15, 5, 0, 0, time.UTC)
	cf := &w3cCalendarFetcher{platform: "CodeForces", contests: []calendar.Contest{{
		PlatformContestID: "1900", Title: "Round 1900", URL: "https://codeforces.com/contest/1900",
		StartAt: start, EndAt: start.Add(2 * time.Hour), RuleType: "CF", Source: "api"}}}
	// 预置一条历史行：抓取不得删除任何旧赛程（08 §2.16-2）。
	stack.exec(t, `INSERT INTO ojdata.contest_calendar
		(id, platform, external_contest_id, title, start_at, duration_seconds, end_at, rule_type, kind, source)
		VALUES ($1, 'CODEFORCES', 'old-1800', 'Old Round', $2, 7200, $3, 'CF', 'other', 'api')`,
		uuid.New(), start.Add(-30*24*time.Hour), start.Add(-30*24*time.Hour).Add(2*time.Hour))

	sync := app.NewCalendarSync([]app.CalendarFetcher{cf}, stack.ojd.Contests, clock.System{}, logger)
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar`); got != 2 {
		t.Fatalf("calendar rows = %d, want 2（新行 1 + 旧行保留 1）", got)
	}
	var kind string
	var duration int
	if err := stack.pool.QueryRow(stack.ctx, `SELECT kind, duration_seconds FROM ojdata.contest_calendar
		WHERE platform = 'CODEFORCES' AND external_contest_id = '1900'`).Scan(&kind, &duration); err != nil {
		t.Fatalf("load calendar row: %v", err)
	}
	if kind != "other" || duration != 7200 {
		t.Fatalf("calendar row = %s/%ds, want other/7200", kind, duration)
	}
	var firstSeen time.Time
	if err := stack.pool.QueryRow(stack.ctx, `SELECT first_seen_at FROM ojdata.contest_calendar
		WHERE platform = 'CODEFORCES' AND external_contest_id = '1900'`).Scan(&firstSeen); err != nil {
		t.Fatalf("load first_seen_at: %v", err)
	}

	// 第二轮：标题变化 → 同一行 upsert（不改 first_seen_at、不新增行）。
	cf.contests[0].Title = "Round 1900 (updated)"
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar`); got != 2 {
		t.Fatalf("calendar rows after replay = %d, want 2（upsert 幂等）", got)
	}
	var title string
	var againFirstSeen time.Time
	if err := stack.pool.QueryRow(stack.ctx, `SELECT title, first_seen_at FROM ojdata.contest_calendar
		WHERE platform = 'CODEFORCES' AND external_contest_id = '1900'`).Scan(&title, &againFirstSeen); err != nil {
		t.Fatalf("reload calendar row: %v", err)
	}
	if title != "Round 1900 (updated)" {
		t.Fatalf("title = %q, want the updated title", title)
	}
	if !againFirstSeen.Equal(firstSeen) {
		t.Fatalf("first_seen_at = %s, want unchanged %s", againFirstSeen, firstSeen)
	}
}

// TestIntegrationCalendarFailureKeepsOldRows covers 单平台失败隔离 + 保留旧数据。
func TestIntegrationCalendarFailureKeepsOldRows(t *testing.T) {
	stack := w3cOpen(t, nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	start := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	broken := &w3cCalendarFetcher{platform: "CODEFORCES",
		err: errors.New("calendar: upstream returned a non-2xx status: HTTP 403")}
	healthy := &w3cCalendarFetcher{platform: "ATCODER", contests: []calendar.Contest{{
		PlatformContestID: "abc410", Title: "ABC410", URL: "https://atcoder.jp/contests/abc410",
		StartAt: start, EndAt: start.Add(100 * time.Minute), RuleType: "abc", Source: "html"}}}

	sync := app.NewCalendarSync([]app.CalendarFetcher{broken, healthy}, stack.ojd.Contests, clock.System{}, logger)
	if err := sync.Run(stack.ctx); err != nil {
		t.Fatalf("Run must isolate the failing platform: %v", err)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar WHERE platform = 'ATCODER'`); got != 1 {
		t.Fatalf("ATCODER rows = %d, want 1（健康平台照常入库）", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.contest_calendar WHERE platform = 'CODEFORCES'`); got != 0 {
		t.Fatalf("CODEFORCES rows = %d, want 0（失败平台不写脏数据）", got)
	}
}
