package main

// W5 River assembly: queues, payloads, workers and enqueue adapters for CNT
// (broadcast fan-out) and EXP (export job + expired-artifact sweep), plus the
// idempotency-key pruner.
//
// The enqueue contract is the same as oji_river.go (08 §2.14 #3 / §2.15 #2): the
// adapter takes the ambient pgx.Tx from ctx and fails hard when there is none, so
// the business row and the River job always commit or roll back together. Opening a
// second transaction here would leave an orphan job on rollback (or a job for a row
// that never existed).
//
// Domains own behaviour; this file only adapts. It imports no domain-internal
// package: the workers consume narrow function-shaped ports satisfied by the
// module's worker types.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/tx"
)

const (
	// contentQueue carries the CNT broadcast fan-out (ADR-004 per-domain queues).
	contentQueue = "content"
	// exportQueue carries EXP job execution; it is also declared in riverQueues.
	exportQueue = "export"

	// Job kinds (snake_case, stable: they are persisted in river_job.kind).
	contentFanOutKind    = "content_broadcast_fanout"
	exportJobKind        = "export_job_run"
	exportCleanupKind    = "export_cleanup"
	idempotencyPruneKind = "idempotency_prune"

	// w5JobMaxAttempts is the retry budget for the at-least-once business jobs.
	// The workers are idempotent (delivery inserts and job CAS), so a retry after a
	// partial failure converges instead of duplicating work.
	w5JobMaxAttempts = 3

	// exportCleanupInterval and idempotencyPruneInterval are hourly housekeeping
	// (08 §2.15 #4: 24h artifacts; 00 §5.4: 24h idempotency window).
	exportCleanupInterval    = time.Hour
	idempotencyPruneInterval = time.Hour
)

// contentFanOutArgs carries one broadcast id into the CNT worker.
type contentFanOutArgs struct {
	BroadcastID string `json:"broadcast_id"`
}

// Kind implements river.JobArgs.
func (contentFanOutArgs) Kind() string { return contentFanOutKind }

// exportJobArgs carries one export.export_jobs id into the EXP worker.
type exportJobArgs struct {
	JobID string `json:"job_id"`
}

// Kind implements river.JobArgs.
func (exportJobArgs) Kind() string { return exportJobKind }

// exportCleanupArgs triggers one expired-artifact/job sweep.
type exportCleanupArgs struct{}

// Kind implements river.JobArgs.
func (exportCleanupArgs) Kind() string { return exportCleanupKind }

// idempotencyPruneArgs triggers one platform.idempotency_keys sweep.
type idempotencyPruneArgs struct{}

// Kind implements river.JobArgs.
func (idempotencyPruneArgs) Kind() string { return idempotencyPruneKind }

// fanOutRunner is CNT's worker body (implemented by *content/worker.BroadcastFanOut).
type fanOutRunner interface {
	Run(ctx context.Context, broadcastID string) error
}

// exportRunner is EXP's worker body (implemented by *export/worker.Runner).
type exportRunner interface {
	Run(ctx context.Context, jobID string) error
}

// exportCleaner is EXP's periodic sweep (implemented by *export/worker.Cleaner).
type exportCleaner interface {
	Run(ctx context.Context) error
}

// idempotencyPruner prunes expired attempts (implemented by *httpapi.IdempotencyStore).
type idempotencyPruner interface {
	DeleteExpired(ctx context.Context) (int64, error)
}

// w5Enqueuers holds the River-backed adapters the CNT/EXP modules are built with.
//
// They exist before the client because the modules own the workers the client
// needs; serve binds the client right after newRiverClient returns. Until then any
// enqueue fails loudly instead of opening its own transaction.
type w5Enqueuers struct {
	content *contentEnqueuer
	export  *exportEnqueuer
}

// newW5Enqueuers builds the unbound adapters.
func newW5Enqueuers() *w5Enqueuers {
	return &w5Enqueuers{content: &contentEnqueuer{}, export: &exportEnqueuer{}}
}

// bind attaches the River client once it is constructed.
func (e *w5Enqueuers) bind(client *river.Client[pgx.Tx]) {
	e.content.client = client
	e.export.client = client
}

