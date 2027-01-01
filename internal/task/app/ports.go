// Package app holds TASK use cases (create/modify/archive/confirm/list/detail/
// statistics/target-summary/badge) and the only completion entry, Judge.
//
// Ports are defined here; PostgreSQL implementations live in internal/task/
// internal/repo, cross-domain ports are implemented by ORG/TEAM/IAM/OJD and
// adapted by cmd/server (types are TASK-local, so a thin adapter is required).
package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/internal/task/internal/domain"
)

// JudgeSource is OJD's judging read port (exactly two methods).
//
// SolvedKeys answers "does the user have a career AC for this (platform,key)"
// (AC before the task start counts); CountDistinctACInWindow answers distinct
// AC problems in [from,to) with LeetCode excluded inside OJD's SQL.
type JudgeSource interface {
	SolvedKeys(ctx context.Context, userIDs []string, platform string, keys []string) (map[string]map[string]bool, error)
	CountDistinctACInWindow(ctx context.Context, userIDs []string, from, to time.Time) (map[string]int, error)
}

// ClassBrief is the ORG class projection TASK needs (no PII).
type ClassBrief struct {
	ID     string
	Type   string
	Name   string
	Status string
}

// UserClasses is one user's current class membership (《权限与可见性》: 助教=本人选班班).
type UserClasses struct {
	AdminClassID    string
	ElectiveClassID string
}

// ClassDirectory is ORG's read port (three methods: two for member resolution,
// one for the assistant scope predicate that 《权限与可见性》 requires).
type ClassDirectory interface {
	GetClassBrief(ctx context.Context, classID string) (ClassBrief, bool, error)
	ListClassMembers(ctx context.Context, classID, classType string) ([]string, error)
	GetUserClasses(ctx context.Context, userID string) (UserClasses, error)
}

// TeamBrief is the TEAM projection; LeaderID drives task.create_team SelfOrLeader.
type TeamBrief struct {
	ID       string
	Name     string
	Status   string
	LeaderID string
}

// TeamDirectory is TEAM's read port.
type TeamDirectory interface {
	TeamBrief(ctx context.Context, teamID string) (TeamBrief, bool, error)
	ListTeamMembers(ctx context.Context, teamID string) ([]string, error)
}

// User aliases IAM's public member projection (no student id, no email).
type User = iamapp.UserSummary

// StudentIDDirectory is IAM's staff-only batch read port. It stays separate from
// UserDirectory so public member summaries never carry student numbers. The map
// holds one entry per existing account: nil means the account has no student
// number; unknown or deleted accounts are absent.
type StudentIDDirectory interface {
	GetStudentIDsByUserIDs(ctx context.Context, userIDs []string) (map[string]*string, error)
}

// SyncWatermark is OJI's global OJ sync watermark (《任务》 #8): the task page
// shows MAX(oj.sync_states.last_success_at) across the whole site, not per user.
// Nil means "not configured" and the list simply omits data_synced_at.
type SyncWatermark interface {
	GlobalLastSuccessAt(ctx context.Context) (*time.Time, error)
}

// TaskRepo persists task.tasks.
type TaskRepo interface {
	Create(ctx context.Context, task domain.Task) (domain.Task, error)
	Get(ctx context.Context, taskID string) (domain.Task, error)
	// Lock loads the row with FOR UPDATE inside the caller's transaction.
	Lock(ctx context.Context, taskID string) (domain.Task, error)
	ListAll(ctx context.Context, query AllTaskQuery) ([]domain.Task, error)
	ListForMember(ctx context.Context, query MemberTaskQuery) ([]domain.Task, error)
	ListByTarget(ctx context.Context, query TargetTaskQuery) ([]domain.Task, error)
	// MarkArchived is the ACTIVE->ARCHIVED CAS; ok=false means the row was
	// already archived by a concurrent transaction.
	MarkArchived(ctx context.Context, taskID, archivedBy string, archivedAt time.Time) (domain.Task, bool, error)
	// Delete physically removes the task row. The four child tables cascade
	// (items -> checks by composite FK, targets, archives); ok=false means the
	// row was already gone (idempotency is 404, not 204).
	Delete(ctx context.Context, taskID string) (bool, error)
}

