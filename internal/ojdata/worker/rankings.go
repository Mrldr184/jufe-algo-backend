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
