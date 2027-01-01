package main

// River 装配与周期作业测试（W3b-03/06、W3c-08/10）。
//
// 覆盖的验收点：
//   · worker kind 只注册一次（重复注册 River 会 panic，这里是确定性的回归网）；
//   · 周期作业 ID 不重复（River 的 PeriodicJobBundle.AddMany 遇到重复 ID 直接 panic，
//     buildPeriodicJobs 把它降级成可返回的错误）；
//   · 赛历调度落在旧 v1 的事实上（每小时第 20 分 / 每 6 小时第 25 分）；
//   · 首轮/在跑作业可取消（worker 把 ctx 取消如实上抛，不吞掉）。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"jufe-algo/internal/ojdata"
	ojdataworker "jufe-algo/internal/ojdata/worker"
)

// wiringLogger discards River's chatty startup logs.
func wiringLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// testOJDataModule builds the OJD workers with nil services: the test only exercises
// registration, never Work.
func testOJDataModule(logger *slog.Logger) *ojdata.Module {
	return &ojdata.Module{
		RankingWorker:         ojdataworker.NewRankingWorker(nil, logger),
		SignalsWorker:         ojdataworker.NewSignalsWorker(nil, logger),
		ContestBackfillWorker: ojdataworker.NewContestBackfillWorker(nil, logger),
	}
}

// expectRegistered asserts the worker kind is already in the registry: AddWorkerSafely
// only fails when a worker for that kind exists.
func expectRegistered(t *testing.T, workers *river.Workers, kind string, worker any) {
	t.Helper()
	switch typed := worker.(type) {
	case *ojiSyncWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojiExpireWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojiScanWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojiRescanWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojiCalendarWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojdataworker.RankingWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojdataworker.SignalsWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	case *ojdataworker.ContestBackfillWorker:
		requireDuplicate(t, kind, river.AddWorkerSafely(workers, typed))
	default:
		t.Fatalf("expectRegistered: unsupported worker type %T", worker)
	}
}

// requireDuplicate fails unless err reports the already-registered kind.
func requireDuplicate(t *testing.T, kind string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("worker kind %q is NOT registered (AddWorkerSafely succeeded)", kind)
	}
	if !strings.Contains(err.Error(), "already registered") {
		t.Fatalf("worker kind %q: unexpected error %v", kind, err)
	}
}

// TestRiverWorkerRegistryCoversEveryKind pins the registered kind set (and, indirectly,
// that no kind was registered twice: the second AddWorker would have panicked).
func TestRiverWorkerRegistryCoversEveryKind(t *testing.T) {
	logger := wiringLogger()
	workers := newRiverWorkers(
		func(w *river.Workers) { registerOJIWorkers(w, nil, logger) },
		func(w *river.Workers) { registerOJDWorkers(w, testOJDataModule(logger)) },
	)
	expectRegistered(t, workers, ojiSyncJobKind, &ojiSyncWorker{logger: logger})
	expectRegistered(t, workers, ojiPeriodicExpireKind, &ojiExpireWorker{logger: logger})
	expectRegistered(t, workers, ojiPeriodicScanKind, &ojiScanWorker{logger: logger})
	expectRegistered(t, workers, ojiPeriodicRescanKind, &ojiRescanWorker{logger: logger})
	expectRegistered(t, workers, ojiCalendarKind, &ojiCalendarWorker{logger: logger})
	expectRegistered(t, workers, "ojdata_refresh_rankings", ojdataworker.NewRankingWorker(nil, logger))
	expectRegistered(t, workers, "ojdata_signals_refresh", ojdataworker.NewSignalsWorker(nil, logger))
	expectRegistered(t, workers, "ojdata_contest_backfill", ojdataworker.NewContestBackfillWorker(nil, logger))
}

// TestRiverPeriodicJobsAreUniqueAndComplete covers ID 唯一性与必填字段。
func TestRiverPeriodicJobsAreUniqueAndComplete(t *testing.T) {
	specs := ojiPeriodicSpecs(true)
	jobs, err := buildPeriodicJobs(specs)
	if err != nil {
		t.Fatalf("buildPeriodicJobs: %v", err)
	}
	if len(jobs) != len(specs) {
		t.Fatalf("jobs = %d, want %d", len(jobs), len(specs))
	}
	duplicated := append(append([]periodicSpec{}, specs...), specs[0])
	if _, dupErr := buildPeriodicJobs(duplicated); dupErr == nil {
		t.Fatal("duplicate periodic job id must be rejected (River would panic)")
	}
	incomplete := []periodicSpec{{id: "", schedule: river.PeriodicInterval(time.Minute),
		newArgs: func() river.JobArgs { return ojiScanArgs{} }}}
	if _, err := buildPeriodicJobs(incomplete); err == nil {
		t.Fatal("periodic job without an id must be rejected")
	}
}

