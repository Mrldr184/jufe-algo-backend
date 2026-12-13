package worker

// Orphan asset GC loop (08 §2.13-4).
//
// Same shape as platform/session.RunCleanup: a blocking loop owned by cmd/server, no
// init() and no package-level state. River is not needed — the sweep is a single
// periodic statement batch, not a per-job pipeline.

import (
	"context"
	"log/slog"
	"time"

	"jufe-algo/internal/culture/app"
	"jufe-algo/internal/platform/clock"
)

// Policy defaults (overridable through CULTURE_ASSET_GC_* env vars).
const (
	// DefaultAssetGCInterval is how often the sweep runs (6~24h is plenty: the leak is
	// user-driven, not a hot loop).
	DefaultAssetGCInterval = 12 * time.Hour
	// DefaultAssetGCGrace protects a fresh upload: an asset that is not attached to an
	// article yet must not be collected while the author is still writing.
	DefaultAssetGCGrace = 24 * time.Hour
	// DefaultAssetGCBatch bounds one transaction / one file-removal wave.
	DefaultAssetGCBatch = app.AssetGCBatch
)

// AssetGCOptions configures the sweep.
type AssetGCOptions struct {
	// Interval between sweeps; the first one runs one interval after start.
	Interval time.Duration
	// Grace is the minimum age of an orphan before it may be collected.
	Grace time.Duration
	// Batch bounds one transaction (0 falls back to DefaultAssetGCBatch).
	Batch int
	// DryRun counts candidates and logs them without deleting anything.
	DryRun bool
	Logger *slog.Logger
	Clock  clock.Clock
}

// AssetGC is the periodic orphan-asset collector.
type AssetGC struct {
	service  *app.Service
	interval time.Duration
	grace    time.Duration
	batch    int
	dryRun   bool
	clock    clock.Clock
	logger   *slog.Logger
}

// NewAssetGC builds the collector; zero options fall back to the defaults.
func NewAssetGC(service *app.Service, options AssetGCOptions) *AssetGC {
	if options.Interval <= 0 {
		options.Interval = DefaultAssetGCInterval
	}
	if options.Grace < 0 {
		options.Grace = DefaultAssetGCGrace
	}
	if options.Batch <= 0 {
		options.Batch = DefaultAssetGCBatch
	}
	if options.Clock == nil {
		options.Clock = clock.System{}
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	return &AssetGC{service: service, interval: options.Interval, grace: options.Grace,
		batch: options.Batch, dryRun: options.DryRun, clock: options.Clock, logger: options.Logger}
}

// Run sweeps every Interval until ctx is cancelled. The first sweep happens one
// interval after start (a restart must not trigger an immediate collection burst).
func (g *AssetGC) Run(ctx context.Context) {
	g.logger.InfoContext(ctx, "culture: asset GC started",
		"interval", g.interval.String(), "grace", g.grace.String(),
		"batch", g.batch, "dry_run", g.dryRun)
	ticker := time.NewTicker(g.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			g.logger.Info("culture: asset GC stopped")
			return
		case <-ticker.C:
			g.Sweep(ctx)
		}
	}
}

// Sweep performs one pass and reports what happened. Errors are logged, never
// returned: a failed sweep must not kill the loop.
func (g *AssetGC) Sweep(ctx context.Context) app.AssetGCResult {
	cutoff := g.clock.Now().Add(-g.grace)
	result, err := g.service.PurgeOrphanAssets(ctx, cutoff, g.batch, g.dryRun)
	if err != nil {
		g.logger.WarnContext(ctx, "culture: asset GC sweep failed", "error", err)
		return result
	}
	if result.Candidates == 0 {
		g.logger.DebugContext(ctx, "culture: asset GC found nothing", "grace", g.grace.String())
		return result
	}
	g.logger.InfoContext(ctx, "culture: asset GC sweep finished",
		"dry_run", result.DryRun, "candidates", result.Candidates,
		"deleted", result.Deleted, "file_failures", result.FileFailures, "rounds", result.Rounds)
	return result
}
