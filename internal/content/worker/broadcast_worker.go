// Package worker holds CNT asynchronous jobs.
//
// It deliberately does not import River: cmd/server owns the River adapter and
// calls Run from the worker's Work method (《代码怎么组织》 single composition root).
package worker

import (
	"context"
	"fmt"
	"log/slog"

	contentapp "jufe-algo/internal/content/app"
)

// BroadcastFanOut executes one broadcast fan-out job: delivery rows for every
// user ACTIVE at execution time, in batches, idempotent on retry.
type BroadcastFanOut struct {
	svc    *contentapp.Service
	logger *slog.Logger
}

// NewBroadcastFanOut wires the runner around the CNT use-case facade.
func NewBroadcastFanOut(svc *contentapp.Service, logger *slog.Logger) *BroadcastFanOut {
	if logger == nil {
		logger = slog.Default()
	}
	return &BroadcastFanOut{svc: svc, logger: logger}
}

// Run fans out one broadcast id (River job payload). Safe to retry: delivery
// inserts are ON CONFLICT DO NOTHING.
func (w *BroadcastFanOut) Run(ctx context.Context, broadcastID string) error {
	if w.svc == nil {
		return fmt.Errorf("content: broadcast fan-out service is not configured")
	}
	if err := w.svc.FanOutBroadcast(ctx, broadcastID); err != nil {
		w.logger.WarnContext(ctx, "content: broadcast fan-out failed",
			"broadcast_id", broadcastID, "error", err)
		return err
	}
	return nil
}
