package main

// OJI 同步作业的 River 适配器（W3-A2 / W3c-08/09）。
//
// 领域（internal/oji/app）只认窄接口；这里：
//   · 用 *river.Client[pgx.Tx] 实现 app.SyncEnqueuer，并**强制要求调用方已经在事务里**
//     （《数据从哪里来》：业务表 + 入队同一事务）：InsertTx 从 ctx 取 ambient pgx.Tx，没有事务
//     直接报错，绝不退化成两个事务；失败向上抛错 → 调用方回滚 → oj.sync_jobs 不留痕。
//   · 把周期作业（过期清理 / 到期扫描 / 补投 / 赛历）与 worker 注册进共享 worker set。
//
// 本文件不 import internal/oji/internal/*，只依赖 oji/app 的公开端口与组合根装配的
// *ojiRuntime（oji_wiring.go）。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/tx"
)

// ojiSyncQueue is the OJI queue name from ADR-004.
const ojiSyncQueue = "oj"

// River job kinds owned by OJI.
const (
	ojiSyncJobKind        = "oji_sync_job"
	ojiPeriodicExpireKind = "oji_sync_expire"
	ojiPeriodicRescanKind = "oji_sync_rescan"
	ojiPeriodicScanKind   = "oji_sync_scan"
	ojiCalendarKind       = "oji_calendar_sync"
)

// 周期节奏（W3c-08/10）。08 未规定同步扫描节奏 → 每小时扫、6h 到期窗口（app.SyncDueWindow）；
// 赛历沿用旧 v1 事实：CF+AtCoder 每小时第 20 分、力扣每 6 小时第 25 分。
const (
	ojiExpireInterval         = 10 * time.Minute
	ojiScanInterval           = time.Hour
	ojiRescanInterval         = time.Hour
	ojiCalendarCFAtMinute     = 20
	ojiCalendarLeetCodeHours  = 6
	ojiCalendarLeetCodeMinute = 25
	ojiPeriodicAttempts       = 3
	ojiSyncJobMaxAttempts     = 3
)

// ojiSyncArgs carries the oj.sync_jobs id into the worker. Only the id is trusted:
// the worker re-reads the row (《数据从哪里来》「以 job 行为准，不信 payload」).
type ojiSyncArgs struct {
	JobID    string  `json:"job_id" river:"unique"`
	UserID   string  `json:"user_id"`
	Platform *string `json:"platform,omitempty"`
	JobKind  string  `json:"kind"`
}

// Kind implements river.JobArgs.
func (ojiSyncArgs) Kind() string { return ojiSyncJobKind }

// ojiExpireArgs triggers one expiry sweep.
type ojiExpireArgs struct{}

// Kind implements river.JobArgs.
func (ojiExpireArgs) Kind() string { return ojiPeriodicExpireKind }

// ojiRescanArgs triggers one "QUEUED without River job" compensation sweep.
type ojiRescanArgs struct{}

// Kind implements river.JobArgs.
func (ojiRescanArgs) Kind() string { return ojiPeriodicRescanKind }

// ojiScanArgs triggers one due-account scan.
type ojiScanArgs struct{}

// Kind implements river.JobArgs.
func (ojiScanArgs) Kind() string { return ojiPeriodicScanKind }

// ojiCalendarArgs names the platforms one calendar round fetches.
type ojiCalendarArgs struct {
	Platforms []string `json:"platforms"`
}

// Kind implements river.JobArgs.
func (ojiCalendarArgs) Kind() string { return ojiCalendarKind }

// ojiSyncEnqueuer implements app.SyncEnqueuer on top of the River client.
type ojiSyncEnqueuer struct {
	client *river.Client[pgx.Tx]
	logger *slog.Logger
}

// newOJISyncEnqueuer builds the adapter. The client is bound right after newRiverClient
// returns (the sync-job use case is a River worker, so it must exist before the client);
// until then InsertTx fails loudly instead of enqueueing outside the transaction.
func newOJISyncEnqueuer(logger *slog.Logger) *ojiSyncEnqueuer {
	if logger == nil {
		logger = slog.Default()
	}
	return &ojiSyncEnqueuer{logger: logger}
}

