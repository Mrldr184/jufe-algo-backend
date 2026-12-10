package worker

// Contest backfill periodic job: materialize ojdata.contests / contest_participations
// from the platform calendar and the stored submissions (08 §2.16「参赛记录来源」).
// RunOnStart gives a fresh deployment the first pass immediately; the job is
// idempotent (guarded inserts + guarded rank upsert), so replay is safe.

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"jufe-algo/internal/ojdata/app"
)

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
