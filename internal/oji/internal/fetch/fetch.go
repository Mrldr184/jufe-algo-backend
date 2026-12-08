// Package fetch defines the shared contract between the OJI sync worker and the
// server-side platform fetchers (CodeForces, AtCoder, NowCoder, LeetCode).
//
// A Fetcher is a pure HTTP reader for one OJ: it never opens a database, never
// enqueues a job and never writes ojdata. The OJI worker passes the returned
// Batch to OJD ingest inside the same database transaction that advances
// oj.sync_jobs, so re-running a fetch must produce the same batch (ingest is
// idempotent through uniqueness/upsert).
//
// Contract:
//   - Submission.ProblemKey is already canonical (ojkit.CanonicalKey), so OJD
//     uniqueness is decided at the fetch boundary (ADR-018);
//   - Submission.Verdict is the platform's raw verdict ("OK", "AC",
//     "WRONG_ANSWER", ...). OJD normalizes it, so fetchers must not rewrite it;
//   - Batch.Solved is derived from the submissions present in this batch. On an
//     incremental fetch it only covers the fetched window; OJD still rebuilds
//     solved history from the stored submissions;
//   - FullHistory is true for platforms whose API exposes the complete
//     submission history and false for aggregate-only platforms (LeetCode).
package fetch

import (
	"context"
	"net/http"
	"sort"
	"time"
)

// Submission is one real, fetched submission. It is never a synthetic row.
type Submission struct {
	ExternalSubmitID string
	ProblemKey       string
	ProblemName      string
	Verdict          string
	Language         string
	ContestID        string
	SubmittedAt      time.Time
}

// SolvedProblem is one deduplicated accepted problem seen in a batch.
type SolvedProblem struct {
	ProblemKey  string
	ProblemName string
	FirstACAt   time.Time
}

// Aggregate is the lifetime summary supplied by aggregate-only platforms.
type Aggregate struct {
	TotalAC          int64
	TotalSubmits     int64
	ACSubmits        int64
	RecentLogsSource string
}

// DailyStat is one Shanghai-local calendar day submission count.
type DailyStat struct {
	Date    time.Time
	Submits int32
}

// Batch is one fetched user/platform snapshot.
type Batch struct {
	Platform    string
	Submissions []Submission
	Solved      []SolvedProblem
	Aggregate   *Aggregate
	Daily       []DailyStat
	FullHistory bool
}

// Request is one fetch instruction from the sync worker.
//
// Username is the platform handle exactly as bound. NeedAll forces a full
// history rebuild. SinceSubmitID is the platform-specific incremental
// checkpoint: CodeForces stores the newest already-ingested submission id
// (decimal), AtCoder stores the newest submission epoch second (the API's
// from_second checkpoint). An empty value means "no checkpoint yet".
type Request struct {
	Username      string
	NeedAll       bool
	SinceSubmitID string
}

// Fetcher is one platform's server-side submission fetcher.
type Fetcher interface {
	// Platform returns the canonical PascalCase platform name stored by OJD.
	Platform() string
	// Fetch pulls the user's submissions; it must return only real rows.
	Fetch(ctx context.Context, req Request) (Batch, error)
}

// HTTPDoer is the subset of *http.Client a fetcher needs, so tests and workers
// can inject a custom transport without a real network.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// DeriveSolved returns one SolvedProblem per accepted ProblemKey, keeping the
// earliest accepted submission of the batch. The result is sorted by FirstACAt
// and then by key so identical remote data always yields an identical batch.
//
// accepted decides what "accepted" means for the platform (CodeForces "OK",
// AtCoder "AC", ...); OJD re-derives solved history from submissions anyway,
// so this helper only serves the batch contract and fixture assertions.
func DeriveSolved(submissions []Submission, accepted func(verdict string) bool) []SolvedProblem {
	solved := make([]SolvedProblem, 0)
	positions := make(map[string]int)
	for _, sub := range submissions {
		if !accepted(sub.Verdict) {
			continue
		}
		if index, ok := positions[sub.ProblemKey]; ok {
			if sub.SubmittedAt.Before(solved[index].FirstACAt) {
				solved[index].FirstACAt = sub.SubmittedAt
			}
			continue
		}
		positions[sub.ProblemKey] = len(solved)
		solved = append(solved, SolvedProblem{
			ProblemKey:  sub.ProblemKey,
			ProblemName: sub.ProblemName,
			FirstACAt:   sub.SubmittedAt,
		})
	}
	sort.SliceStable(solved, func(i, j int) bool {
		if solved[i].FirstACAt.Equal(solved[j].FirstACAt) {
			return solved[i].ProblemKey < solved[j].ProblemKey
		}
		return solved[i].FirstACAt.Before(solved[j].FirstACAt)
	})
	return solved
}