// AllTaskQuery is the staff-wide keyset page (optional creator/target filters).
type AllTaskQuery struct {
	Statuses        []string
	CreatorID       string
	TargetType      string
	TargetID        string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// MemberTaskQuery is the "我收到的" keyset page (user/class/team targets).
type MemberTaskQuery struct {
	UserID          string
	ClassIDs        []string
	TeamIDs         []string
	Statuses        []string
	TargetType      string
	TargetID        string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// TargetTaskQuery is the object-summary keyset page.
type TargetTaskQuery struct {
	TargetType      string
	TargetID        string
	Statuses        []string
	BeforeCreatedAt *time.Time
	BeforeID        string
	Limit           int
}

// ItemRepo persists task.task_items.
type ItemRepo interface {
	Insert(ctx context.Context, items []domain.Item) error
	ListByTask(ctx context.Context, taskID string) ([]domain.Item, error)
	ListByTasks(ctx context.Context, taskIDs []string) ([]domain.Item, error)
}

// TargetRepo persists task.task_targets.
type TargetRepo interface {
	Insert(ctx context.Context, targets []domain.Target) error
	ListByTask(ctx context.Context, taskID string) ([]domain.Target, error)
	ListByTasks(ctx context.Context, taskIDs []string) ([]domain.Target, error)
	Exists(ctx context.Context, targetType, targetID string) (bool, error)
	// ActiveTargetIDs is the reverse team lookup used for "我收到的" because
	// TeamDirectory only exposes members of a known team.
	ActiveTargetIDs(ctx context.Context, targetType string) ([]string, error)
}

// UserCheckRepo is the narrow account-deletion port (iam.app.Purger needs just
// one operation; keeping it separate makes the purger testable with a fake).
type UserCheckRepo interface {
	// DeleteByUser removes all confirmations written for one user.
	DeleteByUser(ctx context.Context, userID string) (int64, error)
}

// CheckRepo persists task.task_checks (manual confirmations/overrides only).
type CheckRepo interface {
	UserCheckRepo
	// Insert reports whether a new row was written (false = already confirmed).
	Insert(ctx context.Context, check domain.Check) (bool, error)
	// Delete reports whether a row was removed (false = nothing to revoke).
	Delete(ctx context.Context, taskID, itemID, userID string) (bool, error)
	ListByTask(ctx context.Context, taskID string) ([]domain.Check, error)
	ListByTaskUsers(ctx context.Context, taskID string, userIDs []string) ([]domain.Check, error)
	// CountByTask counts one task's confirmations without loading them: the
	// delete digest needs the number only (members × items can reach 500×50).
	CountByTask(ctx context.Context, taskID string) (int64, error)
}

// ArchiveRepo persists task.task_archives.
type ArchiveRepo interface {
	Insert(ctx context.Context, taskID string, payload []byte, archivedBy string, archivedAt time.Time) error
	Get(ctx context.Context, taskID string) (domain.Snapshot, bool, error)
}

// Deps are the collaborators cmd/server injects.
type Deps struct {
	Tasks    TaskRepo
	Items    ItemRepo
	Targets  TargetRepo
	Checks   CheckRepo
	Archives ArchiveRepo
	Judge    *Judge
	Classes  ClassDirectory
	Teams    TeamDirectory
	Users    iamapp.UserDirectory
	// StudentIDs is IAM's staff-only batch student-number read port.
	StudentIDs StudentIDDirectory
	Tx         tx.Runner
	Clock      clock.Clock
	IDs        ids.Source
	// Sync supplies the "数据同步至" watermark (nil tolerated in tests).
	Sync   SyncWatermark
	Audit  audit.Writer
	Logger *slog.Logger
}

// AsProblem translates TASK domain errors into problem+json errors. The HTTP
// boundary calls it once; callers inside the domain never see HTTP.
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	switch de.Code {
	case domain.CodeNotFound:
		return problem.ErrNotFound(de.Message)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, de.Message)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, de.Message)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(de.Message)
	default:
		return err
	}
}
