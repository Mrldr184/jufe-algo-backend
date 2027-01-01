package app

// 同步作业用例（W3-A2 / 《数据从哪里来》）。
//
// 三条硬约束都在这里落地：
//   1. 业务行 + River 入队同一事务：调用方把 tx.Runner.WithTx 的事务 ctx 传给
//      store 与 enqueuer（两者都从 ctx 取 pgx.Tx）；入队失败则整个事务回滚，
//      业务表不留痕。
//   2. 并发创建不产生第二行：store.Insert 依赖部分唯一索引，冲突时返回
//      created=false 并回读现有活跃作业（幂等 202）。
//   3. 状态推进全部 CAS：MarkXxx 返回 false 表示没推进（重复/终态/被清理），
//      用例据此返回 409 而不是假装成功。

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
)

// DefaultExpireThreshold is how long a QUEUED/RUNNING job may sit before cleanup
// marks it EXPIRED (releasing the active unique key).
//
// 《数据从哪里来》 / 《接口怎么走》 定死「2h 未推进 expired」，《数据长什么样》 的过期清理列口径同此。这里
// 不能取更短的值：服务端抓取一次可能是几十页 CF 历史（含 2.2s 限流），30 分钟会把
// 仍在正常抓取的作业判死，进而释放唯一键、引入重复抓取。
const DefaultExpireThreshold = 2 * time.Hour

// SyncJobService owns the sync-job state machine.
type SyncJobService struct {
	store  SyncJobStore
	tx     tx.Runner
	enq    SyncEnqueuer
	users  SyncJobUserReader
	clock  clock.Clock
	ids    ids.Source
	logger *slog.Logger
}

// NewSyncJobService builds the service. enq may be nil in tests that only exercise
// the state machine (Create then returns an error — never silently skips enqueue).
// users may be nil in state-machine tests (no identity enrichment, and a user
// keyword fails explicitly); the HTTP adapter always wires IAM's reader.
func NewSyncJobService(store SyncJobStore, txRunner tx.Runner, enq SyncEnqueuer, users SyncJobUserReader,
	clk clock.Clock, ids ids.Source, logger *slog.Logger) *SyncJobService {
	if logger == nil {
		logger = slog.Default()
	}
	return &SyncJobService{store: store, tx: txRunner, enq: enq, users: users,
		clock: clk, ids: ids, logger: logger}
}

// CreateSyncJobInput is the validated create request (handler -> use case).
type CreateSyncJobInput struct {
	UserID   string
	Platform *string
	Kind     string
}

// CreateResult tells the handler whether a new job was queued or an active one reused.
type CreateResult struct {
	Job     SyncJob
	Created bool
}

// Create queues one sync job and enqueues its River task in the same transaction.
// A duplicate active job returns the existing row with Created=false; the HTTP layer
// maps that to the contract's 409 (the service keeps the row so workers/tests can
// assert single-row semantics without a second error type).
func (s *SyncJobService) Create(ctx context.Context, actor authz.Principal,
	input CreateSyncJobInput) (CreateResult, error) {
	kind, platform, err := normalizeCreateInput(actor, &input)
	if err != nil {
		return CreateResult{}, err
	}
	jobID, err := s.ids.New()
	if err != nil {
		return CreateResult{}, fmt.Errorf("oji: mint sync job id: %w", err)
	}

	var result CreateResult
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		created, ok, err := s.store.Insert(txCtx, SyncJob{
			ID: jobID.String(), UserID: input.UserID, Platform: platform, Kind: kind, RequestedBy: &actor.UserID,
		})
		if err != nil {
			return err
		}
		if !ok {
			active, err := s.store.GetActive(txCtx, input.UserID, kind, platform)
			if err != nil {
				return err
			}
			result = CreateResult{Job: active, Created: false}
			return nil
		}
		if s.enq == nil {
			return fmt.Errorf("oji: sync enqueuer not configured")
		}
		riverJobID, err := s.enq.InsertTx(txCtx, SyncJobEnvelope{
			JobID: created.ID, UserID: created.UserID, Platform: created.Platform, Kind: created.Kind,
		})
		if err != nil {
			// Returning an error rolls the business row back: 入队失败则业务表不留痕。
			return fmt.Errorf("oji: enqueue sync job: %w", err)
		}
		if err := s.store.SetRiverJobID(txCtx, created.ID, riverJobID); err != nil {
			return err
		}
		created.RiverJobID = &riverJobID
		result = CreateResult{Job: created, Created: true}
		return nil
	})
	if err != nil {
		return CreateResult{}, err
	}
	return s.enrichCreatedJob(ctx, result), nil
}

