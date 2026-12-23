package app

// 插件同步会话的窄端口与数据结构（W3d 切片 B）。
//
// 跨域写入只经 PageIngest：契约要求调用方已在 ambient tx，且实现只写
// ojdata.submissions 一张事实表；三数由视图现算，不得写任何汇总/排行表。

import (
	"context"
	"errors"
	"time"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// 插件同步相关错误（problem+json；handler 直接交给错误编码器）。
var (
	ErrPluginSyncAuthorizationInvalid = problem.ErrUnauthenticated("插件凭据无效或已撤销。")
	ErrPluginSyncSessionInvalid       = problem.ErrUnauthenticated("同步会话凭据无效或已过期。")
	ErrPluginSyncSessionNotFound      = problem.ErrNotFound("同步会话不存在。")
	ErrPluginSyncSessionBusy          = problem.New("SYNC_SESSION_BUSY", "已有同步在进行，请稍后再试。").WithStatus(409)
	ErrPluginSyncRestartExceeded      = problem.New("SYNC_RESTART_EXCEEDED", "页面变化过于频繁，请稍后重试。").WithStatus(409)
	ErrPluginSyncLimitExceeded        = problem.New("SYNC_LIMIT_EXCEEDED", "同步数据量超过上限，会话已终止。").WithStatus(422)
	ErrPluginSyncPageOrder            = problem.New("SYNC_PAGE_ORDER", "同步页顺序无效。").WithStatus(422)
	ErrPluginSyncPageInvalid          = problem.New("SYNC_PAGE_INVALID", "同步页参数无效。").WithStatus(422)
	ErrPluginSyncDigestMismatch       = problem.New("SYNC_DIGEST_MISMATCH", "同步页摘要校验失败。").WithStatus(422)
	ErrPluginSyncStateConflict        = problem.New("SYNC_STATE_CONFLICT", "同步会话状态已变化，请刷新后重试。").WithStatus(409)
)

// 可选查询的哨兵错误（不是对外 problem；调用方据此走无记录分支）。
var (
	ErrPluginSyncPageReceiptNotFound = errors.New("plugin sync page receipt not found")
	ErrPluginSyncRunNotFound         = errors.New("plugin sync run not found")
	// ErrPluginSyncSessionNotActive is internal to the store port: guarded token
	// rotation matched no row because the session is no longer ACTIVE/unexpired.
	ErrPluginSyncSessionNotActive = errors.New("plugin sync session is not active")
)

// PluginSyncSession is one oj.plugin_sync_sessions row (token hash only).
type PluginSyncSession struct {
	ID              string
	AuthorizationID string
	UserID          string
	Platform        string
	TokenHash       *string
	RequestIDHash   string
	Generation      int
	Status          string
	ExpectedPage    int
	PerPage         int
	RemoteCount     int64
	Checkpoint      string
	ExpiresAt       time.Time
	LastProgressAt  *time.Time
	CreatedAt       time.Time
}

// PluginSyncRun is one oj.plugin_sync_runs row (audit).
type PluginSyncRun struct {
	ID               string
	AuthorizationID  string
	UserID           string
	Platform         string
	Status           string
	ClientVersion    *string
	RemoteCount      int64
	FetchedCount     int64
	CompletionReason *string
	StartedAt        time.Time
	FinishedAt       *time.Time
}

// PluginSyncPageReceipt is one oj.plugin_sync_pages row.
type PluginSyncPageReceipt struct {
	RunID        string
	Restart      int
	Page         int
	Digest       string
	RecordsCount int
	ReceivedAt   time.Time
}

// PluginSyncCounts is the cumulative page/record volume of one run.
type PluginSyncCounts struct {
	Pages   int64
	Records int64
}

// PluginSyncRecord is one plugin-reported submission; optional fields do not join the digest.
type PluginSyncRecord struct {
	ExternalSubmitID string
	ProblemKey       string
	ProblemName      string
	Verdict          string
	Language         string
	ContestID        string
	SubmittedAt      time.Time
	Solved           bool
}

// PluginSyncPageIngestInput is the cross-domain ingest payload for one page.
type PluginSyncPageIngestInput struct {
	UserID   string
	Platform string
	Records  []PluginSyncRecord
	// LanguageBackfillUntil is the exclusive deadline for correcting the language
	// of existing LUOGU submissions during this page ingest (zero = disabled).
	LanguageBackfillUntil time.Time
}

// PluginSyncPageIngestResult reports newly inserted rows only (ON CONFLICT misses excluded).
type PluginSyncPageIngestResult struct {
	Accepted int
}

// PluginSyncAuthLookup resolves a device token and records its last use.
type PluginSyncAuthLookup interface {
	ByTokenHash(ctx context.Context, tokenHash string) (PluginAuthorization, error)
	GetByID(ctx context.Context, id string) (PluginAuthorization, error)
	Touch(ctx context.Context, id string) error
}

// PluginSyncPageIngest is the only cross-domain write port (ojdata submissions).
type PluginSyncPageIngest interface {
	IngestPluginPage(ctx context.Context, in PluginSyncPageIngestInput) (PluginSyncPageIngestResult, error)
}

// WithLanguageBackfillUntil decorates the page-ingest port so every submitted page
// carries the configured backfill deadline (zero keeps history backfill disabled).
func WithLanguageBackfillUntil(next PluginSyncPageIngest, until time.Time) PluginSyncPageIngest {
	if next == nil {
		return nil
	}
	return languageBackfillPageIngest{next: next, until: until}
}

type languageBackfillPageIngest struct {
	next  PluginSyncPageIngest
	until time.Time
}

func (i languageBackfillPageIngest) IngestPluginPage(ctx context.Context,
	in PluginSyncPageIngestInput) (PluginSyncPageIngestResult, error) {
	in.LanguageBackfillUntil = i.until
	return i.next.IngestPluginPage(ctx, in)
}

// PluginSyncStore is the OJI persistence port for sessions/runs/pages (tx-aware via ctx).
type PluginSyncStore interface {
	// LockSlot takes the transaction-scoped advisory lock of one (user, platform) slot;
	// page submission and unbind/revoke share the same key so they serialise.
	LockSlot(ctx context.Context, userID, platform string) error
	InsertSession(ctx context.Context, in PluginSyncSession) (PluginSyncSession, bool, error)
	GetSessionByID(ctx context.Context, id string) (PluginSyncSession, error)
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (PluginSyncSession, error)
	GetSessionByAuthorizationAndRequestIDHash(ctx context.Context, authorizationID, requestIDHash string) (PluginSyncSession, error)
	GetActiveSession(ctx context.Context, authorizationID, platform string) (PluginSyncSession, error)
	UpdateSessionToken(ctx context.Context, id, tokenHash string, expiresAt time.Time) (PluginSyncSession, error)
	UpdateSessionProgress(ctx context.Context, in PluginSyncSessionProgress) (PluginSyncSession, bool, error)
	FinishSession(ctx context.Context, id, status string) (PluginSyncSession, bool, error)
	// ExpireSessions terminates ACTIVE sessions whose TTL passed at now.
	ExpireSessions(ctx context.Context, now time.Time) ([]PluginSyncSession, error)

	InsertRun(ctx context.Context, in PluginSyncRun) (PluginSyncRun, bool, error)
	GetRunByID(ctx context.Context, id string) (PluginSyncRun, error)
	UpdateRunProgress(ctx context.Context, in PluginSyncRunProgress) (PluginSyncRun, bool, error)
	FinishRun(ctx context.Context, in PluginSyncRunFinish) (PluginSyncRun, bool, error)
	// ListExpiredSessionRuns returns RUNNING audit rows whose session expired or was
	// terminated (bounded page). Selection is state-based so a partial sweep self-heals.
	ListExpiredSessionRuns(ctx context.Context, now time.Time, limit int) ([]PluginSyncRun, error)

	InsertPageReceipt(ctx context.Context, in PluginSyncPageReceipt) (bool, error)
	GetPageReceipt(ctx context.Context, runID string, restart, page int) (PluginSyncPageReceipt, error)
	MaxPageRestart(ctx context.Context, runID string) (int, error)
	CountPagesAndRecords(ctx context.Context, runID string) (PluginSyncCounts, error)

	// BindingVersion returns the current platform_accounts.binding_version; found=false
	// when the user has no binding yet (caller falls back to generation 1).
	BindingVersion(ctx context.Context, userID, platform string) (int, bool, error)
}

// PluginSyncSessionProgress is the progress CAS payload.
type PluginSyncSessionProgress struct {
	ID           string
	ExpectedPage int
	Checkpoint   string
	Status       string
}

// PluginSyncRunProgress is the running-run progress payload.
type PluginSyncRunProgress struct {
	ID               string
	FetchedCount     int64
	RemoteCount      int64
	CompletionReason *string
}

// PluginSyncRunFinish is the terminal-run CAS payload.
type PluginSyncRunFinish struct {
	ID               string
	Status           string
	RemoteCount      int64
	FetchedCount     int64
	CompletionReason *string
}

// CreatePluginSyncSessionInput is the start request after header parsing.
type CreatePluginSyncSessionInput struct {
	Token       string
	Platform    string
	RequestID   string
	PerPage     int
	RemoteCount int64
}

// PluginSyncSessionGrant is the 201/200 response (token plaintext only here).
type PluginSyncSessionGrant struct {
	Session PluginSyncSession
	Token   string
	Created bool
	Limits  domain.SyncLimits
	// PageDelaySeconds is the contract's suggested inter-page delay (whole seconds).
	PageDelaySeconds int
}

// SubmitPluginSyncPageInput is one page submission.
type SubmitPluginSyncPageInput struct {
	SessionID  string
	Token      string
	Page       int
	Records    []PluginSyncRecord
	Digest     string
	HasNext    bool
	Checkpoint *string
}

// PluginSyncPageResult is the per-page response projection.
type PluginSyncPageResult struct {
	Page             int
	Accepted         int
	Duplicated       bool
	Completed        bool
	NextExpectedPage int
	Checkpoint       *string
}

// PluginSyncStatus is the status response projection.
type PluginSyncStatus struct {
	SessionID       string
	Platform        string
	Status          string
	PagesReceived   int64
	RecordsReceived int64
	ExpectedPage    int
	Completed       bool
	Checkpoint      *string
	ExpiresAt       time.Time
	LastError       *string
}
