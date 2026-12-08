package worker

// Signals periodic job: recompute achievement Signals + site-wide distribution
// at a fixed cadence (SIGNALS-SPEC §4). RunOnStart gives the leader a first pass.

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"jufe-algo/internal/ojdata/app"
)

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