// Start advances QUEUED -> RUNNING. false means the CAS lost (already running/terminal).
func (s *SyncJobService) Start(ctx context.Context, jobID string) (SyncJob, error) {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if !domain.CanTransition(job.Status, domain.JobRunning) {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	advanced, err := s.store.MarkRunning(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if !advanced {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	return s.store.GetByID(ctx, jobID)
}

// Succeed advances RUNNING -> SUCCEEDED (idempotent for an already SUCCEEDED job).
func (s *SyncJobService) Succeed(ctx context.Context, jobID string) (SyncJob, error) {
	return s.advance(ctx, jobID, domain.JobSucceeded)
}

// Fail advances RUNNING -> FAILED with a sanitized error code/message.
func (s *SyncJobService) Fail(ctx context.Context, jobID, code, message string) (SyncJob, error) {
	if len(code) > 64 {
		code = code[:64]
	}
	if len(message) > 500 {
		message = message[:500]
	}
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if job.Status == domain.JobFailed {
		return job, nil // idempotent
	}
	if !domain.CanTransition(job.Status, domain.JobFailed) {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	advanced, err := s.store.MarkFailed(ctx, jobID, code, message)
	if err != nil {
		return SyncJob{}, err
	}
	if !advanced {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	return s.store.GetByID(ctx, jobID)
}

// advance implements the RUNNING -> SUCCEEDED/Failed transition family.
func (s *SyncJobService) advance(ctx context.Context, jobID, target string) (SyncJob, error) {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if job.Status == target {
		return job, nil // idempotent: duplicate consumer delivery
	}
	if !domain.CanTransition(job.Status, target) {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	advanced, err := s.store.MarkSucceeded(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if !advanced {
		return SyncJob{}, ErrSyncJobStateConflict
	}
	return s.store.GetByID(ctx, jobID)
}

// ExpireStale marks overdue QUEUED/RUNNING jobs EXPIRED so their active unique key
// is released. Safe to run repeatedly (periodic job): later runs find nothing.
func (s *SyncJobService) ExpireStale(ctx context.Context, threshold time.Duration) (int, error) {
	if threshold <= 0 {
		threshold = DefaultExpireThreshold
	}
	expired, err := s.store.ExpireStale(ctx, threshold)
	if err != nil {
		return 0, err
	}
	if len(expired) > 0 {
		s.logger.InfoContext(ctx, "oji: expired stale sync jobs", "count", len(expired))
	}
	return len(expired), nil
}

// Get loads one job, enforcing "admin sees all / user sees own".
func (s *SyncJobService) Get(ctx context.Context, actor authz.Principal, jobID string) (SyncJob, error) {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return SyncJob{}, err
	}
	if err := authorizeRead(actor, job); err != nil {
		return SyncJob{}, err
	}
	return s.enrichJob(ctx, job)
}

// List returns one keyset page. Students and assistants only ever see their own jobs;
// admins may filter any user (and see all when no filter is given); teachers have no OJ
// account and are rejected (《权限与可见性》 oj_account.bind/sync = ❌ TEACHER).
//
// A `user` keyword is resolved through IAM's read port to candidate user ids.
// Non-admins stay scoped to themselves: the keyword only narrows their own jobs,
// so it can never be used to probe whether another user exists.
func (s *SyncJobService) List(ctx context.Context, actor authz.Principal,
	filter SyncJobFilter) (SyncJobPage, error) {
	if err := authorizeSelfSync(actor); err != nil {
		return SyncJobPage{}, err
	}
	filter, err := prepareListFilter(actor, filter)
	if err != nil {
		return SyncJobPage{}, err
	}
	if filter.UserKeyword != nil {
		candidates, err := s.resolveUserKeyword(ctx, *filter.UserKeyword)
		if err != nil {
			return SyncJobPage{}, err
		}
		if actor.Role != authz.RoleAdmin {
			candidates = keepOnly(candidates, actor.UserID)
		}
		if len(candidates) == 0 {
			return SyncJobPage{Items: []SyncJob{}}, nil
		}
		filter.UserIDs = candidates
	}
	jobs, err := s.store.List(ctx, filter)
	if err != nil {
		return SyncJobPage{}, err
	}
	page := SyncJobPage{Items: jobs}
	if len(jobs) > filter.Limit {
		page.Items = jobs[:filter.Limit]
		page.HasMore = true
	}
	if err := s.enrichUsers(ctx, page.Items); err != nil {
		return SyncJobPage{}, err
	}
	return page, nil
}

// authorizeCreate enforces 《权限与可见性》: bind/sync is self-only for STUDENT/ASSISTANT,
// ADMIN additionally holds oj_account.manage_other, and TEACHER has no OJ account.
func authorizeCreate(actor authz.Principal, input CreateSyncJobInput) error {
	if actor.UserID == "" || actor.Role == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	if input.UserID == actor.UserID {
		return authorizeSelfSync(actor)
	}
	return authz.Authorize(actor, authz.OJAccountManageOther, authz.Attrs{})
}

// authorizeRead lets the owner read their job. Everyone else needs
// oj_account.manage_other (ADMIN only); TEACHER is always 403, while a non-owner
// student/assistant gets the same 404 as a missing row (no existence leak).
func authorizeRead(actor authz.Principal, job SyncJob) error {
	if actor.UserID == "" || actor.Role == "" {
		return problem.ErrUnauthenticated("请先登录。")
	}
	if job.UserID == actor.UserID {
		return authorizeSelfSync(actor)
	}
	manageErr := authz.Authorize(actor, authz.OJAccountManageOther, authz.Attrs{})
	if manageErr == nil {
		return nil
	}
	if actor.Role == authz.RoleTeacher {
		return manageErr
	}
	return ErrSyncJobNotFound
}

// authorizeSelfSync applies the matrix row for oj_account.bind/sync: STUDENT,
// ASSISTANT and ADMIN may operate on their own OJ account; TEACHER is denied.
func authorizeSelfSync(actor authz.Principal) error {
	return authz.Authorize(actor, authz.OJAccountBindSync, authz.Attrs{OwnerID: actor.UserID})
}
