package session

import (
	"context"
	"log/slog"
	"time"
)

// CleanupInterval is the 《数据长什么样》 requirement (每分钟清理 expiry < now() 的行).
const CleanupInterval = time.Minute

// RunCleanup deletes expired sessions until ctx is cancelled.
//
// It is a blocking loop owned by cmd/server (no init()/global goroutine, 《代码怎么组织》 #7).
// A failed sweep is logged and retried on the next tick; it never stops the loop.
func RunCleanup(ctx context.Context, store *Store, interval time.Duration, logger *slog.Logger) {
	if interval <= 0 {
		interval = CleanupInterval
	}
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep(ctx, store, logger)
		}
	}
}

// sweep performs one cleanup pass (also reachable from tests).
func sweep(ctx context.Context, store *Store, logger *slog.Logger) {
	deleted, err := store.DeleteExpired(ctx)
	if err != nil {
		logger.WarnContext(ctx, "session cleanup failed", "error", err)
		return
	}
	if deleted > 0 {
		logger.DebugContext(ctx, "session cleanup", "deleted", deleted)
	}
}
