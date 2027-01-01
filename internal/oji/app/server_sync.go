package app

// 服务端抓取执行用例（W3c-08 / 《数据从哪里来》）。
//
// 一次作业的执行边界：
//  1. 读 job 行（**以行为准**，不信 River payload）→ CAS QUEUED→RUNNING；
//  2. 读绑定 + 同步态 → 选平台 fetcher → **在事务外**抓取（网络不占数据库事务/行锁）；
//  3. 同一个事务里：复核 binding_version → OJD ingest → 写 sync_states（checkpoint /
//     last_success_at / pending_full_sync=false）→ CAS 推进 job（SUCCEEDED）；
//  4. 失败（403/限流/解析/无 fetcher/换绑）只写 FAILED + 脱敏 error_code，旧数据与断点原样保留。
//
// 提交后清缓存：新架构没有 Redis、也没有进程内统计缓存（《部署与运维》），此处显式跳过；
// 若将来引入读缓存，应在 commit 之后用平台/用户键做精确失效，不要在事务内清。
//
// 幂等：ingest 由 OJD 的唯一键/upsert 保证；job 由 CAS 保证；重复投递只会在
// 「job 已非 QUEUED」时幂等空转（《数据从哪里来》 的至少一次语义）。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/oji/internal/domain"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
)

const (
	// SyncDueWindow is the scheduled-sync interval. 《数据从哪里来》 只规定「周期扫描」，
	// 没有给节奏；这里取 6 小时保守值（旧 v1 的每小时全量重爬在 500 人规模下过贵），
	// 已在 ISSUES 里建议由负责人定稿后再改。
	SyncDueWindow = 6 * time.Hour
	// SyncScanBatch bounds one scan round (每轮最多建 N 个 CRON 作业)。
	SyncScanBatch = 200
	// SyncRescanBatch bounds one compensation round.
	SyncRescanBatch = 100
)

// 管线哨兵错误：只在 use case 内部流转，最终都翻译成脱敏的 job 结果。
var (
	// ErrSyncStateMissing: 抓取期间绑定被解绑（sync_states 随绑定级联删除）。
	ErrSyncStateMissing = errors.New("oji: sync state disappeared during sync")
	// ErrBindingChangedDuringFetch: 抓取期间换绑（binding_version 变化）。
	ErrBindingChangedDuringFetch = errors.New("oji: binding changed during fetch")
)

// ServerSyncDeps are the collaborators the composition root injects.
type ServerSyncDeps struct {
	States   SyncStateStore
	Jobs     SyncJobStore
	Queue    QueuedJobSource
	Enqueuer SyncEnqueuer
	Ingest   OJDIngest
	Fetchers FetcherRegistry
	// Sources gates each round on upstream freshness (《数据从哪里来》): a stale source makes
	// the platform FAIL instead of silently recording a successful 0-row sync. nil keeps
	// the old behaviour (tests / platforms without a wired probe).
	Sources SourceHealthGate
	Tx      tx.Runner
	Clock   clock.Clock
	IDs     ids.Source
	Logger  *slog.Logger
}

// ServerSync executes the server-side fetch pipeline.
type ServerSync struct {
	d ServerSyncDeps
}

// NewServerSync builds the pipeline. Every dependency is required; a missing one
// fails loudly on first use instead of silently skipping work.
func NewServerSync(deps ServerSyncDeps) *ServerSync {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	return &ServerSync{d: deps}
}

// syncResult is the per-platform outcome (never an infrastructure error).
type syncResult struct {
	ok         bool
	code       string
	message    string
	fetched    int
	checkpoint string
	// Failure scheduling facts travel back to finish for the job-level log.
	permanent   bool
	nextRetryAt *time.Time
}

// syncOutcome aggregates the per-platform results of one job.
type syncOutcome struct {
	ok, failed  int
	fetched     int
	code        string
	message     string
	permanent   bool
	nextRetryAt *time.Time
}

// add folds one platform result into the job outcome.
func (o *syncOutcome) add(result syncResult) {
	o.fetched += result.fetched
	if result.ok {
		o.ok++
		return
	}
	o.failed++
	if o.code == "" {
		o.code, o.message = result.code, result.message
		o.permanent, o.nextRetryAt = result.permanent, result.nextRetryAt
	}
}

// firstFailure returns the job's sanitized error code/message.
func (o syncOutcome) firstFailure() (string, string) {
	if o.code == "" {
		return CodeFetchFailed, "同步失败，已保留旧数据。"
	}
	return o.code, o.message
}