// contentEnqueuer implements content/app.BroadcastEnqueuer.
type contentEnqueuer struct {
	client *river.Client[pgx.Tx]
}

// EnqueueBroadcast inserts the fan-out job inside the caller's transaction.
func (e *contentEnqueuer) EnqueueBroadcast(ctx context.Context, broadcastID uuid.UUID) error {
	ambient, ok := tx.FromContext(ctx)
	if !ok {
		// Hard failure: a missing transaction would split the write in two.
		return fmt.Errorf("content: enqueue requires an ambient transaction (08 §2.14 #3)")
	}
	if e.client == nil {
		return fmt.Errorf("content: river client is not configured")
	}
	if _, err := e.client.InsertTx(ctx, ambient, contentFanOutArgs{BroadcastID: broadcastID.String()},
		&river.InsertOpts{Queue: contentQueue, MaxAttempts: w5JobMaxAttempts}); err != nil {
		return fmt.Errorf("content: river insert broadcast fan-out: %w", err)
	}
	return nil
}

// exportEnqueuer implements export/app.Enqueuer.
type exportEnqueuer struct {
	client *river.Client[pgx.Tx]
}

// InsertTx inserts the export job inside the caller's transaction and returns the
// River job id the export job row records for troubleshooting.
func (e *exportEnqueuer) InsertTx(ctx context.Context, jobID uuid.UUID) (int64, error) {
	ambient, ok := tx.FromContext(ctx)
	if !ok {
		return 0, fmt.Errorf("export: enqueue requires an ambient transaction (08 §2.15 #2)")
	}
	if e.client == nil {
		return 0, fmt.Errorf("export: river client is not configured")
	}
	inserted, err := e.client.InsertTx(ctx, ambient, exportJobArgs{JobID: jobID.String()},
		&river.InsertOpts{Queue: exportQueue, MaxAttempts: w5JobMaxAttempts})
	if err != nil {
		return 0, fmt.Errorf("export: river insert export job: %w", err)
	}
	return inserted.Job.ID, nil
}

// contentFanOutWorker runs one broadcast fan-out (idempotent on retry).
type contentFanOutWorker struct {
	river.WorkerDefaults[contentFanOutArgs]
	runner fanOutRunner
	logger *slog.Logger
}

// Work implements river.Worker.
func (w *contentFanOutWorker) Work(ctx context.Context, job *river.Job[contentFanOutArgs]) error {
	if w.runner == nil {
		return fmt.Errorf("content: broadcast fan-out runner is not configured")
	}
	if err := w.runner.Run(ctx, job.Args.BroadcastID); err != nil {
		return fmt.Errorf("content: fan-out broadcast %s: %w", job.Args.BroadcastID, err)
	}
	return nil
}

// exportJobWorker executes one queued export job (CAS loss is a no-op).
type exportJobWorker struct {
	river.WorkerDefaults[exportJobArgs]
	runner exportRunner
	logger *slog.Logger
}

// Work implements river.Worker.
func (w *exportJobWorker) Work(ctx context.Context, job *river.Job[exportJobArgs]) error {
	if w.runner == nil {
		return fmt.Errorf("export: job runner is not configured")
	}
	if err := w.runner.Run(ctx, job.Args.JobID); err != nil {
		return fmt.Errorf("export: run job %s: %w", job.Args.JobID, err)
	}
	return nil
}

// exportCleanupWorker runs the hourly EXP housekeeping sweep: reclaim stale
// QUEUED/RUNNING jobs as FAILED/TIMEOUT (W5-R10c), then delete expired artifacts
// and, 30 days later, the job rows. One job so a stuck job is reclaimed on the
// same cadence as the files it would have produced.
type exportCleanupWorker struct {
	river.WorkerDefaults[exportCleanupArgs]
	cleaner exportCleaner
	logger  *slog.Logger
}

// Work implements river.Worker.
func (w *exportCleanupWorker) Work(ctx context.Context, _ *river.Job[exportCleanupArgs]) error {
	if w.cleaner == nil {
		return nil
	}
	if err := w.cleaner.Run(ctx); err != nil {
		return fmt.Errorf("export: cleanup expired jobs: %w", err)
	}
	return nil
}