// bind attaches the River client once it is constructed.
func (e *ojiSyncEnqueuer) bind(client *river.Client[pgx.Tx]) { e.client = client }

// InsertTx inserts the River job inside the ambient transaction.
//
// UniqueOpts.ByArgs (job_id is tagged river:"unique") makes a duplicated insertion
// return the existing job instead of queueing the same business job twice — that is
// what makes the periodic rescan/scan compensation idempotent at the queue level.
func (e *ojiSyncEnqueuer) InsertTx(ctx context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	ambient, ok := tx.FromContext(ctx)
	if !ok {
		// Hard failure: a missing transaction would silently split the write in two.
		return 0, fmt.Errorf("oji: enqueue requires an ambient transaction (《数据从哪里来》)")
	}
	if e.client == nil {
		return 0, fmt.Errorf("oji: river client is not configured")
	}
	inserted, err := e.client.InsertTx(ctx, ambient, ojiSyncArgs{
		JobID: envelope.JobID, UserID: envelope.UserID, Platform: envelope.Platform, JobKind: envelope.Kind,
	}, &river.InsertOpts{
		Queue:       ojiSyncQueue,
		MaxAttempts: ojiSyncJobMaxAttempts,
		UniqueOpts:  river.UniqueOpts{ByArgs: true},
	})
	if err != nil {
		return 0, fmt.Errorf("oji: river insert sync job: %w", err)
	}
	return inserted.Job.ID, nil
}

// ojiJobRunner is the job state-machine port (expiry bookkeeping).
type ojiJobRunner interface {
	ExpireStale(ctx context.Context, threshold time.Duration) (int, error)
}

// ojiSessionCleaner is the plugin-sync TTL sweeper (implemented by
// app.PluginSyncService): terminate expired sessions and close their RUNNING runs.
type ojiSessionCleaner interface {
	ExpireSessions(ctx context.Context, now time.Time) (int, error)
}

// ojiSyncRunner is the server-fetch pipeline port (implemented by app.ServerSync).
type ojiSyncRunner interface {
	RunJob(ctx context.Context, jobID string) error
	ScanDue(ctx context.Context) (int, error)
	RescanQueued(ctx context.Context) (int, error)
	// RefreshSources probes upstream freshness once per scan round (《数据从哪里来》).
	RefreshSources(ctx context.Context) error
}

// ojiCalendarRunner is the contest-calendar port (implemented by app.CalendarSync).
type ojiCalendarRunner interface {
	RunPlatforms(ctx context.Context, platforms []string) error
}

// ojiSyncWorker executes one queued job through the fetch pipeline.
type ojiSyncWorker struct {
	river.WorkerDefaults[ojiSyncArgs]
	runner ojiSyncRunner
	logger *slog.Logger
}

// Work runs one sync job. Infrastructure errors are returned so River retries them;
// recorded business failures come back as nil (the job is already terminal).
func (w *ojiSyncWorker) Work(ctx context.Context, job *river.Job[ojiSyncArgs]) error {
	if w.runner == nil {
		return fmt.Errorf("oji: sync runner is not configured")
	}
	if err := w.runner.RunJob(ctx, job.Args.JobID); err != nil {
		return fmt.Errorf("oji: run sync job %s: %w", job.Args.JobID, err)
	}
	return nil
}

// ojiExpireWorker runs the periodic OJI cleanup sweep: stale sync jobs (releases the
// active unique key) and expired plugin-sync sessions (terminates the session and
// closes its still-RUNNING audit row). Both are idempotent.
type ojiExpireWorker struct {
	river.WorkerDefaults[ojiExpireArgs]
	runner   ojiJobRunner
	sessions ojiSessionCleaner
	clock    clock.Clock
	logger   *slog.Logger
}

