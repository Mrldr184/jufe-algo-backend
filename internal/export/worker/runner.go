// Package worker holds the EXP River job bodies.
//
// It deliberately does not import River: cmd/server owns the River adapter and
// calls Run from the worker's Work method (《代码怎么组织》 single composition root).
package worker

import (
	"context"
	"fmt"
	"log/slog"
)

// Service is the narrow use-case surface these adapters need.
type Service interface {
	RunJob(ctx context.Context, jobID string) error
	CleanupExpired(ctx context.Context) (int, error)
}

// Runner executes one export job (River job payload = export_jobs.id).
type Runner struct {
	service Service
	logger  *slog.Logger
}

// NewRunner wires the export job runner.
func NewRunner(service Service, logger *slog.Logger) *Runner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{service: service, logger: logger}
}

// Run executes one job. A CAS loss is a normal no-op (another worker owns it).
func (r *Runner) Run(ctx context.Context, jobID string) error {
	if r.service == nil {
		return fmt.Errorf("export: worker service is not configured")
	}
	if err := r.service.RunJob(ctx, jobID); err != nil {
		r.logger.WarnContext(ctx, "export: worker job failed", "job_id", jobID, "error", err)
		return err
	}
	return nil
}

// Cleaner runs the periodic expired-job sweep (files 24h, rows 30 days).
type Cleaner struct {
	service Service
	logger  *slog.Logger
}

// NewCleaner wires the expired-job sweep.
func NewCleaner(service Service, logger *slog.Logger) *Cleaner {
	if logger == nil {
		logger = slog.Default()
	}
	return &Cleaner{service: service, logger: logger}
}

// Run performs one sweep: stale QUEUED/RUNNING reclaim (2h guard),
// expired artifacts (24h) and expired rows (30 days). Repeated runs are
// idempotent.
func (c *Cleaner) Run(ctx context.Context) error {
	if c.service == nil {
		return fmt.Errorf("export: cleanup service is not configured")
	}
	deleted, err := c.service.CleanupExpired(ctx)
	if err != nil {
		return err
	}
	if deleted > 0 {
		c.logger.InfoContext(ctx, "export: expired jobs cleaned", "deleted", deleted)
	}
	return nil
}