// TestOjiPeriodicSpecIDs pins the OJI schedule (IDs are stable operator-facing keys).
func TestOjiPeriodicSpecIDs(t *testing.T) {
	want := []string{"oji-sync-expire", "oji-sync-scan", "oji-sync-rescan",
		"oji-calendar-cf-at", "oji-calendar-leetcode"}
	got := make([]string, 0, len(want))
	for _, spec := range ojiPeriodicSpecs(true) {
		got = append(got, spec.id)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("periodic ids = %v, want %v", got, want)
	}
}

// TestHourlyAtMinuteLandsOnTheConfiguredMinute covers 「每小时第 20 分」.
func TestHourlyAtMinuteLandsOnTheConfiguredMinute(t *testing.T) {
	schedule := hourlyAtMinute{minute: 20}
	cases := []struct {
		now  time.Time
		want time.Time
	}{
		{now: time.Date(2026, 12, 8, 12, 5, 0, 0, time.UTC), want: time.Date(2026, 12, 8, 12, 20, 0, 0, time.UTC)},
		{now: time.Date(2026, 12, 8, 12, 20, 0, 0, time.UTC), want: time.Date(2026, 12, 8, 13, 20, 0, 0, time.UTC)},
		{now: time.Date(2026, 12, 8, 12, 59, 59, 0, time.UTC), want: time.Date(2026, 12, 8, 13, 20, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		if got := schedule.Next(tc.now); !got.Equal(tc.want) {
			t.Fatalf("Next(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

// TestEveryNthHourAtMinuteLandsOnTheConfiguredSlot covers 「每 6 小时第 25 分」.
func TestEveryNthHourAtMinuteLandsOnTheConfiguredSlot(t *testing.T) {
	schedule := everyNthHourAtMinute{hours: 6, minute: 25}
	cases := []struct {
		now  time.Time
		want time.Time
	}{
		{now: time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC), want: time.Date(2026, 12, 8, 12, 25, 0, 0, time.UTC)},
		{now: time.Date(2026, 12, 8, 12, 24, 0, 0, time.UTC), want: time.Date(2026, 12, 8, 12, 25, 0, 0, time.UTC)},
		{now: time.Date(2026, 12, 8, 12, 25, 0, 0, time.UTC), want: time.Date(2026, 12, 8, 18, 25, 0, 0, time.UTC)},
		{now: time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC), want: time.Date(2026, 12, 9, 0, 25, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		if got := schedule.Next(tc.now); !got.Equal(tc.want) {
			t.Fatalf("Next(%s) = %s, want %s", tc.now, got, tc.want)
		}
	}
}

// TestRiverTimeoutsMatchTheReadModel covers 60s 榜单刷新与超时下限（《数据长什么样》）。
func TestRiverTimeoutsMatchTheReadModel(t *testing.T) {
	if riverRankingInterval != 60*time.Second {
		t.Fatalf("ranking interval = %s, want 60s（W3b-03 / 《数据长什么样》）", riverRankingInterval)
	}
	if riverJobTimeout <= time.Minute {
		t.Fatalf("river job timeout = %s, want > 1min（River 默认 1 分钟会杀掉正常抓取）", riverJobTimeout)
	}
	if riverJobTimeout >= 60*time.Minute {
		t.Fatalf("river job timeout = %s, want < stuck-job rescue threshold", riverJobTimeout)
	}
}

// fakeSyncRunner records the pipeline calls made by the workers.
type fakeSyncRunner struct {
	jobIDs     []string
	err        error
	scanDue    int
	rescan     int
	refreshes  int
	scans      int
	refreshErr error
}

func (r *fakeSyncRunner) RunJob(_ context.Context, jobID string) error {
	r.jobIDs = append(r.jobIDs, jobID)
	return r.err
}

func (r *fakeSyncRunner) ScanDue(context.Context) (int, error) {
	r.scans++
	return r.scanDue, r.err
}

func (r *fakeSyncRunner) RescanQueued(context.Context) (int, error) { return r.rescan, r.err }

func (r *fakeSyncRunner) RefreshSources(context.Context) error {
	r.refreshes++
	return r.refreshErr
}

// fakeCalendarRunner records calendar rounds.
type fakeCalendarRunner struct {
	platforms []string
	calls     int
}

func (r *fakeCalendarRunner) RunPlatforms(_ context.Context, platforms []string) error {
	r.calls++
	r.platforms = platforms
	return nil
}

// TestSyncWorkerRunsOnlyTheJobRowID covers 「以 job 行为准」：worker 只把 job id 交给用例。
func TestSyncWorkerRunsOnlyTheJobRowID(t *testing.T) {
	runner := &fakeSyncRunner{}
	worker := &ojiSyncWorker{runner: runner, logger: wiringLogger()}
	args := ojiSyncArgs{JobID: "job-1", UserID: "forged-user", JobKind: "MANUAL"}
	if err := worker.Work(context.Background(), &river.Job[ojiSyncArgs]{Args: args}); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if len(runner.jobIDs) != 1 || runner.jobIDs[0] != "job-1" {
		t.Fatalf("RunJob calls = %v, want only the job id", runner.jobIDs)
	}
}

// TestCalendarWorkerPassesPlatformSelection covers 两路赛历周期作业只抓自己的平台。
func TestCalendarWorkerPassesPlatformSelection(t *testing.T) {
	runner := &fakeCalendarRunner{}
	worker := &ojiCalendarWorker{runner: runner, logger: wiringLogger()}
	args := ojiCalendarArgs{Platforms: []string{"CODEFORCES", "ATCODER"}}
	if err := worker.Work(context.Background(), &river.Job[ojiCalendarArgs]{Args: args}); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if runner.calls != 1 || len(runner.platforms) != 2 || runner.platforms[0] != "CODEFORCES" {
		t.Fatalf("calendar calls = %d/%v, want one round for CF+AT", runner.calls, runner.platforms)
	}
}

// TestSyncWorkerPropagatesCancellation covers 首轮/在跑作业可取消：取消不吞掉。
func TestSyncWorkerPropagatesCancellation(t *testing.T) {
	runner := &fakeSyncRunner{err: context.Canceled}
	worker := &ojiSyncWorker{runner: runner, logger: wiringLogger()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := worker.Work(ctx, &river.Job[ojiSyncArgs]{Args: ojiSyncArgs{JobID: "job-1"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Work error = %v, want the cancellation surfaced to River", err)
	}
}

// TestWorkersFailLoudlyWithoutRunner covers 未接线时不许静默成功（日志会骗人）。
func TestWorkersFailLoudlyWithoutRunner(t *testing.T) {
	syncWorker := &ojiSyncWorker{logger: wiringLogger()}
	err := syncWorker.Work(context.Background(), &river.Job[ojiSyncArgs]{Args: ojiSyncArgs{JobID: "job-1"}})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("sync worker error = %v, want 'not configured'", err)
	}
}

// --- 周期清理（同步作业 + 插件会话）----------------------------------------

// fixedWiringClock is the injected clock the worker must pass to the sweeper.
type fixedWiringClock struct{ now time.Time }

// Now implements clock.Clock.
func (c fixedWiringClock) Now() time.Time                  { return c.now }
func (c fixedWiringClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// fakeExpireRunner records sync-job expiry sweeps.
type fakeExpireRunner struct {
	calls int
	count int
	err   error
}

func (r *fakeExpireRunner) ExpireStale(context.Context, time.Duration) (int, error) {
	r.calls++
	return r.count, r.err
}

// fakeSessionCleaner records plugin-sync TTL sweeps.
type fakeSessionCleaner struct {
	calls int
	nows  []time.Time
	count int
	err   error
}

func (c *fakeSessionCleaner) ExpireSessions(_ context.Context, now time.Time) (int, error) {
	c.calls++
	c.nows = append(c.nows, now)
	return c.count, c.err
}

// TestExpireWorkerSweepsSyncJobsAndPluginSessions covers the 10-minute cleanup job:
// both the sync-job expiry and the plugin-session TTL sweep run, and the sweep gets
// the injected clock (the worker never calls time.Now itself).
func TestExpireWorkerSweepsSyncJobsAndPluginSessions(t *testing.T) {
	state := &fakeExpireRunner{count: 2}
	sessions := &fakeSessionCleaner{count: 1}
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	worker := &ojiExpireWorker{runner: state, sessions: sessions,
		clock: fixedWiringClock{now: now}, logger: wiringLogger()}

	if err := worker.Work(context.Background(), &river.Job[ojiExpireArgs]{}); err != nil {
		t.Fatalf("Work: %v", err)
	}
	if state.calls != 1 || sessions.calls != 1 {
		t.Fatalf("sweep calls = %d/%d, want 1/1（同一周期作业清两类过期行）", state.calls, sessions.calls)
	}
	if len(sessions.nows) != 1 || !sessions.nows[0].Equal(now) {
		t.Fatalf("sweeper now = %v, want the injected clock %v", sessions.nows, now)
	}
}

// TestExpireWorkerRunsBothSweepsWhenOneFails keeps the two cleanups independent: a
// failing session sweep must not skip the sync-job sweep (and vice versa).
func TestExpireWorkerRunsBothSweepsWhenOneFails(t *testing.T) {
	state := &fakeExpireRunner{count: 1}
	sessions := &fakeSessionCleaner{err: errors.New("db down")}
	worker := &ojiExpireWorker{runner: state, sessions: sessions,
		clock: fixedWiringClock{now: time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)}, logger: wiringLogger()}

	err := worker.Work(context.Background(), &river.Job[ojiExpireArgs]{})
	if err == nil || !strings.Contains(err.Error(), "plugin sync sessions") {
		t.Fatalf("Work error = %v, want the session sweep failure surfaced", err)
	}
	if state.calls != 1 {
		t.Fatalf("sync-job sweep calls = %d, want 1（另一类清理照常执行）", state.calls)
	}
}

// TestScanPeriodicJobRunsOnStart covers 部署/重启后首轮即扫：River 的周期调度只在内存
// （标准 pilot 不持久化 next_run_at），首个调度时刻是「启动 +1h」，不 RunOnStart 就会
// 在每次发布的第一个小时里完全不探测。
func TestScanPeriodicJobRunsOnStart(t *testing.T) {
	found := false
	for _, spec := range ojiPeriodicSpecs(true) {
		if spec.id != "oji-sync-scan" {
			continue
		}
		found = true
		if !spec.runOnStart {
			t.Fatalf("spec %q must run on start", spec.id)
		}
	}
	if !found {
		t.Fatal("oji-sync-scan is not scheduled")
	}
}

// TestStartupFetchSwitch covers OJI_STARTUP_FETCH=off：抓取类周期作业在启动时不得真抓。
// 线上保持默认（到期扫描 + 两个赛历作业 RunOnStart —— 部署后第一小时不能是空的）；
// 测试库与离线演练关掉，否则每个测试库启动即抓一轮并写行，把「恰好 N 行」的断言写脏（t18）。
func TestStartupFetchSwitch(t *testing.T) {
	startup := map[string]bool{
		"oji-sync-scan":         true,
		"oji-calendar-cf-at":    true,
		"oji-calendar-leetcode": true,
	}
	seen := map[string]bool{}
	for _, spec := range ojiPeriodicSpecs(true) {
		seen[spec.id] = true
		if spec.runOnStart != startup[spec.id] {
			t.Errorf("开启时 spec %q runOnStart = %v, want %v", spec.id, spec.runOnStart, startup[spec.id])
		}
	}
	for id := range startup {
		if !seen[id] {
			t.Errorf("抓取类周期作业 %q 不存在（ID 变了要同步运维手册）", id)
		}
	}
	for _, spec := range ojiPeriodicSpecs(false) {
		if spec.runOnStart {
			t.Errorf("OJI_STARTUP_FETCH=off 时 spec %q 仍在启动即跑", spec.id)
		}
	}
}

// --- 周期扫描里的上游新鲜度探测（《数据从哪里来》）----------------------------------

// TestScanWorkerRefreshesSourcesEachRound covers 探测跟扫描走：每轮周期扫描先推一轮
// 上游新鲜度，再建到期作业——两者都是扫描的职责，不依赖有没有作业在跑。
func TestScanWorkerRefreshesSourcesEachRound(t *testing.T) {
	runner := &fakeSyncRunner{scanDue: 2}
	worker := &ojiScanWorker{runner: runner, logger: wiringLogger()}

	for round := 0; round < 2; round++ {
		if err := worker.Work(context.Background(), &river.Job[ojiScanArgs]{}); err != nil {
			t.Fatalf("Work round %d: %v", round, err)
		}
	}
	if runner.refreshes != 2 {
		t.Fatalf("refresh calls = %d, want 1 per scan round", runner.refreshes)
	}
	if runner.scans != 2 {
		t.Fatalf("scan calls = %d, want 1 per scan round", runner.scans)
	}
}

// TestScanWorkerKeepsScanningWhenRefreshFails covers 探测失败不跳过建单：
// 错误照旧上抛给 River，但到期作业仍然建。
func TestScanWorkerKeepsScanningWhenRefreshFails(t *testing.T) {
	runner := &fakeSyncRunner{scanDue: 1, refreshErr: errors.New("oji: source health store is down")}
	worker := &ojiScanWorker{runner: runner, logger: wiringLogger()}

	err := worker.Work(context.Background(), &river.Job[ojiScanArgs]{})
	if err == nil || !strings.Contains(err.Error(), "refresh upstream freshness") {
		t.Fatalf("Work error = %v, want the freshness failure surfaced", err)
	}
	if runner.scans != 1 {
		t.Fatalf("scan calls = %d, want 1（探测失败不阻塞建单）", runner.scans)
	}
}
