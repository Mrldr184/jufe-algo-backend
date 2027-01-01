package app

import (
	"context"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
)

// Part-2 ports: ranking snapshots, contests/matrix and the contest calendar.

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
	DeleteExpiredSnapshotsForScope(ctx context.Context, scopeType, scopeID, period string, now time.Time) error
	InsertSnapshot(ctx context.Context, snapshot Snapshot) error
	InsertRankingEntry(ctx context.Context, entry SnapshotEntry) error
	GetLatestSnapshot(ctx context.Context, scopeType, scopeID, period string, now time.Time) (*Snapshot, error)
	// GetSnapshotByID returns the snapshot a cursor was minted from, expired or
	// not: an expired-but-not-yet-cleaned snapshot must keep serving its pages.
	GetSnapshotByID(ctx context.Context, snapshotID string) (*Snapshot, error)
	ListRankingEntries(ctx context.Context, snapshotID string, afterRank, limit int) ([]RankingRow, error)
	// GetRankingEntry returns one user's row in a snapshot, or nil when absent.
	GetRankingEntry(ctx context.Context, snapshotID, userID string) (*RankingRow, error)
	CountRankingEntries(ctx context.Context, snapshotID string) (int, error)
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
	// SnapshotID pins the page: neighbour cursors are minted from it, so a
	// concurrent refresh cannot shift the window mid-read (ADR-012).
	SnapshotID string
	// Total is the snapshot's entry count; it drives the last-page link.
	Total int
	// MyRank is the principal's row in the same snapshot the page read; nil when absent.
	MyRank *RankingRow
}

// ContestQuery filters the contests list.
type ContestQuery struct {
	UserID string
	// Scope is MINE (default, legacy self/staff user_id view) or ALL (site-wide).
	Scope    string
	Platform string
	Phase    string
	Q        string
	From     *time.Time
	To       *time.Time
	Joined   bool
	After    *ContestCursor
	Limit    int
}

