// Package app holds ORG use cases (class governance, roster import, claim,
// cross-domain Reader). Ports are defined here and implemented by
// internal/org/internal/repo (PostgreSQL), IAM (Registrar/Reader) and
// cmd/server (tx runner, audit, clock).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// ClassRepo persists org.classes.
type ClassRepo interface {
	Create(ctx context.Context, class domain.Class) (domain.Class, error)
	Get(ctx context.Context, id string) (domain.Class, error)
	GetByTypeAndName(ctx context.Context, classType, name string) (domain.Class, bool, error)
	List(ctx context.Context, filter ClassListFilter) ([]domain.Class, error)
	Update(ctx context.Context, id, name, college, major string) (domain.Class, error)
	SetStatus(ctx context.Context, id, status string) (domain.Class, error)
}

// StudentRepo persists org.students.
type StudentRepo interface {
	// GetForShare locks the row for claim registration (concurrent claims serialize).
	GetForShare(ctx context.Context, studentID string) (domain.Student, bool, error)
	// GetForUpdate locks the row for import so the inserted/updated/unchanged
	// decision and the write are atomic.
	GetForUpdate(ctx context.Context, studentID string) (domain.Student, bool, error)
	Insert(ctx context.Context, student domain.Student) error
	UpdateAdmin(ctx context.Context, student domain.Student) error
	UpdateElective(ctx context.Context, studentID, classID string) error
	MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error)
	MoveElective(ctx context.Context, sourceID, targetID string) (int64, error)
	CountAdmin(ctx context.Context, classID string) (int64, error)
	CountElective(ctx context.Context, classID string) (int64, error)
	ListByIDs(ctx context.Context, studentIDs []string) ([]domain.Student, error)
	// ListInScope returns the roster rows a browse page or a cleanup request
	// covers, ordered by student_id (keyset). Limit 0 means "every match".
	ListInScope(ctx context.Context, scope StudentScope) ([]domain.Student, error)
	// UpdateManual rewrites one roster row: name/college/major and both class
	// columns (the student number is the primary key and never changes).
	UpdateManual(ctx context.Context, student domain.Student) error
	// DeleteByIDs physically removes roster rows (there is no soft-delete column).
	DeleteByIDs(ctx context.Context, studentIDs []string) (int64, error)
	// DetachAdminByIDs / DetachElectiveByIDs clear one class column on the given
	// rows. Rows left without any class must be deleted first (table CHECK).
	DetachAdminByIDs(ctx context.Context, studentIDs []string) (int64, error)
	DetachElectiveByIDs(ctx context.Context, studentIDs []string) (int64, error)
}

// StudentScope narrows roster rows by their current placement.
//
// It is the shared input of the browse page and the bulk cleanup: Kind selects
// the class column ("" = both), ClassID narrows to one class, Keyword matches a
// student-number prefix or a name substring, and BeforeStudentID is the exclusive
// keyset cursor. Limit 0 means "no limit" (cleanup reads every match).
type StudentScope struct {
	Kind            string
	ClassID         string
	Keyword         string
	BeforeStudentID string
	Limit           int
}

// Membership is org.memberships' projection.
type Membership struct {
	UserID          string
	AdminClassID    string
	ElectiveClassID string
	UpdatedAt       time.Time
}

// MembershipRepo persists org.memberships (ORG is the only writer).
type MembershipRepo interface {
	Get(ctx context.Context, userID string) (Membership, bool, error)
	// Create writes both class columns for one user (claim registration).
	Create(ctx context.Context, userID, adminClassID, electiveClassID string) error
	SetAdmin(ctx context.Context, userID, classID string) error
	SetElective(ctx context.Context, userID, classID string) error
	MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error)
	MoveElective(ctx context.Context, sourceID, targetID string) (int64, error)
	Delete(ctx context.Context, userID string) error
	ListByClass(ctx context.Context, classID, classType string) ([]string, error)
	ListAll(ctx context.Context) ([]Membership, error)
	CountAdmin(ctx context.Context, classID string) (int64, error)
	CountElective(ctx context.Context, classID string) (int64, error)
	// ClearAdmin / ClearElective clear one class column and keep the membership
	// row: a roster cleanup detaches the projection, it never deletes accounts.
	// An empty classID clears every row of that column.
	ClearAdmin(ctx context.Context, classID string) (int64, error)
	ClearElective(ctx context.Context, classID string) (int64, error)
	// ClearAdminByUserIDs / ClearElectiveByUserIDs do the same for the given
	// accounts only (keyword-scoped cleanup and single-row deletion).
	ClearAdminByUserIDs(ctx context.Context, userIDs []string) (int64, error)
	ClearElectiveByUserIDs(ctx context.Context, userIDs []string) (int64, error)
}

