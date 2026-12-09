package app

// Narrow ports consumed by the EXP use cases (附录 I §1: no generic repository,
// no unit of work abstraction, no package state).

import (
	"context"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/audit"
)

// Repo persists export.export_jobs (implemented by internal/repo).
type Repo interface {
	Create(ctx context.Context, job Job) (Job, error)
	Get(ctx context.Context, id uuid.UUID) (Job, error)
	ListByRequester(ctx context.Context, requester uuid.UUID, before *Cursor, limit int) ([]Job, error)
	MarkRunning(ctx context.Context, id uuid.UUID) (bool, error)
	MarkSucceeded(ctx context.Context, id uuid.UUID, result JobResult) (bool, error)
	MarkFailed(ctx context.Context, id uuid.UUID, code, message string) (bool, error)
	SetRiverJobID(ctx context.Context, id uuid.UUID, riverJobID int64) error
	ListExpired(ctx context.Context, limit int) ([]Job, error)
	FailStaleJobs(ctx context.Context) ([]ReclaimedJob, error)
	ClearFilePath(ctx context.Context, id uuid.UUID) error
	Delete(ctx context.Context, id uuid.UUID) (bool, error)
	CountInFlight(ctx context.Context, requester uuid.UUID) (int, error)
	CountCreatedSince(ctx context.Context, requester uuid.UUID, since time.Time) (int, error)
	DeleteByRequester(ctx context.Context, requester uuid.UUID) (int, error)
	LockRequester(ctx context.Context, requester uuid.UUID) error
}

// IdentitySource is IAM's cross-domain read surface (or a wire adapter over it).
//
// GetClassBrief-style "missing target" behaviour applies to OrgSource below:
// a missing/unreadable target must surface as a problem NOT_FOUND so the use
// case can render the contract's 403 without leaking existence.
type IdentitySource interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
	GetExportIdentities(ctx context.Context, userIDs []string) (map[string]ExportIdentity, error)
}

// OrgSource is ORG's cross-domain read surface.
type OrgSource interface {
	GetClassBrief(ctx context.Context, classID string) (ClassBrief, error)
	ListClassMembers(ctx context.Context, classID, classType string) ([]string, error)
	GetUserOrg(ctx context.Context, userID string) (UserOrg, error)
}

// TeamSource is TEAM's cross-domain read surface for the TEAM target (08 §2.15):
// the team header plus its current member ids. Two methods only, and no member
// PII beyond the ids the export already needs.
type TeamSource interface {
	TeamBrief(ctx context.Context, teamID string) (TeamBrief, bool, error)
	ListTeamMembers(ctx context.Context, teamID string) ([]string, error)
}

// TaskSource is TASK's cross-domain read surface for the TASK target. Two
// methods only: TASK's reader already applies the ARCHIVED snapshot semantics to
// TaskMembers (08 §2.11-4), so the export never re-resolves a frozen membership.
type TaskSource interface {
	TaskBrief(ctx context.Context, taskID string) (TaskBrief, bool, error)
	TaskMembers(ctx context.Context, taskID string) ([]TaskMember, error)
}

// SubmissionSource is OJD's export read model (08 §2.15 #5: 零假行).
type SubmissionSource interface {
	ExportPage(ctx context.Context, userID string, query ExportQuery, after ExportCursor, limit int) ([]ExportRow, ExportCursor, error)
	CountExportRows(ctx context.Context, userIDs []string, query ExportQuery) (int64, error)
}

// Enqueuer inserts the River export job inside the caller's ambient transaction.
// Implementations must fail when no transaction is present (business row +
// enqueue stay one unit, 08 §2.15 #2).
type Enqueuer interface {
	InsertTx(ctx context.Context, jobID uuid.UUID) (int64, error)
}

// TxRunner runs one unit of work in a transaction (implemented by platform/db.DB).
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}

// Clock is the injectable time source.
type Clock interface {
	Now() time.Time
}

// IDs mints UUIDv7 primary keys (implemented by platform/ids.Generator).
type IDs interface {
	New() (uuid.UUID, error)
}

// AuditWriter is the ADM audit port (ADR-009); it never joins the caller's tx.
type AuditWriter = audit.Writer
