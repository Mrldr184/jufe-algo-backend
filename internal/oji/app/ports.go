// Package app holds the OJI binding use cases (《用户与登录》).
//
// It owns the oj schema writes for platform_accounts / sync_states. Cross-domain
// deletions (unbind) go through the injected OJD purger port (DataPurger).
package app

import (
	"context"
	"time"

	"jufe-algo/internal/platform/problem"
)

// Account is one platform binding row (oj.platform_accounts).
type Account struct {
	ID             string
	UserID         string
	Platform       string
	Username       string
	BindingVersion int
	BoundAt        time.Time
}

// SyncState is the sync summary for one binding: oj.sync_states plus the latest
// SUCCEEDED plugin run of the same (user, platform).
type SyncState struct {
	UserID           string
	Platform         string
	Mode             string
	Status           string
	Checkpoint       string
	PendingFullSync  bool
	LastSuccessAt    *time.Time // max(server watermark, latest SUCCEEDED plugin run); nil = never
	LastError        *string
	LastFetchedCount int
	ConsecutiveFail  int
	// NeedsRebind reports a permanent failure (the bound handle does not exist or is
	// invalid on that platform): scheduled retries stop until the user rebinds.
	NeedsRebind bool
}

// Repo is the persistence port (implemented by internal/repo).
type Repo interface {
	Create(ctx context.Context, in CreateAccount) (Account, error)
	GetByID(ctx context.Context, id string) (Account, error)
	ListByUser(ctx context.Context, userID string) ([]Account, error)
	UsernameTaken(ctx context.Context, platform, username, excludeUserID string) (bool, error)
	// UserPlatformTaken reports whether the caller already bound this platform.
	UserPlatformTaken(ctx context.Context, userID, platform string) (bool, error)
	UpdateUsername(ctx context.Context, id, username string, boundAt time.Time) (Account, error)
	// GetByUserPlatform loads the user's account row for one platform; a missing row is
	// app.ErrAccountNotFound. Used by the platform-scoped unbind command.
	GetByUserPlatform(ctx context.Context, userID, platform string) (Account, error)
	EnsureSyncState(ctx context.Context, userID, platform, mode string) error
	GetSyncState(ctx context.Context, userID, platform string) (SyncState, error)
	// HasSyncState reports whether an orphan sync_states row exists for (user, platform).
	HasSyncState(ctx context.Context, userID, platform string) (bool, error)
	MarkPendingFullSync(ctx context.Context, userID, platform string) error
	// LockPlatformSlot serialises unbind/rebind with plugin grant/exchange and page
	// submission on the shared (user, platform) advisory lock key.
	LockPlatformSlot(ctx context.Context, userID, platform string) error
	// CountPluginAuthorizations counts the plugin authorization rows of one pair (404
	// classification and audit detail of the platform-scoped unbind).
	CountPluginAuthorizations(ctx context.Context, userID, platform string) (int64, error)
	// Delete removes the binding and its sync_states row (unbind, 《用户与登录》).
	Delete(ctx context.Context, account Account) error
	// DeleteByUserPlatform removes the platform account and its sync_states row of one
	// (user, platform) pair; absent rows are a no-op (pure-plugin unbind).
	DeleteByUserPlatform(ctx context.Context, userID, platform string) error
	// DeletePluginData removes the four plugin tables of one (user, platform) pair in
	// the caller's transaction (unbind, 《用户与登录》) and reports how many authorization
	// rows it removed (unbind audit detail).
	DeletePluginData(ctx context.Context, userID, platform string) (int64, error)
}

// DataPurger removes the OJD rows of one (user, platform) pair (implemented by OJD's
// repo, 《用户与登录》). It resolves the ambient transaction from ctx, so the unbind stays
// one unit of work; zero rows purged is success (idempotent). The returned count is
// the number of deleted submission rows, recorded in the unbind audit row.
type DataPurger interface {
	PurgePlatformData(ctx context.Context, userID, platform string) (int64, error)
}

// BindSyncEnqueuer enqueues the first full sync of a freshly bound server-scraped
// platform (《用户与登录》). Implemented by *ServerSync, so the binding use case
// reuses the one "business row + River job in the same transaction" path instead of
// opening a second enqueue route; (false, nil) means an active job already exists and
// is an idempotent no-op, never a failure.
type BindSyncEnqueuer interface {
	EnqueueBind(ctx context.Context, userID, platform string) (bool, error)
}

// CreateAccount is the insert payload.
type CreateAccount struct {
	ID       string
	UserID   string
	Platform string
	Username string
	BoundAt  time.Time
}

// ErrAccountNotFound hides both "missing" and "not yours" (no existence leak).
var ErrAccountNotFound = problem.ErrNotFound("绑定不存在。")

// ErrUsernameTaken is the 409 for a platform handle bound by another user.
var ErrUsernameTaken = problem.ErrConflict(problem.AlreadyExists, "该平台用户名已被其他账号绑定。")

// ErrBindingExists is the 409 for a duplicate (user_id, platform) binding.
var ErrBindingExists = problem.ErrConflict(problem.AlreadyExists, "该平台已绑定，请勿重复绑定。")

// ErrBindingConflict is the safety net for any other unique violation on the binding
// table: a constraint the use case did not pre-check must still answer 409 ALREADY_EXISTS,
// never a 500.
var ErrBindingConflict = problem.ErrConflict(problem.AlreadyExists, "平台账号冲突，请检查后重试。")

// ErrTeacherForbidden: teachers have no OJ binding (《用户与登录》).
var ErrTeacherForbidden = problem.ErrForbidden("教师账号不绑定 OJ 账号。")

// ErrPluginAccountBinding rejects direct account binding/rebinding for plugin-channel
// platforms: their only valid binding is a live browser-plugin authorization.
var ErrPluginAccountBinding = problem.ErrUnprocessable(
	"该平台只通过浏览器插件同步，请到对应 OJ 页面点「连接 JUFE Algo」完成授权。")

// ErrPlatformBindingNotFound is the 404 of the platform-scoped unbind command: the
// user has no account, authorization or sync state for that platform.
var ErrPlatformBindingNotFound = problem.ErrNotFound("该平台没有可解除的绑定。")

// PlatformSubmissionCounter is OJD's read port: the user's current ojdata.submissions
// row counts per platform (unbind confirmation numbers, same source as the purger).
// A nil port is tolerated only in unit tests as all-zero.
type PlatformSubmissionCounter interface {
	PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error)
}

// OJI account-deletion purger (《用户与登录》: bindings, authorizations, sync state,
// sessions and receipts are user-owned).
//
// The repository joins IAM's ambient transaction, so this is DB-only and
// idempotent; OJI never touches the ojdata schema (OJD's purger owns that).

// UserPurgeRepo removes every OJ-owned row of one user on the ambient tx.
type UserPurgeRepo interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// UserPurger adapts the repository to IAM's Purger port.
type UserPurger struct {
	repo UserPurgeRepo
}

// NewUserPurger builds the OJI account-deletion purger.
func NewUserPurger(repo UserPurgeRepo) *UserPurger {
	return &UserPurger{repo: repo}
}

// DeleteUserData implements iam/app.Purger.
func (p *UserPurger) DeleteUserData(ctx context.Context, userID string) error {
	return p.repo.DeleteUserData(ctx, userID)
}
