package app

// EXP shared models and contract projections (08 §2.15, 07 §3.10).
//
// Job mirrors export.export_jobs; FilePath/ErrorCode/ErrorMessage stay internal
// because the contract only exposes the computed downloadable flag.

import (
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/authz"
)

// Job is one export.export_jobs row.
type Job struct {
	ID            uuid.UUID
	RequesterID   uuid.UUID
	TargetType    domain.TargetType
	TargetID      *uuid.UUID
	Format        domain.Format
	PackageFormat domain.PackageFormat
	Options       domain.Options
	Status        domain.Status
	Rows          int64
	Students      int
	Bytes         int64
	FilePath      string
	ErrorCode     string
	ErrorMessage  string
	RiverJobID    int64
	CreatedAt     time.Time
	StartedAt     *time.Time
	FinishedAt    *time.Time
	ExpiresAt     *time.Time
}

// View is the API projection: Job plus the live downloadable flag.
type View struct {
	Job
	Downloadable bool
}

// JobResult is the terminal success payload of the worker.
type JobResult struct {
	Rows     int64
	Students int
	Bytes    int64
	FilePath string
}

// ReclaimedJob is one non-terminal job the timeout sweep turned into FAILED.
type ReclaimedJob struct {
	ID          uuid.UUID
	RequesterID uuid.UUID
}

// Cursor is the keyset position of (created_at, id) descending.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// Actor is the authenticated caller of a create request.
type Actor struct {
	ID   uuid.UUID
	Name string
	Role authz.Role
}

// Principal converts the actor into the authz policy input.
func (a Actor) Principal() authz.Principal {
	return authz.Principal{UserID: a.ID.String(), Role: a.Role}
}

// UserSummary is the actor projection needed from IAM (no PII beyond display name).
type UserSummary struct {
	ID       string
	Username string
	Name     string
	Role     string
}

// ExportIdentity is the EXP-only file-name projection (08 §2.15 #8).
type ExportIdentity struct {
	StudentID *string
	Name      string
	Username  string
}

// ClassBrief is the ORG class projection needed to resolve a CLASS export.
type ClassBrief struct {
	ID   string
	Type string
	Name string
}

// TeamBrief is the TEAM projection needed to resolve a TEAM export.
type TeamBrief struct {
	ID     string
	Name   string
	Status string
}

// TaskBrief is the TASK header projection needed to resolve a live TASK export.
type TaskBrief struct {
	ID     string
	Title  string
	Status string
}

// TaskMember is one resolved (or frozen) TASK member.
type TaskMember struct {
	UserID string
	Name   string
}

// UserOrg is the caller's current class membership (assistant scope check).
type UserOrg struct {
	AdminClassID    string
	ElectiveClassID string
}

// ExportQuery filters the real submission stream of one student.
type ExportQuery struct {
	From      *time.Time
	To        *time.Time
	Platforms []string
	OnlyAC    bool
}

// ExportCursor is the keyset position of (submitted_at, id), ascending.
type ExportCursor struct {
	SubmittedAt time.Time
	ID          string
}

// ExportRow is one real submission row from OJD (never synthetic).
type ExportRow struct {
	ID          string
	SubmittedAt time.Time
	Platform    string
	ProblemKey  string
	ProblemName string
	Verdict     string
}

// Download describes one ready-to-serve export artifact.
type Download struct {
	Job         Job
	Path        string
	Filename    string
	ContentType string
	Size        int64
	ModTime     time.Time
	ETag        string
}

// JobPage is one keyset page; Next is nil on the last page.
type JobPage struct {
	Items []View
	Next  *Cursor
}
