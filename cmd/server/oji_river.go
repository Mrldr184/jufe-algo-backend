package main

// OJI 同步作业的 River 适配器（W3-A2 / task-62）。
//
// 领域（internal/oji/app）只认 SyncEnqueuer 窄接口；这里用 *river.Client[pgx.Tx]
// 实现它，并且**强制要求调用方已经在事务里**（08 §2.7-1：业务表 + 入队同一事务）：
//   · InsertTx 从 ctx 取 ambient pgx.Tx（没有事务直接报错，绝不退化成两个事务）；
//   · 失败向上抛错 → 调用方事务回滚 → oj.sync_jobs 不留痕。
//
// 另外提供 worker/periodic 注册助手（过期清理、入队补偿），由组合根在 serve.go 调用；
// 本文件不 import internal/oji/internal/*，只依赖 oji/app 的公开端口。

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/tx"
)

// ojiSyncQueue is the OJI queue name from ADR-004.
const ojiSyncQueue = "oj"

// ojiSyncJobKind is the River job kind for one sync job.
const ojiSyncJobKind = "oji_sync_job"

// ojiPeriodicExpireKind is the periodic / expiry cleanup kind.
const ojiPeriodicExpireKind = "oji_sync_expire"

// ojiPeriodicRescanKind re-enqueues QUEUED jobs that lost their River job.
const ojiPeriodicRescanKind = "oji_sync_rescan"

// ojiSyncArgs carries the oj.sync_jobs id into the worker.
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
func (e *ojiSyncEnqueuer) InsertTx(ctx context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	ambient, ok := tx.FromContext(ctx)
	if !ok {
		// Hard failure: a missing transaction would silently split the write in two.
		return 0, fmt.Errorf("oji: enqueue requires an ambient transaction (08 §2.7-1)")
	}
	if e.client == nil {
		return 0, fmt.Errorf("oji: river client is not configured")
	}
	inserted, err := e.client.InsertTx(ctx, ambient, ojiSyncArgs{
		JobID: envelope.JobID, UserID: envelope.UserID, Platform: envelope.Platform, JobKind: envelope.Kind,
	}, &river.InsertOpts{Queue: ojiSyncQueue, MaxAttempts: 3})
	if err != nil {
		return 0, fmt.Errorf("oji: river insert sync job: %w", err)
	}
	return inserted.Job.ID, nil
}

// ojiSyncRunner is the OJI worker's narrow port (implemented by app.SyncJobService).
type ojiSyncRunner interface {
	Start(ctx context.Context, jobID string) (app.SyncJob, error)
	Succeed(ctx context.Context, jobID string) (app.SyncJob, error)
	Fail(ctx context.Context, jobID, code, message string) (app.SyncJob, error)
	ExpireStale(ctx context.Context, threshold time.Duration) (int, error)
}

// ojiSyncWorker advances the state machine for one queued job. The actual OJ fetch
// lands with the crawler slice; this slice owns the state transitions only.
type ojiSyncWorker struct {
	river.WorkerDefaults[ojiSyncArgs]
	runner ojiSyncRunner
	logger *slog.Logger
}

// Work runs one sync job: QUEUED -> RUNNING -> SUCCEEDED (fetch is a later slice).
func (w *ojiSyncWorker) Work(ctx context.Context, job *river.Job[ojiSyncArgs]) error {
	if w.runner == nil {
		return fmt.Errorf("oji: sync runner is not configured")
	}
	if _, err := w.runner.Start(ctx, job.Args.JobID); err != nil {
		return fmt.Errorf("oji: start sync job %s: %w", job.Args.JobID, err)
	}
	if _, err := w.runner.Succeed(ctx, job.Args.JobID); err != nil {
		return fmt.Errorf("oji: finish sync job %s: %w", job.Args.JobID, err)
	}
	w.logger.InfoContext(ctx, "oji: sync job finished", "job_id", job.Args.JobID)
	return nil
}

// ojiExpireWorker runs the periodic expiry sweep (releases stale active keys).
type ojiExpireWorker struct {
	river.WorkerDefaults[ojiExpireArgs]
	runner ojiSyncRunner
	logger *slog.Logger
}

// Work runs one expiry sweep; repeated runs are idempotent.
func (w *ojiExpireWorker) Work(ctx context.Context, _ *river.Job[ojiExpireArgs]) error {
	if w.runner == nil {
		return nil
	}
	count, err := w.runner.ExpireStale(ctx, app.DefaultExpireThreshold)
	if err != nil {
		return fmt.Errorf("oji: expire stale sync jobs: %w", err)
	}
	if count > 0 {
		w.logger.InfoContext(ctx, "oji: periodic expiry", "expired", count)
	}
	return nil
}

// ojiRescanWorker logs the compensation sweep. Create() always enqueues inside the
// same tx, so a QUEUED row without river_job_id can only come from a legacy row;
// this sweep exists to make the periodic policy explicit and is idempotent.
type ojiRescanWorker struct {
	river.WorkerDefaults[ojiRescanArgs]
	logger *slog.Logger
}

// Work logs one sweep; the concrete re-enqueue lands with the retry slice.
func (w *ojiRescanWorker) Work(ctx context.Context, _ *river.Job[ojiRescanArgs]) error {
	w.logger.DebugContext(ctx, "oji: periodic rescan tick")
	return nil
}

// registerOJIWorkers adds the OJI workers to the shared worker set.
func registerOJIWorkers(workers *river.Workers, runner ojiSyncRunner, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	river.AddWorker(workers, &ojiSyncWorker{runner: runner, logger: logger})
	river.AddWorker(workers, &ojiExpireWorker{runner: runner, logger: logger})
	river.AddWorker(workers, &ojiRescanWorker{logger: logger})
}

// ojiPeriodicJobs returns the OJI periodic jobs (expiry every 10 min, rescan hourly).
func ojiPeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(
			river.PeriodicInterval(10*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) {
				return ojiExpireArgs{}, &river.InsertOpts{Queue: ojiSyncQueue}
			},
			&river.PeriodicJobOpts{ID: "oji-sync-expire"},
		),
		river.NewPeriodicJob(
			river.PeriodicInterval(time.Hour),
			func() (river.JobArgs, *river.InsertOpts) {
				return ojiRescanArgs{}, &river.InsertOpts{Queue: ojiSyncQueue}
			},
			&river.PeriodicJobOpts{ID: "oji-sync-rescan"},
		),
	}
}
