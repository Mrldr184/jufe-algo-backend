package main

// Prometheus wiring for the River and pgxpool sources (06 W1-B03, 《部署与运维》).
//
// The metric set itself lives in internal/platform/metrics; this file is the only
// place that knows how to feed it from the runtime:
//
//   - River jobs: the official global lifecycle hook river.Config.Hooks ->
//     rivertype.HookWorkEnd (river@v0.45 rivertype/river_type.go:448, invoked by
//     internal/jobexecutor/job_executor.go:251-259). River calls it once per
//     worked job, so no second queue and no extra goroutine are needed.
//   - River queue depth: count of river_job rows in state 'available'. River's own
//     river_queue table has no depth column (riverdriver/riverpgxv5 dbsqlc
//     river_queue.sql:1-7), so the pending-job count is the authoritative depth.
//   - DB pool: pgxpool.Stat(), mapped onto metrics.DBPoolStats.
//
// The sampler itself (SampleInterval) runs on the serve lifecycle and stops when
// serve's signal context is cancelled (《代码怎么组织》).

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"jufe-algo/internal/platform/metrics"
)

// Bounded state label values for jufe_river_jobs_total.
const (
	riverJobStateCompleted = "completed"
	riverJobStateFailed    = "failed"
)

// riverJobMetricsHook records every worked River job into Prometheus. It
// implements rivertype.HookWorkEnd and is installed globally through
// river.Config.Hooks, so every queue and every worker is covered without touching
// individual workers.
type riverJobMetricsHook struct {
	river.HookDefaults
	metrics *metrics.Metrics
}

// newRiverJobMetricsHook builds the hook for one metric set.
func newRiverJobMetricsHook(metricSet *metrics.Metrics) *riverJobMetricsHook {
	return &riverJobMetricsHook{metrics: metricSet}
}

// WorkEnd implements rivertype.HookWorkEnd. The hook must return err unchanged:
// River treats a returned error as the job's work result, and metrics must never
// change job outcomes.
//
// WorkEnd receives the row as it was locked for work; state/attempt updates happen
// after the hook (rivertype river_type.go:469-472), so the state label is derived
// from the work result itself: nil -> completed, any error -> failed.
func (h *riverJobMetricsHook) WorkEnd(_ context.Context, job *rivertype.JobRow, err error) error {
	if h == nil || h.metrics == nil || job == nil {
		return err
	}
	h.metrics.ObserveRiverJob(job.Queue, job.Kind, riverJobState(err))
	return err
}

// riverMetricsHooks returns the global River hooks for the metric set; a nil
// metric set (tests that do not exercise metrics) yields no hooks.
func riverMetricsHooks(metricSet *metrics.Metrics) []rivertype.Hook {
	if metricSet == nil {
		return nil
	}
	return []rivertype.Hook{newRiverJobMetricsHook(metricSet)}
}

// riverJobState maps a work result to the bounded state label.
func riverJobState(err error) string {
	if err == nil {
		return riverJobStateCompleted
	}
	return riverJobStateFailed
}

// startMetricsSampler runs the pgxpool/River sampler for the serve lifetime. It is
// called once, after the metrics registry and the pool exist.
func startMetricsSampler(ctx context.Context, pool *pgxpool.Pool, metricSet *metrics.Metrics,
	logger *slog.Logger) {
	go metricSet.RunSampler(ctx, metrics.SampleInterval, logger, metrics.SampleSources{
		DBPool: func() metrics.DBPoolStats { return dbPoolStats(pool.Stat()) },
		RiverQueueDepth: func(ctx context.Context) (map[string]float64, error) {
			return riverQueueDepths(ctx, pool)
		},
	})
}

// pgxPoolStat is the read-only subset of *pgxpool.Stat the sampler reads. The
// interface exists so dbPoolStats is testable with a fake snapshot (no live PG).
type pgxPoolStat interface {
	MaxConns() int32
	TotalConns() int32
	IdleConns() int32
	AcquiredConns() int32
	ConstructingConns() int32
	AcquireCount() int64
	CanceledAcquireCount() int64
	NewConnsCount() int64
	EmptyAcquireCount() int64
	AcquireDuration() time.Duration
	EmptyAcquireWaitTime() time.Duration
}

// dbPoolStats maps a pgxpool snapshot onto the metrics package's neutral struct.
func dbPoolStats(stat pgxPoolStat) metrics.DBPoolStats {
	if stat == nil {
		return metrics.DBPoolStats{}
	}
	return metrics.DBPoolStats{
		MaxConns:             stat.MaxConns(),
		TotalConns:           stat.TotalConns(),
		IdleConns:            stat.IdleConns(),
		AcquiredConns:        stat.AcquiredConns(),
		ConstructingConns:    stat.ConstructingConns(),
		AcquireCount:         stat.AcquireCount(),
		CanceledAcquireCount: stat.CanceledAcquireCount(),
		NewConnsCount:        stat.NewConnsCount(),
		EmptyAcquireCount:    stat.EmptyAcquireCount(),
		AcquireDuration:      stat.AcquireDuration(),
		EmptyAcquireWait:     stat.EmptyAcquireWaitTime(),
	}
}

// riverQueueDepths samples the pending (state='available') job count per queue.
func riverQueueDepths(ctx context.Context, pool *pgxpool.Pool) (map[string]float64, error) {
	query := `SELECT queue, count(*) FROM ` +
		pgx.Identifier{riverSchema, "river_job"}.Sanitize() +
		` WHERE state = $1 GROUP BY queue`
	rows, err := pool.Query(ctx, query, rivertype.JobStateAvailable)
	if err != nil {
		return nil, fmt.Errorf("sample river queue depth: %w", err)
	}
	defer rows.Close()

	sampled := make(map[string]int64)
	for rows.Next() {
		var queue string
		var pending int64
		if err := rows.Scan(&queue, &pending); err != nil {
			return nil, fmt.Errorf("scan river queue depth: %w", err)
		}
		sampled[queue] = pending
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate river queue depth: %w", err)
	}
	return mergeQueueDepths(sampled, riverQueues), nil
}

// mergeQueueDepths zero-fills every configured queue (a drained queue must fall
// back to 0 instead of keeping its last non-zero gauge) and keeps unknown queues,
// because a job inserted with River's default queue still has real depth.
func mergeQueueDepths(sampled map[string]int64, configured map[string]river.QueueConfig) map[string]float64 {
	depths := make(map[string]float64, len(sampled)+len(configured))
	for queue := range configured {
		depths[queue] = 0
	}
	for queue, pending := range sampled {
		depths[queue] = float64(pending)
	}
	return depths
}