// RunJob executes one QUEUED sync job (River worker body).
//
// Business failures are recorded on the job and return nil: a terminal job must not be
// retried, and River's retry would only rediscover the same terminal state. Only
// infrastructure errors bubble up so River retries truly transient database faults.
func (s *ServerSync) RunJob(ctx context.Context, jobID string) error {
	job, err := s.d.Jobs.GetByID(ctx, jobID)
	if errors.Is(err, ErrSyncJobNotFound) {
		s.d.Logger.WarnContext(ctx, "oji: sync job is gone", "job_id", jobID)
		return nil
	}
	if err != nil {
		return err
	}
	if job.Status != domain.JobQueued && job.Status != domain.JobRunning {
		// 终态（重复投递/已被清理）：幂等空转（《数据从哪里来》 的至少一次语义）。
		s.d.Logger.DebugContext(ctx, "oji: sync job is terminal", append(jobLogAttrs(job), "status", job.Status)...)
		return nil
	}
	if job.Status == domain.JobQueued {
		// CAS QUEUED→RUNNING。false = 另一个消费者已经抢先推进，交给它跑。
		started, err := s.d.Jobs.MarkRunning(ctx, job.ID)
		if err != nil {
			return fmt.Errorf("oji: start sync job %s: %w", job.ID, err)
		}
		if !started {
			return nil
		}
	}
	// 已经是 RUNNING 说明这是 River 对同一作业的重试（上一轮在写状态前后失败）：继续
	// 执行是安全的——抓取按同一个 checkpoint 重放，ingest 由唯一键幂等，状态写回都是绝对值。
	targets, err := s.targets(ctx, job)
	if err != nil {
		return err
	}
	var outcome syncOutcome
	for _, platform := range targets {
		result, runErr := s.runOne(ctx, job, platform)
		if runErr != nil {
			return runErr
		}
		outcome.add(result)
	}
	return s.finish(ctx, job, outcome)
}

// targets resolves the platforms one job must fetch: the row's platform, or every
// server-scrapable binding when platform is NULL (《数据长什么样》: NULL = 全部平台).
func (s *ServerSync) targets(ctx context.Context, job SyncJob) ([]string, error) {
	if job.Platform != nil {
		return []string{strings.ToUpper(strings.TrimSpace(*job.Platform))}, nil
	}
	accounts, err := s.d.States.ListAccounts(ctx, job.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if domain.ServerSyncEnabled(account.Platform) {
			out = append(out, account.Platform)
		}
	}
	return out, nil
}

// finish writes the job's terminal state after every target was attempted.
//
// A single-platform job is usually already SUCCEEDED by commitInTx (the CAS lives in
// the same transaction as the ingest, 《数据从哪里来》); the repeated CAS here is a no-op.
// A platform=NULL job can only be decided once every platform ran, so this is where
// its SUCCEEDED/FAILED is written.
func (s *ServerSync) finish(ctx context.Context, job SyncJob, outcome syncOutcome) error {
	if outcome.failed == 0 {
		if _, err := s.d.Jobs.MarkSucceeded(ctx, job.ID); err != nil {
			return fmt.Errorf("oji: finish sync job %s: %w", job.ID, err)
		}
		s.d.Logger.InfoContext(ctx, "oji: sync job succeeded", append(jobLogAttrs(job),
			"platforms", outcome.ok, "fetched", outcome.fetched)...)
		return nil
	}
	code, message := outcome.firstFailure()
	if _, err := s.d.Jobs.MarkFailed(ctx, job.ID, code, message); err != nil {
		return fmt.Errorf("oji: fail sync job %s: %w", job.ID, err)
	}
	attrs := append(jobLogAttrs(job),
		"ok", outcome.ok, "failed", outcome.failed, "error_code", code,
		"fetched", outcome.fetched, "permanent", outcome.permanent)
	if outcome.nextRetryAt != nil {
		attrs = append(attrs, "next_retry_at", logInstant(outcome.nextRetryAt))
	}
	s.d.Logger.WarnContext(ctx, "oji: sync job failed", attrs...)
	return nil
}

// jobLogAttrs carries the stable job identity for journal grep by job_id or
// user_id. A NULL platform means the merged all-platform job and logs as ALL.
func jobLogAttrs(job SyncJob) []any {
	platform := "ALL"
	if job.Platform != nil {
		platform = *job.Platform
	}
	return []any{"job_id", job.ID, "user_id", job.UserID, "platform", platform, "kind", job.Kind}
}
