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
	CountMembers(ctx context.Context, classID, classType string) (int, error)
	MoveMembers(ctx context.Context, sourceID, targetID, classType string) (int64, error)
}

// Membership is org.memberships' projection.
type Membership struct {
	UserID          string
	AdminClassID    string
	ElectiveClassID string
	SourceBatchID   string
	UpdatedAt       time.Time
}

// MembershipRepo persists org.memberships (ORG is the only writer).
type MembershipRepo interface {
	Get(ctx context.Context, userID string) (Membership, bool, error)
	UpsertAdmin(ctx context.Context, userID, classID, batchID string) error
	UpsertElective(ctx context.Context, userID, classID, batchID string) error
	MoveAdmin(ctx context.Context, sourceID, targetID string) (int64, error)
	MoveElective(ctx context.Context, sourceID, targetID string) (int64, error)
	Delete(ctx context.Context, userID string) error
	ListByClass(ctx context.Context, classID, classType string) ([]string, error)
	ListAll(ctx context.Context) ([]Membership, error)
}

// RosterBatch is org.roster_batches' projection.
type RosterBatch struct {
	ID            string
	Kind          string
	FileName      string
	FileSizeBytes int64
	FileSHA256    string
	Status        string
	TotalRows     int
	AddedRows     int
	UpdatedRows   int
	UnchangedRows int
	Diff          []byte
	UploadedBy    string
	CreatedAt     time.Time
	CommittedAt   *time.Time
}

// RosterEntry is org.roster_entries' projection.
type RosterEntry struct {
	ID        string
	BatchID   string
	RowNo     int
	StudentID string
	Name      string
	College   string
	Major     string
	ClassName string
	SourceRow []byte
}

// CommittedEntry is the latest committed roster line for one (student, kind).
type CommittedEntry struct {
	StudentID string
	Name      string
	College   string
	Major     string
	ClassName string
	Kind      string
	BatchID   string
}

// BatchFilter is the admin batch-list query (keyset, newest first).
type BatchFilter struct {
	Kind   string
	Status string
	Limit  int
	// BeforeCreatedAt/BeforeID are the exclusive keyset cursor (nil = first page).
	BeforeCreatedAt *time.Time
	BeforeID        string
}

// UserSummary is IAM's cross-domain user projection for class member lists.
//
// It is an ALIAS, not a copy: the data source is IAM, so ORG must not own a second
// structurally identical struct that can drift (same lesson as the student-number
// rule). Visibility per 08 §0.1 lives in IAM's projection: no student_id, no email.
type UserSummary = iamapp.UserSummary

// UserReader loads user summaries by id (implemented by IAM).
type UserReader interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
}

// RosterRepo persists roster batches/entries.
type RosterRepo interface {
	CreateBatch(ctx context.Context, batch RosterBatch) (RosterBatch, error)
	GetBatch(ctx context.Context, id string) (RosterBatch, error)
	LockBatch(ctx context.Context, id string) (RosterBatch, error)
	FindBatchBySHA(ctx context.Context, kind, sha string) (RosterBatch, bool, error)
	UpdatePreview(ctx context.Context, id string, counts domain.DiffSummary, diff []byte) error
	CommitBatch(ctx context.Context, id string, counts domain.DiffSummary, diff []byte) (RosterBatch, error)
	MarkFailed(ctx context.Context, id string) error
	CreateEntry(ctx context.Context, entry RosterEntry) error
	MarkEntriesCommitted(ctx context.Context, batchID string) (int64, error)
	ListEntries(ctx context.Context, batchID string) ([]RosterEntry, error)
	ListBatches(ctx context.Context, filter BatchFilter) ([]RosterBatch, error)
	LatestCommitted(ctx context.Context, studentIDs []string) ([]CommittedEntry, error)
	LatestCommittedForStudent(ctx context.Context, studentID string) ([]CommittedEntry, error)
}

// IAMReader is IAM's cross-domain read port (student ids -> user ids).
type IAMReader interface {
	GetUsersByStudentIDs(ctx context.Context, studentIDs []string) (map[string]string, error)
}

// Registrar creates the IAM user row for a claiming student.
// IAM owns credentials and uniqueness; ORG owns the roster match.
type Registrar interface {
	CreateStudent(ctx context.Context, params RegistrarCreateStudent) (string, error)
}

// RegistrarCreateStudent is ORG's input for IAM.CreateStudent.
type RegistrarCreateStudent struct {
	StudentID string
	Name      string
	Username  string
	Password  string
}
