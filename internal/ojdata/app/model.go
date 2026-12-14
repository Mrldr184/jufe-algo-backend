package app

// OJD shared types and ports (《统计怎么算》 metrics catalog, 《数据长什么样》 tables).

import (
	"context"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
)

// Submission is one real fetched submission (never synthetic).
type Submission struct {
	ID               string
	UserID           string
	Platform         string
	ExternalSubmitID string
	ProblemKey       string
	ProblemName      string
	Verdict          string
	Language         string
	SubmittedAt      time.Time
	ContestID        string
	CreatedAt        time.Time
}

// NewSubmission is the ingest payload for one submission.
type NewSubmission struct {
	Platform         string
	ExternalSubmitID string
	ProblemKey       string
	ProblemName      string
	Verdict          string // already normalized
	Language         string
	SubmittedAt      time.Time
	ContestID        string
}

// AggregateStat is the lifetime aggregate observation supplied by
// aggregate-only platforms (LeetCode). ObservedAt is set by the ingest use case
// from the server clock; each observation is appended, never overwritten.
type AggregateStat struct {
	Platform         string
	ObservedAt       time.Time
	TotalAC          int64
	TotalSubmits     int64
	ACSubmits        int64
	RecentLogsSource string
}

// IngestInput is one fetched batch for one user/platform (《班级与名单》).
type IngestInput struct {
	UserID      string
	Platform    string
	Submissions []NewSubmission
	Aggregate   *AggregateStat
	FullHistory bool // false for aggregate-only platforms (LeetCode)
}

// IngestResult reports what one idempotent run did.
type IngestResult struct {
	Submissions int
	Aggregate   bool
}

// SubmissionQuery filters the submissions list (keyset pagination).
type SubmissionQuery struct {
	UserID    string
	Platform  string
	Verdict   string
	ContestID string
	From      *time.Time
	To        *time.Time
	CursorAt  *time.Time
	CursorID  string
	Limit     int
}

// Totals is the three-metric triple (《统计怎么算》): 已解决题数 / AC 次数 / 提交次数.
type Totals struct {
	Solved    int64
	ACSubmits int64
	Submits   int64
}

// Statistics is the /statistics response projection (《统计怎么算》).
//
// The three metrics belong to the requested period: CAREER sums the
// v_platform_totals view (LeetCode included); a windowed period counts the
// submission rows inside the window, so LeetCode never participates (《统计怎么算》).
type Statistics struct {
	UserID         string
	Period         string
	SolvedProblems int64
	ACSubmits      int64
	Submits        int64
	ActiveDays     int64
	LastSubmitAt   *time.Time
	Availability   domain.Availability
}

// PlatformRow is one /statistics/platforms row.
//
// Bound comes from OJI's binding relation, never from "a totals row exists":
// a bound platform always carries the three numbers (0 when it has no facts
// yet); an unbound platform leaves them null. ObservedAt is the latest snapshot
// instant and only aggregate-only platforms (LeetCode) ever have one.
//
// PreviousObservedAt / PreviousSolved / Delta24H are the 24h delta triple: the
// newest snapshot at or before now-24h, its career solved count, and the
// difference against the current solved count. All three stay nil when there is
// no baseline snapshot — "no baseline" is never reported as 0.
type PlatformRow struct {
	Platform               string
	Bound                  bool
	Solved                 *int64
	ACSubmits              *int64
	Submits                *int64
	SubmitHistoryAvailable bool
	DailyACAvailable       bool
	ObservedAt             *time.Time
	PreviousObservedAt     *time.Time
	PreviousSolved         *int64
	Delta24H               *int64
}

// Heatmap is the /statistics/heatmap response projection.
type Heatmap struct {
	From         time.Time
	To           time.Time
	Mode         string
	Days         []domain.DayCount
	TotalSubmits int64
	TotalAC      *int64
	Availability domain.Availability
}

// ResolveItem is one problems/resolve result (pure ojkit parsing, no DB).
type ResolveItem struct {
	Input       string
	Platform    string
	ProblemKey  *string
	ProblemName *string
	URL         *string
	Recognized  bool
}

// Principal is the authenticated caller for read authorization.
type Principal struct {
	UserID string
	Role   string
}

// TxRunner runs writes in one transaction (platform/db.DB).
type TxRunner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}

// IngestRepo is the write port (implementation: internal/ojdata/internal/repo).
//
// Two fact writes only: submission rows (complete-history platforms) and snapshot
// rows (aggregate-only platforms). There is no "recompute aggregate" method.
// Submission writes are upserts in one direction: a row stored while the platform
// was still judging (UNKNOWN) may be corrected to its final verdict once; a final
// verdict is never overwritten (《数据从哪里来》).
type IngestRepo interface {
	InsertSubmission(ctx context.Context, userID string, sub NewSubmission) error
	InsertPlatformSnapshot(ctx context.Context, userID string, stat AggregateStat) error
}

// ReadRepo is the read port. Every metric read goes through the ojdata views
// (v_platform_totals / v_solved_problems); there is no stored aggregate.
type ReadRepo interface {
	ListSubmissions(ctx context.Context, query SubmissionQuery) ([]Submission, error)
	GetSubmission(ctx context.Context, id string) (Submission, error)
	// CareerTotals is the one SUM over v_platform_totals for the user.
	CareerTotals(ctx context.Context, userID string) (Totals, error)
	// PeriodTotals counts the submission rows inside [from, to) (LeetCode excluded).
	PeriodTotals(ctx context.Context, userID string, from, to time.Time) (Totals, error)
	// PlatformStats projects one row per platform that has view rows.
	PlatformStats(ctx context.Context, userID string) ([]PlatformStatRow, error)
	// PlatformSnapshotTimes returns the latest observation instant per platform.
	PlatformSnapshotTimes(ctx context.Context, userID string) (map[string]time.Time, error)
	// PlatformSnapshotBaselines returns, per platform, the newest observation at or
	// before atOrBefore together with the lifetime solved count it carried.
	PlatformSnapshotBaselines(ctx context.Context, userID string, atOrBefore time.Time) (map[string]SnapshotBaseline, error)
	CountActiveDays(ctx context.Context, userID string, from, to time.Time) (int64, error)
	LastSubmitAt(ctx context.Context, userID string) (*time.Time, error)
	AggregateSubmitDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error)
	AggregateACDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error)
}

// BoundPlatformSource reports which OJ platforms a user has bound. OJI owns the
// oj schema, so OJD consumes this narrow port instead of reading
// oj.platform_accounts itself (ADR-019).
type BoundPlatformSource interface {
	ListBoundPlatforms(ctx context.Context, userID string) ([]string, error)
}

// SnapshotBaseline is one platform's comparison point for the 24h delta: the
// newest snapshot at or before the cutoff and the lifetime solved it observed.
type SnapshotBaseline struct {
	ObservedAt time.Time
	Solved     int64
}

// PlatformStatRow is one platform row projected from v_platform_totals.
type PlatformStatRow struct {
	Platform  string
	Solved    int64
	ACSubmits int64
	Submits   int64
}

// Clock is the injectable time source (platform/clock).
type Clock interface{ Now() time.Time }

// IDGenerator mints UUIDv7 ids (platform/ids).
type IDGenerator interface{ NewID() (string, error) }
