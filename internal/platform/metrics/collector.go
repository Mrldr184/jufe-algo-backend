// Package metrics (continued): the periodic sampler for the pull-based sources.
//
// HTTP metrics are pushed from the request path, but pgxpool counters and River
// queue depth only exist as snapshots. serve samples both every SampleInterval
// for its whole lifetime (《代码怎么组织》 shutdown order: the sampler dies with the
// signal context before the pool closes).
package metrics

import (
	"context"
	"log/slog"
	"time"
)

// SampleInterval is the production cadence of the pgxpool/River sampler.
const SampleInterval = 15 * time.Second

// SampleSources are the read-only snapshots the sampler publishes. Functions (not
// interfaces) keep the composition root free to wire live sources while tests
// inject deterministic fakes; a nil function is skipped (no panic, no series).
type SampleSources struct {
	// DBPool returns one pgxpool.Stat snapshot for the connection-pool metrics.
	DBPool func() DBPoolStats
	// RiverQueueDepth returns the pending job count per queue for one sample.
	RiverQueueDepth func(ctx context.Context) (map[string]float64, error)
}

// RunSampler publishes both sources every interval until ctx is cancelled.
//
// The first sample runs immediately so /metrics is populated as soon as serve is
// up; later samples share one ticker. Pool acquisition counters are derived from
// consecutive snapshots (pgxpool exposes monotonic totals only), and the sampled
// state is carried across ticks in prev. The method blocks: callers start it in
// exactly one goroutine (serve) and close it by cancelling ctx.
func (m *Metrics) RunSampler(ctx context.Context, interval time.Duration, logger *slog.Logger,
	sources SampleSources) {
	if interval <= 0 {
		interval = SampleInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	prev := DBPoolStats{}
	sample := func() {
		if sources.DBPool != nil {
			cur := sources.DBPool()
			m.ObserveDBPool(prev, cur)
			prev = cur
		}
		m.sampleRiverQueueDepth(ctx, logger, sources.RiverQueueDepth)
	}

	sample()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sample()
		}
	}
}

// sampleRiverQueueDepth publishes one queue-depth snapshot. A failing query is
// logged and retried on the next tick instead of killing the sampler: a transient
// database error must not freeze the pool metrics too.
func (m *Metrics) sampleRiverQueueDepth(ctx context.Context, logger *slog.Logger,
	riverQueueDepth func(ctx context.Context) (map[string]float64, error)) {
	if riverQueueDepth == nil {
		return
	}
	depths, err := riverQueueDepth(ctx)
	if err != nil {
		// Shutdown cancels ctx; a context error here is expected, not worth a warning.
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "metrics: river queue depth sample failed", "error", err)
		}
		return
	}
	for queue, depth := range depths {
		m.SetRiverQueueDepth(queue, depth)
	}
}
