package app

import (
	"context"
	"time"

	"jufe-algo/internal/platform/configreader"
)

// Ports shared by the IAM use cases. They are narrow interfaces so every use
// case is unit-testable with a fake repo (《测试怎么做》: 单实现接口只允许作为测试 seam
// 或跨域 app 边界；these are internal ports, one fake per test file).
//
// The repo adapter is transaction-aware: it resolves the ambient pgx.Tx from the
// context on every call, so a use case never passes a tx explicitly (《代码怎么组织》).

// UserLookup loads single users by id / username / student_id for the new
// registration/profile/admin use cases. (login.go keeps its own narrower
// UserReader seam so the login tests stay focused.)
type UserLookup interface {
	FindByID(ctx context.Context, userID string) (User, error)
	FindByUsername(ctx context.Context, username string) (User, error)
	FindByStudentID(ctx context.Context, studentID string) (User, error)
}

// UserWriter mutates iam.users rows. All writes are tx-aware via ctx.
type UserWriter interface {
	// Insert creates one user. passwordChangedAt is an explicit call-site decision:
	// nil means the password was machine-issued (the account must change it on first
	// login); non-nil marks it as set by the user (self registration, password change).
	// It is never defaulted inside the repo so a new caller cannot inherit nil silently.
	Insert(ctx context.Context, user NewUser, passwordChangedAt *time.Time) (User, error)
	UpdateUsername(ctx context.Context, userID, username string) (User, error)
	UpdatePassword(ctx context.Context, update PasswordUpdate) error
	UpdateRoleStatus(ctx context.Context, userID, role, status string) error
	SoftDelete(ctx context.Context, userID string, deletedAt time.Time) error
}

// UserLister powers the admin list (keyset pagination, filters per 《用户与登录》).
type UserLister interface {
	List(ctx context.Context, filter ListFilter) ([]User, error)
	CountByRole(ctx context.Context, role string) (int, error)
}

// NewUser is the insert payload for registration and the student registrar.
type NewUser struct {
	Username     string
	Name         string
	Role         string
	Status       string
	StudentID    *string
	PasswordHash string
	IsTest       bool
}

// PasswordUpdate applies a new hash plus the session-invalidating counters.
type PasswordUpdate struct {
	UserID             string
	PasswordHash       string
	PasswordChangedAt  *time.Time // nil = machine-issued temporary password
	BumpChangeCount    bool       // true only for user-initiated changes
	BumpSessionVersion bool       // true for change/reset/disable/delete
}

// ListFilter is the admin list query (《用户与登录》: role/status/class/keyword).
type ListFilter struct {
	Role    string
	Status  string
	ClassID string // reserved for ORG join; IAM itself does not read org schema
	Keyword string
	After   *ListCursor // keyset cursor (created_at, id) descending
	Limit   int
}

// ListCursor is the keyset position of the last row of the previous page.
type ListCursor struct {
	CreatedAt time.Time
	ID        string
}

// Cross-domain read port used by IAM (invite codes live in ops.system_configs,
// read through the ADM Reader rather than touching the ops schema directly).

// ConfigReader is the ops.system_configs read port (implemented by internal/adm).
type ConfigReader = configreader.Reader

// ErrConfigNotFound re-exports configreader.ErrNotFound so callers can branch
// without importing the platform package (narrow seam for tests).
var ErrConfigNotFound = configreader.ErrNotFound

// Roster name projection (《班级与名单》): the ADMIN roster is the single source
// of display names. ORG calls this inside its import transaction, after mapping
// student numbers to claimed accounts; ELECTIVE imports never call it.
//
// There is deliberately no per-user "rename" API: a name can only change through
// an ADMIN roster import.

// UserNameWriter is the repo-side port for the batch rename.
type UserNameWriter interface {
	UpdateNames(ctx context.Context, updates map[string]string) (int64, error)
}

// NameSyncer implements ORG's cross-domain UserNameSyncer port.
type NameSyncer struct {
	writer UserNameWriter
}

// NewNameSyncer wires the roster name projection.
func NewNameSyncer(writer UserNameWriter) *NameSyncer {
	return &NameSyncer{writer: writer}
}

// SyncNamesFromRoster sets each claimed account's name from the ADMIN roster.
//
// The map is userID -> roster name. It joins the caller's transaction (the repo
// resolves the ambient tx), so a failed import also rolls the names back.
func (s *NameSyncer) SyncNamesFromRoster(ctx context.Context, updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	_, err := s.writer.UpdateNames(ctx, updates)
	return err
}
