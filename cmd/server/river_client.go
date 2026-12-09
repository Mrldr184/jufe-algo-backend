package main

// River client assembly (W1-B21, ADR-004).
//
// I-34: the schema must be set on BOTH rivermigrate.Config (river.go) and
// river.Config (this file). Omitting either silently falls back to the
// connection search_path (public) while still reporting success.
//
// 周期作业的注册口径（W3b/W3c）：
//   · 每个周期作业都由 periodicSpec 描述（id/schedule/queue/args），组装时先校验 ID
//     唯一：River 的 PeriodicJobBundle.AddMany 遇到重复 ID 会**panic**，在组合根把它降级
//     成一个可返回的错误，启动失败的根因更清楚；
//   · OJD 自己的周期作业（榜单 60s、成就每小时）由 internal/ojdata/worker 提供构造函数，
//     本文件只负责挂上队列/重试，不重复定义它的语义。

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"

	"jufe-algo/internal/ojdata"
	ojdataworker "jufe-algo/internal/ojdata/worker"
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
	// riverReportingQueue carries the OJD read-model jobs (ADR-004).
	riverReportingQueue = "reporting"
	// riverJobTimeout overrides River's 1-minute default. 服务端 OJ 抓取一次可能是
	// 几十页历史（CF 限流 1 req/2.2s），成就重算也要遍历全站用户；1 分钟会把它们
	// 正常杀掉。10 分钟仍远小于默认的 stuck-job 救援阈值（1h）。
	riverJobTimeout = 10 * time.Minute
	// riverRankingInterval is the W3b-03 snapshot cadence (07 §6: 60s refresh).
	riverRankingInterval = 60 * time.Second
)

// riverQueues is the per-domain queue set from ADR-004 / 00 §2.
//
// "export" and "content" are the W5 queues (export job execution, broadcast
// fan-out); the queue names live in w5_river.go so enqueue and worker registration
// cannot drift.
var riverQueues = map[string]river.QueueConfig{
	"oj":                {MaxWorkers: 4},
	exportQueue:         {MaxWorkers: 2},
	contentQueue:        {MaxWorkers: 2},
	riverReportingQueue: {MaxWorkers: 1},
	riverOpsQueue:       {MaxWorkers: 2},
}

// periodicSpec is one scheduled job description.
//
// Why not a bare *river.PeriodicJob: the ID/schedule live in unexported fields, so the
// composition root could neither validate uniqueness nor assert the cadence in a test.
type periodicSpec struct {
	id          string
	schedule    river.PeriodicSchedule
	queue       string
	maxAttempts int
	runOnStart  bool
	newArgs     func() river.JobArgs
}

// job renders the River periodic job.
func (s periodicSpec) job() *river.PeriodicJob {
	spec := s
	constructor := func() (river.JobArgs, *river.InsertOpts) {
		return spec.newArgs(), &river.InsertOpts{Queue: spec.queue, MaxAttempts: spec.maxAttempts}
	}
	return river.NewPeriodicJob(spec.schedule, constructor,
		&river.PeriodicJobOpts{ID: spec.id, RunOnStart: spec.runOnStart})
}

// buildPeriodicJobs renders specs and rejects duplicate/blank IDs.
func buildPeriodicJobs(specs []periodicSpec) ([]*river.PeriodicJob, error) {
	seen := make(map[string]bool, len(specs))
	jobs := make([]*river.PeriodicJob, 0, len(specs))
	for _, spec := range specs {
		if spec.id == "" {
			return nil, fmt.Errorf("river: periodic job without an id (queue %q)", spec.queue)
		}
		if seen[spec.id] {
			return nil, fmt.Errorf("river: duplicate periodic job id %q", spec.id)
		}
		if spec.schedule == nil || spec.newArgs == nil {
			return nil, fmt.Errorf("river: periodic job %q is incomplete", spec.id)
		}
		seen[spec.id] = true
		jobs = append(jobs, spec.job())
	}
	return jobs, nil
}