// ContestCursor is the keyset position (start_at, id) plus the first page's
// snapshot bucket. Finished selects the half of the C0 order the row came from;
// Snapshot pins the phase cutoff for every continuation page; Filters is the
// digest of the filters that produced the page (empty only for direct callers).
type ContestCursor struct {
	Finished bool
	Snapshot time.Time
	StartAt  time.Time
	ID       string
	Filters  string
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
// read-only projection; nothing in this file can write ojdata (《数据从哪里来》).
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

// ContestAggregateReader is the narrow OJD read port OJI consumes (《代码怎么组织》).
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

// CalendarCursor is the keyset position (start_at, platform, external id) plus
// the first page's snapshot bucket (same contract as ContestCursor).
type CalendarCursor struct {
	Finished   bool
	Snapshot   time.Time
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

// ── contest / participation write path (《数据从哪里来》, 《数据长什么样》) ───────────

// ContestInput is one contest supplied by an ingest/fetch path. EndAt is
// optional; when DurationSeconds > 0 the use case derives
// end_at = start_at + duration and ignores EndAt (the calendar follows the same
// rule, 《数据从哪里来》).
type ContestInput struct {
	Platform          string
	ExternalContestID string
	Name              string
	URL               string
	StartAt           time.Time
	EndAt             *time.Time
	DurationSeconds   int32
	TotalCount        int32
}

// ContestWrite is one normalized contest row handed to ContestWriteRepo: the
// platform enum spelling and end_at have already been resolved by the use case.
type ContestWrite struct {
	Platform          string
	ExternalContestID string
	Name              string
	URL               string
	StartAt           time.Time
	EndAt             *time.Time
	TotalCount        int32
}

// Participation is one user's result in one contest (《数据长什么样》).
// ACCount is always 0 for LeetCode: its public API never exposes per-contest
// solved counts (《数据从哪里来》), so a non-zero value is a 422 semantic error.
type Participation struct {
	UserID     string
	Rank       int32
	ACCount    int32
	TotalCount int32
}

// ContestParticipationRef references one contest by its
// (platform, external_contest_id) unique key instead of the internal uuid, so a
// fetched batch can carry contest metadata and participation rows together.
type ContestParticipationRef struct {
	Platform          string
	ExternalContestID string
	Participation
}

// ContestUpsertInput is one fetched batch. Participations may reference contests
// in Contests or contests already stored; the whole batch commits or rolls back
// in one transaction (《数据从哪里来》).
type ContestUpsertInput struct {
	Contests       []ContestInput
	Participations []ContestParticipationRef
}

// ContestUpsertResult reports the stored contest ids in first-appearance order;
// duplicates inside the batch collapse to the id of their single stored row.
type ContestUpsertResult struct {
	IDs []string
}

// ContestRef is the stable identity of one stored contest.
type ContestRef struct {
	ID                string
	Platform          string
	ExternalContestID string
}

// ContestWriteRepo is the narrow persistence port for the contest write path
// (implemented by internal/ojdata/internal/repo). It resolves the ambient
// transaction from the context, so callers compose batches through tx.Runner.
type ContestWriteRepo interface {
	UpsertContest(ctx context.Context, contest ContestWrite, now time.Time) (string, error)
	UpsertContestParticipation(ctx context.Context, contestID string, participation Participation) error
	ContestRefByID(ctx context.Context, contestID string) (ContestRef, error)
	ContestRefByExternal(ctx context.Context, platform, externalContestID string) (ContestRef, error)
}

// ContestWriter is the narrow cross-domain write port Module exposes for
// OJI/workers (《代码怎么组织》: Writer = Ingest/UpsertContests/UpsertCalendar). It is
// not an HTTP surface. Implementations are idempotent and never delete.
type ContestWriter interface {
	UpsertContests(ctx context.Context, input ContestUpsertInput) (ContestUpsertResult, error)
	UpsertParticipations(ctx context.Context, contestID string, participations []Participation) error
}

// UserSummary is IAM's public user projection. It is an ALIAS, not a copy: IAM
// owns identity, so OJD must not carry a second structurally identical struct
// that can drift (same rule as org/app's iamapp.UserSummary alias).
type UserSummary = iamapp.UserSummary

// UserOrg is ORG's current-organization projection, aliased for the same reason.
type UserOrg = orgapp.Org

// OrgReader loads the current organization of users (implemented by ORG's app
// Reader). The matrix shows class_name only; no PII crosses this port.
type OrgReader interface {
	GetUserOrgs(ctx context.Context, userIDs []string) (map[string]UserOrg, error)
}

// TASK judging read port (《任务》).
//
// TASK decides PROBLEM/COUNT items against OJD facts. It must not read the ojdata
// schema itself (ADR-019), so this domain exposes the two narrow batch reads it
// needs. Both are read-only and never write.

// TaskJudgeSource is the narrow batch read port for TASK's judging engine.
//
// Contract:
//   - One call covers every requested user; callers must never fan out per user.
//   - Empty input returns an empty map without touching the database.
//   - An absent user key means "no matching rows"; callers treat it as an empty
//     set / zero count.
type TaskJudgeSource interface {
	// SolvedKeys returns, per user, the problem keys AC'd on platform. It reads
	// the ojdata.v_solved_problems view only, so ACs earned before a task was
	// assigned still count (《任务》 "布置前 AC 也算").
	SolvedKeys(ctx context.Context, userIDs []string, platform string, keys []string) (map[string]map[string]bool, error)

	// CountDistinctACInWindow returns, per user, the number of distinct
	// (platform, problem_key) ACs inside the half-open window [from, to). It reads
	// ojdata.submissions only and excludes LEETCODE inside SQL because LeetCode is
	// not a valid COUNT option (《任务》).
	CountDistinctACInWindow(ctx context.Context, userIDs []string, from, to time.Time) (map[string]int, error)
}
