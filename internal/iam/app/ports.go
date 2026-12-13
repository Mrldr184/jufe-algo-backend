package app

// Ports shared by the IAM use cases. They are narrow interfaces so every use
// case is unit-testable with a fake repo (附录 I §1: 单实现接口只允许作为测试 seam
// 或跨域 app 边界；these are internal ports, one fake per test file).
//
// The repo adapter is transaction-aware: it resolves the ambient pgx.Tx from the
// context on every call, so a use case never passes a tx explicitly (03 §1.2).

import (
	"context"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/tx"
)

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

// UserLister powers the admin list (keyset pagination, filters per 08 §2.19).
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

// ListFilter is the admin list query (08 §2.19: role/status/class/keyword).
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

// TxRunner runs a unit of work in one transaction and registers post-commit
// hooks (implemented by platform/db.DB).
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
	AfterCommit(ctx context.Context, fn tx.Hook) error
}

// IDGenerator mints UUIDv7 ids (implemented by platform/ids.Generator).
type IDGenerator interface {
	New() (uuid.UUID, error)
}

// Clock is the injectable time source (implemented by platform/clock).
type Clock interface {
	Now() time.Time
}