// RosterImport is org.roster_imports' projection.
type RosterImport struct {
	ID            string
	Kind          string
	FileName      string
	TotalRows     int
	InsertedRows  int
	UpdatedRows   int
	UnchangedRows int
	Status        string
	ErrorMessage  string
	UploadedBy    string
	CreatedAt     time.Time
}

// RosterImportFilter is the admin import-log query (keyset, newest first).
type RosterImportFilter struct {
	Kind   string
	Status string
	Limit  int
	// BeforeCreatedAt/BeforeID are the exclusive keyset cursor (nil = first page).
	BeforeCreatedAt *time.Time
	BeforeID        string
}

// RosterImportRepo persists the import log and serializes imports.
type RosterImportRepo interface {
	// AcquireLock takes the transaction-scoped import lock (imports run one at a time).
	AcquireLock(ctx context.Context) error
	Create(ctx context.Context, log RosterImport) (RosterImport, error)
	List(ctx context.Context, filter RosterImportFilter) ([]RosterImport, error)
}

// UserSummary is IAM's cross-domain user projection for class member lists.
//
// It is an ALIAS, not a copy: the data source is IAM, so ORG must not own a second
// structurally identical struct that can drift (same lesson as the student-number
// rule). Visibility per 《权限与可见性》 lives in IAM's projection: no student_id.
type UserSummary = iamapp.UserSummary

// IAMReader is IAM's cross-domain read port (student ids -> user ids).
type IAMReader interface {
	GetUsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error)
}

// NameSyncer projects ADMIN roster names onto claimed accounts. It runs inside
// the import transaction (implemented by IAM's app.NameSyncer), so a failed
// import also rolls the names back. ELECTIVE imports never call it.
type NameSyncer interface {
	SyncNamesFromRoster(ctx context.Context, updates map[string]string) error
}

// writeAudit emits one best-effort audit record (ADR-009: never joins the
// business transaction, never turns success into failure).
func writeAudit(ctx context.Context, logger *slog.Logger, writer audit.Writer, actor authz.Principal, action, targetType, targetID string, detail any) {
	entry := audit.Entry{
		ActorName:  actor.Name,
		ActorRole:  string(actor.Role),
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		RequestID:  problem.TraceID(ctx),
	}
	if actor.UserID != "" {
		if id, err := uuid.Parse(actor.UserID); err == nil {
			entry.ActorID = &id
		}
	}
	if detail != nil {
		if raw, err := json.Marshal(detail); err == nil {
			entry.Detail = raw
		}
	}
	audit.BestEffort(ctx, logger, writer, entry)
}

// newID returns a UUIDv7 (platform/ids equivalent for ORG rows).
func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// AsProblem translates ORG domain errors into problem+json errors.
//
// It lives in app (not in the HTTP adapter) because both the private HTTP
// handler and the claim registrar adapter (called by IAM's public handler) must
// render the same status/code.
//
// Status choice (project owner ruling): roster data pointing at a missing or
// archived class is UNPROCESSABLE (422) — the data does not satisfy a
// precondition. 409 stays reserved for state/CAS conflicts and duplicates.
//
// The rendered detail keeps the *outer* message, not just the inner domain
// message: the roster parser wraps row failures as "文件 X：第 N 行：…" and
// 《班级与名单》 #6 requires the file+line in the response, so unwrapping to
// de.Message would drop exactly the part an admin needs to fix the file.
func AsProblem(err error) error {
	var de *domain.Error
	if !errors.As(err, &de) {
		return err
	}
	detail := err.Error()
	switch de.Code {
	case domain.CodeInvalidArgument:
		return problem.ErrInvalid(detail)
	case domain.CodeNotFound:
		return problem.ErrNotFound(detail)
	case domain.CodeAlreadyExists:
		return problem.ErrConflict(problem.AlreadyExists, detail)
	case domain.CodeFailedPrecondition:
		return problem.ErrConflict(problem.FailedPrecondition, detail)
	case domain.CodeUnprocessable:
		return problem.ErrUnprocessable(detail)
	default:
		return err
	}
}
