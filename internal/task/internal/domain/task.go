package domain

import (
	"strconv"
	"time"
)

// Item types and target types mirror the CHECK constraints in 07 §3.7.
const (
	ItemTypeProblem = "PROBLEM"
	ItemTypeCount   = "COUNT"
	ItemTypeManual  = "MANUAL"

	TargetTypeClass = "CLASS"
	TargetTypeTeam  = "TEAM"
	TargetTypeUser  = "USER"

	StatusActive   = "ACTIVE"
	StatusArchived = "ARCHIVED"
)

// SnapshotAlgorithmVersion is the frozen archive-snapshot identifier (07 §3.7).
// Bump it only when progress semantics change; readers reject unknown versions.
const SnapshotAlgorithmVersion = "task-snapshot-v1"

// Validation limits (R-W4-12, 08 §2.11 #7).
const (
	MaxTitleRunes       = 200
	MaxDescriptionRunes = 2000
	MaxItems            = 50
	MaxTargets          = 50
	MaxProblemKeyLen    = 128
	MaxProblemNameRunes = 200
	MaxProblemURLRunes  = 512
	MaxCountTarget      = 10000
	MaxManualTitleRunes = 200
	MaxManualDescRunes  = 2000
	MaxCheckNoteRunes   = 500
	MaxDuration         = 366 * 24 * time.Hour
)

// Progress sources reported per item (08 §2.11 #2).
const (
	SourceAuto   = "AUTO"
	SourceManual = "MANUAL"
	SourceNone   = "NONE"
)

// Task is the task projection used by use cases and the Reader.
type Task struct {
	ID          string
	Title       string
	Description string
	CreatorID   string
	CreatorRole string
	StartAt     time.Time
	DueAt       time.Time
	Status      string
	ArchivedBy  string
	ArchivedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// Items/Targets are loaded on demand by the service (never by the repo list).
	Items   []Item
	Targets []Target
}

// IsActive reports whether the task can still receive manual checks.
func (t Task) IsActive() bool { return t.Status == StatusActive }

// IsExpired reports whether the deadline has passed (page shows 已过期 but the
// task stays visible and completable, 08 §2.11 #9).
func (t Task) IsExpired(now time.Time) bool { return !now.Before(t.DueAt) }

// Item is one task requirement: a specific problem, a solved-count goal or a
// manually confirmed item.
type Item struct {
	ID          string
	TaskID      string
	Type        string
	Sort        int
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	TargetCount int
	ManualTitle string
	ManualDesc  string
}

// IsManual reports whether completion is decided by task_checks only.
func (i Item) IsManual() bool { return i.Type == ItemTypeManual }

// IsCount reports whether completion is decided by the AC window count.
func (i Item) IsCount() bool { return i.Type == ItemTypeCount }

// DisplayTitle is the shared label used by list rows, statistics and snapshots.
func (i Item) DisplayTitle() string {
	switch i.Type {
	case ItemTypeProblem:
		if i.ProblemName != "" {
			return i.Platform + " " + i.ProblemKey + " " + i.ProblemName
		}
		return i.Platform + " " + i.ProblemKey
	case ItemTypeCount:
		return "刷题量 ≥ " + strconv.Itoa(i.TargetCount) + " 题"
	case ItemTypeManual:
		return i.ManualTitle
	default:
		return ""
	}
}

// Target is one assignment target (class/team/user).
type Target struct {
	ID         string
	TaskID     string
	Type       string
	TargetID   string
	TargetName string
}

// Member is one resolved task member (current org/team membership, ACTIVE only).
type Member struct {
	UserID    string
	Username  string
	Name      string
	Role      string
	ClassID   string
	ClassName string
	TeamID    string
	TeamName  string
}

// Check is one manual confirmation/override row (task_checks).
type Check struct {
	TaskID    string
	ItemID    string
	UserID    string
	CheckedBy string
	Note      string
	CheckedAt time.Time
}