// Work runs one cleanup sweep. A failure in one sweep never hides the other: both run,
// and the errors are joined so River retries the whole (idempotent) job.
func (w *ojiExpireWorker) Work(ctx context.Context, _ *river.Job[ojiExpireArgs]) error {
	var failures []error
	if w.runner != nil {
		count, err := w.runner.ExpireStale(ctx, app.DefaultExpireThreshold)
		if err != nil {
			failures = append(failures, fmt.Errorf("oji: expire stale sync jobs: %w", err))
		} else if count > 0 {
			w.logger.InfoContext(ctx, "oji: periodic expiry", "expired", count)
		}
	}
	if w.sessions != nil && w.clock != nil {
		expired, err := w.sessions.ExpireSessions(ctx, w.clock.Now())
		if err != nil {
			failures = append(failures, fmt.Errorf("oji: expire plugin sync sessions: %w", err))
		} else if expired > 0 {
			w.logger.InfoContext(ctx, "oji: plugin sync sessions expired", "sessions", expired)
		}
	}
	return errors.Join(failures...)
}

// ojiScanWorker creates the CRON jobs of due accounts (W3c-08).
type ojiScanWorker struct {
	river.WorkerDefaults[ojiScanArgs]
	runner ojiSyncRunner
	logger *slog.Logger
}

// Work runs one due-account scan; the active unique key makes it idempotent.
//
// 上游新鲜度探测搭这一轮（《数据从哪里来》）：扫描是每小时固定发生的周期事件，
// 而作业是否到期取决于用户数据——探测跟着扫描走才不会被「成功的空抓取」饿死。
// 两件事互相独立：探测失败不跳过建单，建单失败也不吞掉探测错误。
func (w *ojiScanWorker) Work(ctx context.Context, _ *river.Job[ojiScanArgs]) error {
	if w.runner == nil {
		return nil
	}
	var failures []error
	if err := w.runner.RefreshSources(ctx); err != nil {
		failures = append(failures, fmt.Errorf("oji: refresh upstream freshness: %w", err))
	}
	created, err := w.runner.ScanDue(ctx)
	if err != nil {
		failures = append(failures, fmt.Errorf("oji: scan due sync accounts: %w", err))
	} else if created > 0 {
		w.logger.InfoContext(ctx, "oji: periodic scan enqueued jobs", "created", created)
	}
	return errors.Join(failures...)
}

// ojiRescanWorker re-enqueues QUEUED jobs that lost their River job (W3c-08 补投).
type ojiRescanWorker struct {
	river.WorkerDefaults[ojiRescanArgs]
	runner ojiSyncRunner
	logger *slog.Logger
}

// Work runs one compensation sweep; repeated runs are idempotent.
func (w *ojiRescanWorker) Work(ctx context.Context, _ *river.Job[ojiRescanArgs]) error {
	if w.runner == nil {
		return nil
	}
	requeued, err := w.runner.RescanQueued(ctx)
	if err != nil {
		return fmt.Errorf("oji: rescan queued sync jobs: %w", err)
	}
	if requeued > 0 {
		w.logger.InfoContext(ctx, "oji: periodic rescan re-enqueued", "count", requeued)
	}
	return nil
}

// ojiCalendarWorker fetches and upserts the platform contest calendar (W3c-10).
type ojiCalendarWorker struct {
	river.WorkerDefaults[ojiCalendarArgs]
	runner ojiCalendarRunner
	logger *slog.Logger
}

// Work runs one calendar round for the platforms in the payload.
func (w *ojiCalendarWorker) Work(ctx context.Context, job *river.Job[ojiCalendarArgs]) error {
	if w.runner == nil {
		return nil
	}
	if err := w.runner.RunPlatforms(ctx, job.Args.Platforms); err != nil {
		return fmt.Errorf("oji: contest calendar sync: %w", err)
	}
	return nil
}