// hourlyAtMinute runs once per hour at MM:00 (legacy v1 contest-calendar cadence).
type hourlyAtMinute struct{ minute int }

// Next implements river.PeriodicSchedule.
func (s hourlyAtMinute) Next(current time.Time) time.Time {
	next := current.Truncate(time.Hour).Add(time.Duration(s.minute) * time.Minute)
	if !next.After(current) {
		next = next.Add(time.Hour)
	}
	return next
}

// everyNthHourAtMinute runs every N hours at MM:00 (legacy v1: LeetCode every 6h).
type everyNthHourAtMinute struct{ hours, minute int }

// Next implements river.PeriodicSchedule. Hour alignment uses the time's own location,
// which is the server's local zone — the same semantics the legacy cron had.
func (s everyNthHourAtMinute) Next(current time.Time) time.Time {
	base := current.Truncate(time.Hour).Add(time.Duration(s.minute) * time.Minute)
	for offset := 0; offset <= s.hours; offset++ {
		candidate := base.Add(time.Duration(offset) * time.Hour)
		if candidate.After(current) && candidate.Hour()%s.hours == 0 {
			return candidate
		}
	}
	return base.Add(time.Duration(s.hours) * time.Hour)
}

// newRiverWorkers assembles the worker registry: the W1 demo plus one registration
// per domain. AddWorker panics on a duplicate kind, so a copy-paste mistake fails the
// process at startup (and the unit test that builds the same set).
func newRiverWorkers(logger *slog.Logger, registrations ...func(*river.Workers)) *river.Workers {
	workers := river.NewWorkers()
	river.AddWorker(workers, &demoWorker{logger: logger})
	for _, register := range registrations {
		if register != nil {
			register(workers)
		}
	}
	return workers
}

// newRiverClient assembles the River client with the river schema, queues, hooks,
// workers and periodic jobs. hooks are River's global lifecycle hooks: the
// composition root passes the Prometheus job-metrics hook (metrics_wire.go).
func newRiverClient(pool *pgxpool.Pool, logger *slog.Logger, hooks []rivertype.Hook,
	extraWorkers func(*river.Workers), extraPeriodic []*river.PeriodicJob) (*river.Client[pgx.Tx], error) {
	workers := newRiverWorkers(logger, extraWorkers)
	periodic := append(periodicJobs(), extraPeriodic...)

	client, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{
		Schema:          riverSchema, // I-34 setting #2
		Logger:          logger,
		JobTimeout:      riverJobTimeout,
		SoftStopTimeout: riverSoftStopTimeout,
		Queues:          riverQueues,
		Hooks:           hooks,
		Workers:         workers,
		PeriodicJobs:    periodic,
	})
	if err != nil {
		return nil, fmt.Errorf("create river client: %w", err)
	}
	return client, nil
}

// periodicJobs is the W1 scheduling skeleton. Domain periodic jobs register through
// their own specs in serve.go (OJI: ojiPeriodicJobs; OJD: ojdPeriodicJobs).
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

// registerOJDWorkers adds OJD's read-model jobs (W3b-03 ranking / W3b-06 signals).
func registerOJDWorkers(workers *river.Workers, module *ojdata.Module) {
	if module == nil {
		return
	}
	if module.RankingWorker != nil {
		river.AddWorker(workers, module.RankingWorker)
	}
	if module.SignalsWorker != nil {
		river.AddWorker(workers, module.SignalsWorker)
	}
}

// ojdPeriodicJobs returns OJD's periodic jobs: the 60s ranking snapshot (07 §6) and
// the hourly achievement Signals recompute (SIGNALS-SPEC §4). Both carry RunOnStart
// so a fresh deployment fills the read model immediately.
func ojdPeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		ojdataworker.PeriodicJob(riverRankingInterval),
		ojdataworker.SignalsPeriodicJob(),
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
