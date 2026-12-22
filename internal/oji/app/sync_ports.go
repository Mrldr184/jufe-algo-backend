package app

// 同步作业端口（W3-A2）。领域只依赖这里的窄接口，绝不 import river 包
// （《测试怎么做》 G2：领域不得耦合基础设施；River 适配器写在 cmd/server）。

import (
	"context"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

// SyncJob is one oj.sync_jobs row.
type SyncJob struct {
	ID           string
	UserID       string
	Username     string // display projection resolved via IAM; not persisted here
	Name         string // display projection resolved via IAM; not persisted here
	Platform     *string
	Kind         string
	Status       string
	RiverJobID   *int64
	RequestedBy  *string
	ErrorCode    *string
	ErrorMessage *string
	CreatedAt    time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
}

// SyncJobEnvelope is what the enqueuer needs to insert a River job inside the
// caller's transaction. Keeping it a plain struct keeps the domain river-free.
type SyncJobEnvelope struct {
	JobID    string
	UserID   string
	Platform *string
	Kind     string
}

// SyncEnqueuer inserts one River job inside the ambient transaction and returns
// the river_job_id. Implementations MUST use the tx from ctx: 业务表写入与入队
// 必须同一事务（《数据从哪里来》），任一步失败都要整体回滚。
type SyncEnqueuer interface {
	InsertTx(ctx context.Context, envelope SyncJobEnvelope) (int64, error)
}

// SyncJobFilter is the admin keyset list filter (nil = no filter).
type SyncJobFilter struct {
	UserID          *string  // exact user UUID filter (legacy user_id or self scope)
	UserKeyword     *string  // trimmed name/username filter as requested (kept for links)
	UserIDs         []string // resolved candidates for UserKeyword; nil = no keyword filter
	Status          *string
	Kind            *string
	CursorCreatedAt *time.Time
	CursorID        *string
	Limit           int
}

// SyncJobPage is one keyset page. HasMore comes from the store's limit+1
// fetch, so the HTTP layer never has to guess from a full page.
type SyncJobPage struct {
	Items   []SyncJob
	HasMore bool
}

// SyncJobUserReader is IAM's cross-domain read port for sync-job identity
// enrichment and name/username filter resolution (implemented by *iamapp.Reader).
type SyncJobUserReader interface {
	GetUsersByIDs(ctx context.Context, ids []string) ([]iamapp.UserSummary, error)
	SearchUsers(ctx context.Context, keyword string, limit int) ([]iamapp.UserSummary, error)
}

// SyncJobCursor is the keyset position of the last returned row.
type SyncJobCursor struct {
	CreatedAt time.Time
	ID        string
}

// SyncJobStore is the oj.sync_jobs persistence port (tx-aware via ctx).
type SyncJobStore interface {
	// Insert returns (row, true) when this call created the active job.
	// (zero, false) means the partial unique index rejected a duplicate.
	Insert(ctx context.Context, job SyncJob) (SyncJob, bool, error)
	GetByID(ctx context.Context, id string) (SyncJob, error)
	GetActive(ctx context.Context, userID, kind string, platform *string) (SyncJob, error)
	// List returns at most filter.Limit+1 rows so the use case can detect a
	// next page without an extra COUNT query; it must not trim the extra row.
	List(ctx context.Context, filter SyncJobFilter) ([]SyncJob, error)
	MarkRunning(ctx context.Context, id string) (bool, error)
	MarkSucceeded(ctx context.Context, id string) (bool, error)
	MarkFailed(ctx context.Context, id, code, message string) (bool, error)
	SetRiverJobID(ctx context.Context, id string, riverJobID int64) error
	ExpireStale(ctx context.Context, threshold time.Duration) ([]SyncJob, error)
}

// 同步作业相关错误（problem+json；handler 直接交给错误编码器渲染）。
var (
	// ErrSyncJobNotFound: 作业不存在或不属于调用者（不泄漏存在性）。
	ErrSyncJobNotFound = problem.ErrNotFound("同步作业不存在。")
	// ErrSyncJobStateConflict: CAS 失败（已被推进/已终态）。
	ErrSyncJobStateConflict = problem.ErrConflict(problem.FailedPrecondition, "同步作业状态已变化，请刷新后重试。")
)
