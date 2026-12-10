package app

// OJD shared types and ports (08 §1 metrics catalog, 07 §3.6 tables).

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

// SolvedProblem is one deduplicated AC problem.
type SolvedProblem struct {
	Platform    string
	ProblemKey  string
	ProblemName string
	FirstACAt   time.Time
}

// AggregateStat is the lifetime aggregate supplied by aggregate-only platforms.
type AggregateStat struct {
	Platform         string
	TotalAC          int64
	TotalSubmits     int64
	ACSubmits        int64
	RecentLogsSource string
}

// DailyStat is one (platform, Shanghai date) submission count.
type DailyStat struct {
	Platform string
	Date     time.Time
	Submits  int32
}

// IngestInput is one fetched batch for one user/platform (08 §2.5).
type IngestInput struct {
	UserID      string
	Platform    string
	Submissions []NewSubmission
	Aggregate   *AggregateStat
	Daily       []DailyStat
	FullHistory bool // false for aggregate-only platforms (LeetCode)
}

// IngestResult reports what one idempotent run did.
type IngestResult struct {
	Submissions int
	Solved      int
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

// Statistics is the /statistics response projection (08 §1).
type Statistics struct {
	UserID        string
	Period        string
	CareerAC      int64
	PeriodAC      int64
	PeriodSubmits int64
	// PeriodACRate is the 08 §1 AC rate (AC submission rows / period submits);
	// nil when the denominator is zero (JSON null, never a fabricated 0).
	PeriodACRate   *float64
	SolvedProblems int64
	ActiveDays     int64
	LastSubmitAt   *time.Time
	Availability   domain.Availability
}

// PlatformRow is one /statistics/platforms row.
type PlatformRow struct {
	Platform               string
	Bound                  bool
	TotalAC                *int64
	TotalSubmits           *int64
	ACSubmits              *int64
	SubmitHistoryAvailable bool
	DailyACAvailable       bool
	UpdatedAt              *time.Time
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
type IngestRepo interface {
	InsertSubmission(ctx context.Context, userID string, sub NewSubmission) error
	InsertSolvedProblem(ctx context.Context, userID string, solved SolvedProblem) error
	RecomputeHistoryStats(ctx context.Context, userID, platform string) error
	UpsertAggregateStats(ctx context.Context, userID string, stat AggregateStat) error
	UpsertDailyStat(ctx context.Context, userID string, stat DailyStat) error
}

// ReadRepo is the read port.
type ReadRepo interface {
	ListSubmissions(ctx context.Context, query SubmissionQuery) ([]Submission, error)
	GetSubmission(ctx context.Context, id string) (Submission, error)
	CountSolvedProblems(ctx context.Context, userID string) (int64, error)
	CountSolvedByPlatform(ctx context.Context, userID, platform string) (int64, error)
	PlatformStats(ctx context.Context, userID string) ([]PlatformStatRow, error)
	CountPeriodSubmissions(ctx context.Context, userID string, from, to time.Time) (int64, error)
	CountPeriodAC(ctx context.Context, userID string, from, to time.Time) (int64, error)
	CountPeriodACSubmits(ctx context.Context, userID string, from, to time.Time) (int64, error)
	CountPeriodSubmissionsNonLeetCode(ctx context.Context, userID string, from, to time.Time) (int64, error)
	CountActiveDays(ctx context.Context, userID string, from, to time.Time) (int64, error)
	LastSubmitAt(ctx context.Context, userID string) (*time.Time, error)
	ListDailyStats(ctx context.Context, userID string, from, to time.Time) ([]DailyStat, error)
	AggregateSubmitDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error)
	AggregateACDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error)
}

// PlatformStatRow is a stored platform_stats row.
type PlatformStatRow struct {
	Platform         string
	TotalAC          int64
	TotalSubmits     int64
	ACSubmits        int64
	RecentLogsSource string
	UpdatedAt        time.Time
}

// Clock is the injectable time source (platform/clock).
type Clock interface{ Now() time.Time }

// IDGenerator mints UUIDv7 ids (platform/ids).
type IDGenerator interface{ NewID() (string, error) }
