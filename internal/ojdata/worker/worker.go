// Package worker hosts OJD River jobs.
package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"jufe-algo/internal/ojdata/app"
)

// RefreshRankingsArgs is the periodic ranking-snapshot job (no payload fields).
type RefreshRankingsArgs struct{}

// Kind implements river.JobArgs.
func (RefreshRankingsArgs) Kind() string { return "ojdata_refresh_rankings" }

// RankingWorker rebuilds every ranking snapshot (60s cadence, idempotent).
type RankingWorker struct {
	river.WorkerDefaults[RefreshRankingsArgs]
	service *app.RankingService
	logger  *slog.Logger
}

// NewRankingWorker builds the periodic ranking worker.
func NewRankingWorker(service *app.RankingService, logger *slog.Logger) *RankingWorker {
	if logger == nil {
		logger = slog.Default()
	}
	return &RankingWorker{service: service, logger: logger}
}

// Work rebuilds snapshots; a failure is retried by River and is safe to replay.
func (w *RankingWorker) Work(ctx context.Context, job *river.Job[RefreshRankingsArgs]) error {
	if err := w.service.RefreshAll(ctx); err != nil {
		w.logger.ErrorContext(ctx, "ojdata: ranking refresh failed", "job_id", job.ID, "error", err)
		return err
	}
	w.logger.InfoContext(ctx, "ojdata: ranking refresh done", "job_id", job.ID)
	return nil
}

// PeriodicJob returns the 60s snapshot-refresh periodic job (cmd/server wires it).
func PeriodicJob(duration time.Duration) *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(duration),
		func() (river.JobArgs, *river.InsertOpts) {
			return RefreshRankingsArgs{}, &river.InsertOpts{Queue: "reporting", MaxAttempts: 3}
		},
		&river.PeriodicJobOpts{ID: "ojdata-ranking-refresh", RunOnStart: true},
	)
}

// Contest backfill periodic job: materialize ojdata.contests / contest_participations
// from the platform calendar and the stored submissions (《数据从哪里来》「参赛记录来源」).
// RunOnStart gives a fresh deployment the first pass immediately; the job is
// idempotent (guarded inserts + guarded rank upsert), so replay is safe.

// BackfillContestsArgs is the periodic contest backfill job (no payload).
type BackfillContestsArgs struct{}

// Kind implements river.JobArgs.
func (BackfillContestsArgs) Kind() string { return "ojdata_contest_backfill" }

// ContestBackfillWorker runs the contest backfill use case.
type ContestBackfillWorker struct {
	river.WorkerDefaults[BackfillContestsArgs]
	service *app.ContestBackfillService
	logger  *slog.Logger
}

// NewContestBackfillWorker builds the contest backfill worker.
func NewContestBackfillWorker(service *app.ContestBackfillService, logger *slog.Logger) *ContestBackfillWorker {
	if logger == nil {
		logger = slog.Default()
	}
	return &ContestBackfillWorker{service: service, logger: logger}
}

// Work runs one backfill pass; River retries on failure.
func (w *ContestBackfillWorker) Work(ctx context.Context, job *river.Job[BackfillContestsArgs]) error {
	run, err := w.service.Run(ctx)
	if err != nil {
		w.logger.ErrorContext(ctx, "ojdata: contest backfill failed", "job_id", job.ID, "error", err)
		return err
	}
	w.logger.InfoContext(ctx, "ojdata: contest backfill done", "job_id", job.ID,
		"projected", run.Projected, "inferred", run.Inferred, "participations", run.Participations)
	return nil
}

// ContestBackfillPeriodicJob returns the hourly contest backfill job.
func ContestBackfillPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return BackfillContestsArgs{}, &river.InsertOpts{Queue: "reporting", MaxAttempts: 3}
		},
		&river.PeriodicJobOpts{ID: "ojdata-contest-backfill", RunOnStart: true},
	)
}

// Signals periodic job: recompute achievement Signals + site-wide distribution
// at a fixed cadence (SIGNALS-SPEC §4). RunOnStart gives the leader a first pass.

// RefreshSignalsArgs is the periodic Signals job (no payload).
type RefreshSignalsArgs struct{}

// Kind implements river.JobArgs.
func (RefreshSignalsArgs) Kind() string { return "ojdata_signals_refresh" }

// SignalsWorker runs the Signals read-model job.
type SignalsWorker struct {
	river.WorkerDefaults[RefreshSignalsArgs]
	service *app.SignalsService
	logger  *slog.Logger
}

// NewSignalsWorker builds the Signals worker.
func NewSignalsWorker(service *app.SignalsService, logger *slog.Logger) *SignalsWorker {
	if logger == nil {
		logger = slog.Default()
	}
	return &SignalsWorker{service: service, logger: logger}
}

// Work recomputes and publishes Signals; River retries on failure.
func (w *SignalsWorker) Work(ctx context.Context, job *river.Job[RefreshSignalsArgs]) error {
	run, err := w.service.Run(ctx)
	if err != nil {
		w.logger.ErrorContext(ctx, "ojdata: signals job failed", "job_id", job.ID, "error", err)
		return err
	}
	w.logger.InfoContext(ctx, "ojdata: signals job done", "job_id", job.ID,
		"users", run.Users, "unlocked", run.Unlocked)
	return nil
}

// SignalsPeriodicJob returns the hourly Signals periodic job.
func SignalsPeriodicJob() *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(time.Hour),
		func() (river.JobArgs, *river.InsertOpts) {
			return RefreshSignalsArgs{}, &river.InsertOpts{Queue: "reporting", MaxAttempts: 3}
		},
		&river.PeriodicJobOpts{ID: "ojdata-signals-refresh", RunOnStart: true},
	)
}
