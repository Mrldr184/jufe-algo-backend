// Package app holds ORG use cases (class governance, roster import, claim,
// cross-domain Reader). Ports are defined here and implemented by
// internal/org/internal/repo (PostgreSQL), IAM (Registrar/Reader) and
// cmd/server (tx runner, audit, clock).
package app

import (
	"context"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/org/internal/domain"
)

// TxRunner runs fn inside one PostgreSQL transaction.
// Implemented by *platform/db.DB; the ctx passed to fn carries the tx so every
// repository call (and IAM's Registrar, via platform/db.Querier) joins it.
type TxRunner interface {
	WithTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// ClassRepo persists org.classes.
type ClassRepo interface {
	Create(ctx context.Context, class domain.Class) (domain.Class, error)
	Get(ctx context.Context, id string) (domain.Class, error)
	GetByTypeAndName(ctx context.Context, classType, name string) (domain.Class, bool, error)
	List(ctx context.Context, classType, status string) ([]domain.Class, error)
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
// rule). Visibility per 08 §0.1 lives in IAM's projection: no student_id.
type UserSummary = iamapp.UserSummary

// UserReader loads user summaries by id (implemented by IAM).
type UserReader interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
}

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
