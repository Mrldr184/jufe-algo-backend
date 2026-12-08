package main

// River client assembly (W1-B21, ADR-004).
//
// I-34: the schema must be set on BOTH rivermigrate.Config (river.go) and
// river.Config (this file). Omitting either silently falls back to the
// connection search_path (public) while still reporting success.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

const (
	// riverSoftStopTimeout bounds the wait for in-progress jobs during SIGTERM;
	// when it expires the client is hard-stopped with StopAndCancel (03 §1.7).
	riverSoftStopTimeout = 15 * time.Second
	// riverStopTimeout bounds one Stop call (soft or hard).
	riverStopTimeout = 15 * time.Second
	// riverDemoPeriodicInterval is the W1 placeholder cadence for the demo job.
	riverDemoPeriodicInterval = time.Minute
	// riverOpsQueue carries the W1 demo job (ADR-004 queue names).
	riverOpsQueue = "ops"
)

// riverQueues is the per-domain queue set from ADR-004 / 00 §2.
//
// "export" and "content" are the W5 queues (export job execution, broadcast
// fan-out); the queue names live in w5_river.go so enqueue and worker registration
// cannot drift.
var riverQueues = map[string]river.QueueConfig{
	"oj":          {MaxWorkers: 4},
	exportQueue:   {MaxWorkers: 2},
	contentQueue:  {MaxWorkers: 2},
	"reporting":   {MaxWorkers: 1},
	riverOpsQueue: {MaxWorkers: 2},
}

// newRiverClient assembles the River client with the river schema, queues,
// workers and periodic-job skeleton.
func newRiverClient(pool *pgxpool.Pool, logger *slog.Logger,
	extraWorkers func(*river.Workers), extraPeriodic []*river.PeriodicJob) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &demoWorker{logger: logger})
	// Domains register their workers/periodic jobs here instead of this file reaching
	// into their use cases (the command root owns assembly, domains own behaviour).
	if extraWorkers != nil {
		extraWorkers(workers)
	}
	periodic := periodicJobs()
	periodic = append(periodic, extraPeriodic...)

	client, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Schema:          riverSchema, // I-34 setting #2
		Logger:          logger,
		SoftStopTimeout: riverSoftStopTimeout,
		Queues:          riverQueues,
		Workers:         workers,
		PeriodicJobs:    periodic,
	})
	if err != nil {
		return nil, fmt.Errorf("create river client: %w", err)
	}
	return client, nil
}

// periodicJobs is the W1 scheduling skeleton. Real periodic jobs (OJ sync,
// contest calendar, ranking snapshots, cleanups) register here per wave.
func periodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(
			river.PeriodicInterval(riverDemoPeriodicInterval),
			func() (river.JobArgs, *river.InsertOpts) {
				return demoArgs{}, &river.InsertOpts{Queue: riverOpsQueue}
			},
			&river.PeriodicJobOpts{ID: "w1c-demo-periodic"},
		),
	}
}

// demoArgs is the W1 demo job proving queue wiring (W1-B21 acceptance).
type demoArgs struct{}

// Kind implements river.JobArgs.
func (demoArgs) Kind() string { return "w1c_demo" }

// demoWorker logs one line per demo job.
type demoWorker struct {
	river.WorkerDefaults[demoArgs]
	logger *slog.Logger
}

// Work runs the demo job.
func (w *demoWorker) Work(ctx context.Context, job *river.Job[demoArgs]) error {
	w.logger.InfoContext(ctx, "river: demo job ran", "job_id", job.ID, "queue", riverOpsQueue)
	return nil
}

// startRiver starts the client and returns an error instead of panicking.
func startRiver(ctx context.Context, client *river.Client[pgx.Tx], logger *slog.Logger) error {
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("start river client: %w", err)
	}
	logger.Info("serve: river started", "schema", riverSchema, "queues", len(riverQueues))
	return nil
}

// stopRiver performs the bounded River shutdown. A soft stop that exceeds
// riverStopTimeout falls back to StopAndCancel (03 §1.7).
func stopRiver(client *river.Client[pgx.Tx], logger *slog.Logger) error {
	if client == nil {
		return nil
	}
	logger.Info("serve: river stopping", "soft_timeout", riverStopTimeout.String())
	softCtx, cancelSoft := context.WithTimeout(context.Background(), riverStopTimeout)
	defer cancelSoft()
	if err := client.Stop(softCtx); err != nil {
		logger.Warn("serve: river soft stop failed; hard stopping", "error", err)
		hardCtx, cancelHard := context.WithTimeout(context.Background(), riverStopTimeout)
		defer cancelHard()
		if stopErr := client.StopAndCancel(hardCtx); stopErr != nil {
			return fmt.Errorf("river hard stop: %w", stopErr)
		}
		return nil
	}
	logger.Info("serve: river stopped")
	return nil
}
