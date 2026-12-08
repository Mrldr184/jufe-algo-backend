package app

// Part-2 ports: ranking snapshots, contests/matrix and the contest calendar.

import (
	"context"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
)

// RankSourceRow is one fully-ranked row produced by the snapshot build SQL.
type RankSourceRow struct {
	UserID     string
	Username   string
	Name       string
	Role       string
	Score      int64
	WeekScore  int64
	LastSubmit *time.Time
	ClassID    *string
	ClassName  *string
	TeamID     *string
	TeamName   *string
}

// RankingRepo builds and reads ranking snapshots.
type RankingRepo interface {
	RankGlobal(ctx context.Context, period string, weekStart, now time.Time) ([]RankSourceRow, error)
	RankClass(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]RankSourceRow, error)
	RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]RankSourceRow, error)
	ListActiveClassIDs(ctx context.Context) ([]string, error)
	ListActiveTeamIDs(ctx context.Context) ([]string, error)
	DeleteSnapshotsForScope(ctx context.Context, scopeType, scopeID, period string) error
	InsertSnapshot(ctx context.Context, snapshot Snapshot) error
	InsertRankingEntry(ctx context.Context, entry SnapshotEntry) error
	GetLatestSnapshot(ctx context.Context, scopeType, scopeID, period string, now time.Time) (*Snapshot, error)
	ListRankingEntries(ctx context.Context, snapshotID string, afterRank, limit int) ([]RankingRow, error)
	DeleteExpiredSnapshots(ctx context.Context, now time.Time) error
}

// Snapshot is the ojdata.ranking_snapshots row.
type Snapshot struct {
	ID          string
	ScopeType   string
	ScopeID     *string
	Period      string
	GeneratedAt time.Time
	ExpiresAt   time.Time
}

// SnapshotEntry is one ranked entry to persist (meta holds display fields).
type SnapshotEntry struct {
	SnapshotID string
	Rank       int
	UserID     string
	Score      int64
	WeekScore  int64
	LastSubmit *time.Time
	Meta       RankMeta
}

// RankMeta is the JSONB display snapshot stored with an entry.
type RankMeta struct {
	Username  string  `json:"username"`
	Name      string  `json:"name"`
	Role      string  `json:"role"`
	ClassID   *string `json:"class_id,omitempty"`
	ClassName *string `json:"class_name,omitempty"`
	TeamID    *string `json:"team_id,omitempty"`
	TeamName  *string `json:"team_name,omitempty"`
}

// RankingRow is one API row (already ordered by rank).
type RankingRow struct {
	Rank       int
	UserID     string
	Username   string
	Name       string
	Role       string
	ClassID    *string
	ClassName  *string
	TeamID     *string
	TeamName   *string
	Score      int64
	WeekScore  int64
	LastSubmit *time.Time
}

// RankingPage is one keyset page plus snapshot metadata.
type RankingPage struct {
	Items       []RankingRow
	GeneratedAt time.Time
	ExpiresAt   time.Time
}

// ContestQuery filters the contests list.
type ContestQuery struct {
	UserID   string
	Platform string
	Phase    string
	After    *ContestCursor
	Limit    int
}

// ContestCursor is the keyset position (start_at, id).
type ContestCursor struct {
	StartAt time.Time
	ID      string
}

// ContestRow is one contests-list row joined with the user's participation.
type ContestRow struct {
	ID                string
	Platform          string
	ExternalContestID string
	Name              string
	URL               string
	StartAt           time.Time
	EndAt             *time.Time
	TotalCount        int32
	Rank              *int32
	ACCount           *int32
}

// MatrixProblem is one problem column in the site matrix.
type MatrixProblem struct {
	ProblemKey  string
	ProblemName string
	ACCount     int64
}

// MatrixRow is one user row in the site matrix.
type MatrixRow struct {
	UserID    string
	Username  string
	Name      string
	ClassName *string
	ACCount   int64
}

// ContestAggregates is the site-side snapshot OJI assembles the contest matrix
// from: the contest row plus the per-problem and per-user AC aggregates. It is a
// read-only projection; nothing in this file can write ojdata (08 §2.16-3).
type ContestAggregates struct {
	ContestID         string
	Platform          string
	ExternalContestID string
	Name              string
	StartAt           time.Time
	EndAt             *time.Time
	Problems          []MatrixProblem
	Rows              []MatrixRow
}

// ContestAggregateReader is the narrow OJD read port OJI consumes (03 §2.5).
type ContestAggregateReader interface {
	GetContestAggregates(ctx context.Context, contestID string) (ContestAggregates, error)
}

// CalendarQuery filters the contest calendar.
type CalendarQuery struct {
	From     time.Time
	To       time.Time
	Platform string
	Phase    string
	After    *CalendarCursor
	Limit    int
}

// CalendarCursor is the keyset position (start_at, platform, external id).
type CalendarCursor struct {
	StartAt    time.Time
	Platform   string
	ExternalID string
}

// CalendarEntry is one ojdata.contest_calendar row.
type CalendarEntry struct {
	ID                string
	Platform          string
	ExternalContestID string
	Title             string
	URL               string
	StartAt           time.Time
	DurationSeconds   int32
	EndAt             time.Time
	RuleType          string
	Kind              string
	Source            string
	LastSeenAt        time.Time
}

// ContestRepo reads contests and computes the site matrix.
type ContestRepo interface {
	ListContests(ctx context.Context, query ContestQuery, now time.Time) ([]ContestRow, error)
	GetContest(ctx context.Context, id string) (ContestRow, error)
	ContestMatrixProblems(ctx context.Context, platform, externalContestID string) ([]MatrixProblem, error)
	ContestMatrixRows(ctx context.Context, platform, externalContestID string) ([]MatrixRow, error)
}

// CalendarRepo reads and upserts the contest calendar.
type CalendarRepo interface {
	ListCalendar(ctx context.Context, query CalendarQuery, now time.Time) ([]CalendarEntry, error)
	UpsertCalendarEntry(ctx context.Context, entry CalendarEntry, now time.Time) error
}

// UserSummary is IAM's public user projection. It is an ALIAS, not a copy: IAM
// owns identity, so OJD must not carry a second structurally identical struct
// that can drift (same rule as org/app's iamapp.UserSummary alias).
type UserSummary = iamapp.UserSummary

// UserReader loads public user summaries by id (implemented by IAM's app Reader).
// The matrix needs display names without joining iam.users in SQL (ADR-019).
type UserReader interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
}

// UserOrg is ORG's current-organization projection, aliased for the same reason.
type UserOrg = orgapp.Org

// OrgReader loads the current organization of users (implemented by ORG's app
// Reader). The matrix shows class_name only; no PII crosses this port.
type OrgReader interface {
	GetUserOrgs(ctx context.Context, userIDs []string) (map[string]UserOrg, error)
}