// idempotencyPruneWorker prunes idempotency keys past the 24h window.
type idempotencyPruneWorker struct {
	river.WorkerDefaults[idempotencyPruneArgs]
	pruner idempotencyPruner
	logger *slog.Logger
}

// Work implements river.Worker.
func (w *idempotencyPruneWorker) Work(ctx context.Context, _ *river.Job[idempotencyPruneArgs]) error {
	if w.pruner == nil {
		return nil
	}
	deleted, err := w.pruner.DeleteExpired(ctx)
	if err != nil {
		return fmt.Errorf("idempotency: delete expired keys: %w", err)
	}
	if deleted > 0 {
		w.logger.InfoContext(ctx, "idempotency: expired keys pruned", "deleted", deleted)
	}
	return nil
}

// w5WorkerSet is the W5 slice of the River worker registry.
type w5WorkerSet struct {
	fanOut        fanOutRunner
	exportRunner  exportRunner
	exportCleaner exportCleaner
	pruner        idempotencyPruner
	logger        *slog.Logger
}

// registerW5Workers adds the CNT/EXP/housekeeping workers to the shared set.
func registerW5Workers(workers *river.Workers, set w5WorkerSet) {
	logger := set.logger
	if logger == nil {
		logger = slog.Default()
	}
	river.AddWorker(workers, &contentFanOutWorker{runner: set.fanOut, logger: logger})
	river.AddWorker(workers, &exportJobWorker{runner: set.exportRunner, logger: logger})
	river.AddWorker(workers, &exportCleanupWorker{cleaner: set.exportCleaner, logger: logger})
	river.AddWorker(workers, &idempotencyPruneWorker{pruner: set.pruner, logger: logger})
}

// w5PeriodicJobs returns the hourly housekeeping jobs.
func w5PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(
			river.PeriodicInterval(exportCleanupInterval),
			func() (river.JobArgs, *river.InsertOpts) {
				return exportCleanupArgs{}, &river.InsertOpts{Queue: exportQueue}
			},
			&river.PeriodicJobOpts{ID: "export-cleanup"},
		),
		river.NewPeriodicJob(
			river.PeriodicInterval(idempotencyPruneInterval),
			func() (river.JobArgs, *river.InsertOpts) {
				return idempotencyPruneArgs{}, &river.InsertOpts{Queue: riverOpsQueue}
			},
			&river.PeriodicJobOpts{ID: "idempotency-prune"},
		),
	}
}

// startRiverWithDomains assembles the River client from every domain's workers and
// periodic jobs, binds the enqueue adapters and starts the client.
//
// Periodic jobs wired here (2026-12 现状):
//   - OJI: 过期清理 10min、到期扫描 1h、补投 1h、赛历 CF/AT 每小时第 20 分、力扣 6h 第 25 分；
//   - OJD: 榜单快照 60s（W3b-03）、成就 Signals 每小时（W3b-06）；
//   - W5: 导出卡死回收 + ZIP 清理 1h（同一作业，见 exportCleanupWorker）、幂等键清理 1h。
func startRiverWithDomains(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger,
	metricSet *metrics.Metrics, modules *domainModules,
	idempotency *httpapi.IdempotencyStore, startupFetch bool) (*river.Client[pgx.Tx], error) {
	ojiPeriodic, err := ojiPeriodicJobs(startupFetch)
	if err != nil {
		return nil, err
	}
	periodic := append(ojiPeriodic, ojdPeriodicJobs()...)
	periodic = append(periodic, w5PeriodicJobs()...)
	client, err := newRiverClient(pool, logger, riverMetricsHooks(metricSet), func(workers *river.Workers) {
		registerOJIWorkers(workers, modules.ojiRun, logger)
		registerOJDWorkers(workers, modules.ojdata)
		registerW5Workers(workers, w5WorkerSet{
			fanOut: modules.content.FanOut, exportRunner: modules.export.Runner,
			exportCleaner: modules.export.Cleanup, pruner: idempotency, logger: logger,
		})
	}, periodic)
	if err != nil {
		return nil, err
	}
	modules.enqueuer.bind(client)
	modules.enqueuers.bind(client)
	if err := startRiver(ctx, client, logger); err != nil {
		return nil, err
	}
	return client, nil
}