// registerOJIWorkers adds the OJI workers to the shared worker set. A nil runtime
// registers workers with nil runners (tests build the same set without use cases).
func registerOJIWorkers(workers *river.Workers, runtime *ojiRuntime, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	var (
		state      ojiJobRunner
		syncer     ojiSyncRunner
		calendar   ojiCalendarRunner
		pluginSync ojiSessionCleaner
		clock      clock.Clock
	)
	if runtime != nil {
		state, syncer, calendar = runtime.jobState, runtime.syncer, runtime.calendar
		pluginSync, clock = runtime.pluginSync, runtime.clock
	}
	river.AddWorker(workers, &ojiSyncWorker{runner: syncer, logger: logger})
	river.AddWorker(workers, &ojiExpireWorker{runner: state, sessions: pluginSync, clock: clock, logger: logger})
	river.AddWorker(workers, &ojiScanWorker{runner: syncer, logger: logger})
	river.AddWorker(workers, &ojiRescanWorker{runner: syncer, logger: logger})
	river.AddWorker(workers, &ojiCalendarWorker{runner: calendar, logger: logger})
}

// ojiPeriodicSpecs is the OJI schedule (expiry 10min, scan/rescan hourly, calendar).
//
// startupFetch 控制三个抓取类作业是否 RunOnStart：线上要（River 的周期调度只在内存，
// 不即时跑的话部署后第一小时探测与赛历都是空的）；测试库与离线演练关掉，否则每个测试库
// 启动即真抓一次并写行，把「恰好 N 行」的断言写脏（t18：OJI_STARTUP_FETCH=off）。
func ojiPeriodicSpecs(startupFetch bool) []periodicSpec {
	return []periodicSpec{
		{
			id: "oji-sync-expire", schedule: river.PeriodicInterval(ojiExpireInterval),
			queue: ojiSyncQueue, maxAttempts: ojiPeriodicAttempts,
			newArgs: func() river.JobArgs { return ojiExpireArgs{} },
		},
		{
			// 启动即扫一轮：River 的周期调度只在内存（标准 pilot 不持久化 next_run_at），
			// 重启后首个调度时刻是「启动 +1h」，线上因此出现过部署后一小时探测不跑。
			id: "oji-sync-scan", schedule: river.PeriodicInterval(ojiScanInterval),
			queue: ojiSyncQueue, maxAttempts: ojiPeriodicAttempts, runOnStart: startupFetch,
			newArgs: func() river.JobArgs { return ojiScanArgs{} },
		},
		{
			id: "oji-sync-rescan", schedule: river.PeriodicInterval(ojiRescanInterval),
			queue: ojiSyncQueue, maxAttempts: ojiPeriodicAttempts,
			newArgs: func() river.JobArgs { return ojiRescanArgs{} },
		},
		{
			// 旧 v1：启动后 30s 跑首轮，避免部署后第一小时赛历为空；RunOnStart 等价。
			id: "oji-calendar-cf-at", schedule: hourlyAtMinute{minute: ojiCalendarCFAtMinute},
			queue: ojiSyncQueue, maxAttempts: ojiPeriodicAttempts, runOnStart: startupFetch,
			newArgs: func() river.JobArgs {
				return ojiCalendarArgs{Platforms: []string{ojcatalog.CodeForces, ojcatalog.AtCoder}}
			},
		},
		{
			id:       "oji-calendar-leetcode",
			schedule: everyNthHourAtMinute{hours: ojiCalendarLeetCodeHours, minute: ojiCalendarLeetCodeMinute},
			queue:    ojiSyncQueue, maxAttempts: ojiPeriodicAttempts, runOnStart: startupFetch,
			newArgs: func() river.JobArgs {
				return ojiCalendarArgs{Platforms: []string{ojcatalog.LeetCode}}
			},
		},
	}
}

// ojiPeriodicJobs renders the OJI periodic jobs, rejecting duplicate IDs (River
// panics on them, so the composition root turns it into a startup error).
func ojiPeriodicJobs(startupFetch bool) ([]*river.PeriodicJob, error) {
	return buildPeriodicJobs(ojiPeriodicSpecs(startupFetch))
}
