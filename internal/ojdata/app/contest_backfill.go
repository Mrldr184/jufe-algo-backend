package app

// Contest backfill job (08 §2.16「参赛记录来源」).
//
// The read path only needs rows in ojdata.contests / ojdata.contest_participations;
// this use case is the production writer that fills them from data the platform
// already owns:
//
//  1. platform calendar (contest_calendar) is projected into contests;
//  2. historical submissions (submissions.contest_id) infer the contests that the
//     calendar never carried;
//  3. every user's submissions fill contest_participations (AC = distinct AC,
//     total = distinct submitted problems — an approximation when the official
//     problem count is unknown).
//
// The order is the write-priority policy: calendar rows are materialized first, so
// an inferred contest always picks the calendar title/times when one exists. Both
// insert paths are ON CONFLICT DO NOTHING and never overwrite a stored row, so the
// job can never replace a real contest name (or a future official writer's data);
// the participation upsert keeps an existing non-zero rank.
//
// Idempotency: every statement is an upsert or a guarded insert, so replaying the
// job converges to the same rows and implements 「全部比赛」= 赛历投影 ∪ 提交反推
// (05 P2) without deleting anything.

import (
	"context"
	"fmt"
	"math"
	"time"
)

// ContestBackfillRepo is the persistence port of the backfill job (implemented by
// internal/ojdata/internal/repo). It resolves the ambient transaction from ctx.
type ContestBackfillRepo interface {
	ListCalendarContestCandidates(ctx context.Context) ([]CalendarContestCandidate, error)
	ListSubmissionContestCandidates(ctx context.Context) ([]SubmissionContestCandidate, error)
	// InsertContestIfAbsent inserts one contest row unless (platform,
	// external_contest_id) already exists; it reports whether a row was inserted.
	InsertContestIfAbsent(ctx context.Context, contest ContestWrite, now time.Time) (bool, error)
	// BackfillContestParticipations derives participation rows from stored
	// submissions and reports how many rows were inserted or updated.
	BackfillContestParticipations(ctx context.Context) (int64, error)
}

// CalendarContestCandidate is one calendar row that has no contests row yet.
type CalendarContestCandidate struct {
	Platform          string
	ExternalContestID string
	Title             string
	URL               string
	StartAt           time.Time
	EndAt             time.Time
}

// SubmissionContestCandidate is one (platform, contest_id) group derived from
// stored submissions. Calendar fields are set when the calendar already knows the
// contest; otherwise the use case synthesizes a name and uses the submission
// span as the contest window.
type SubmissionContestCandidate struct {
	Platform          string
	ExternalContestID string
	CalendarTitle     string
	CalendarURL       string
	CalendarStartAt   *time.Time
	CalendarEndAt     *time.Time
	FirstSubmitAt     time.Time
	LastSubmitAt      time.Time
	ProblemCount      int64
}

// ContestBackfillRun reports what one pass actually wrote.
type ContestBackfillRun struct {
	// Projected is the number of contests materialized from the calendar.
	Projected int64
	// Inferred is the number of contests inferred from submissions.
	Inferred int64
	// Participations is the number of participation rows inserted or updated.
	Participations int64
}

// ContestBackfillService fills ojdata.contests / contest_participations from the
// calendar and the stored submissions (08 §2.16).
type ContestBackfillService struct {
	repo  ContestBackfillRepo
	tx    TxRunner
	clock Clock
}

// NewContestBackfillService builds the contest backfill use case.
func NewContestBackfillService(repo ContestBackfillRepo, tx TxRunner, clock Clock) *ContestBackfillService {
	return &ContestBackfillService{repo: repo, tx: tx, clock: clock}
}

// Run performs one idempotent backfill pass in a single transaction.
func (s *ContestBackfillService) Run(ctx context.Context) (ContestBackfillRun, error) {
	var run ContestBackfillRun
	now := s.clock.Now().UTC()
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		projected, err := s.projectCalendar(txCtx, now)
		if err != nil {
			return err
		}
		inferred, err := s.inferFromSubmissions(txCtx, now)
		if err != nil {
			return err
		}
		participations, err := s.repo.BackfillContestParticipations(txCtx)
		if err != nil {
			return fmt.Errorf("ojdata: backfill contest participations: %w", err)
		}
		run = ContestBackfillRun{Projected: projected, Inferred: inferred, Participations: participations}
		return nil
	})
	if err != nil {
		return ContestBackfillRun{}, err
	}
	return run, nil
}

// projectCalendar materializes calendar rows that have no contests row yet.
func (s *ContestBackfillService) projectCalendar(ctx context.Context, now time.Time) (int64, error) {
	candidates, err := s.repo.ListCalendarContestCandidates(ctx)
	if err != nil {
		return 0, fmt.Errorf("ojdata: list calendar contest candidates: %w", err)
	}
	var inserted int64
	for _, candidate := range candidates {
		endAt := candidate.EndAt.UTC()
		write := ContestWrite{
			Platform:          candidate.Platform,
			ExternalContestID: candidate.ExternalContestID,
			Name:              candidate.Title,
			URL:               candidate.URL,
			StartAt:           candidate.StartAt.UTC(),
			EndAt:             &endAt,
			TotalCount:        0, // the calendar carries no problem count
		}
		ok, err := s.repo.InsertContestIfAbsent(ctx, write, now)
		if err != nil {
			return inserted, fmt.Errorf("ojdata: project calendar contest %s/%s: %w",
				candidate.Platform, candidate.ExternalContestID, err)
		}
		if ok {
			inserted++
		}
	}
	return inserted, nil
}

// inferFromSubmissions materializes one contest per submission contest_id group
// that neither the calendar nor a previous pass has stored.
func (s *ContestBackfillService) inferFromSubmissions(ctx context.Context, now time.Time) (int64, error) {
	candidates, err := s.repo.ListSubmissionContestCandidates(ctx)
	if err != nil {
		return 0, fmt.Errorf("ojdata: list submission contest candidates: %w", err)
	}
	var inserted int64
	for _, candidate := range candidates {
		write := submissionContestWrite(candidate)
		ok, err := s.repo.InsertContestIfAbsent(ctx, write, now)
		if err != nil {
			return inserted, fmt.Errorf("ojdata: infer contest %s/%s: %w",
				candidate.Platform, candidate.ExternalContestID, err)
		}
		if ok {
			inserted++
		}
	}
	return inserted, nil
}

// submissionContestWrite builds the contest row for one submission group:
// calendar metadata wins over the submission-derived approximation.
func submissionContestWrite(candidate SubmissionContestCandidate) ContestWrite {
	name := candidate.CalendarTitle
	if name == "" {
		name = syntheticContestName(candidate.Platform, candidate.ExternalContestID)
	}
	startAt := candidate.FirstSubmitAt
	if candidate.CalendarStartAt != nil {
		startAt = *candidate.CalendarStartAt
	}
	endAt := candidate.LastSubmitAt
	if candidate.CalendarEndAt != nil {
		endAt = *candidate.CalendarEndAt
	}
	start := startAt.UTC()
	end := endAt.UTC()
	return ContestWrite{
		Platform:          candidate.Platform,
		ExternalContestID: candidate.ExternalContestID,
		Name:              name,
		URL:               candidate.CalendarURL,
		StartAt:           start,
		EndAt:             &end,
		TotalCount:        int32Clamp(candidate.ProblemCount),
	}
}

// contestPlatformLabels maps the stored platform enum to the display spelling used
// in synthesized names (only for contests the calendar never carried).
var contestPlatformLabels = map[string]string{
	"CODEFORCES": "Codeforces",
	"ATCODER":    "AtCoder",
	"NOWCODER":   "NowCoder",
	"LUOGU":      "洛谷",
	"QOJ":        "QOJ",
	"LEETCODE":   "力扣",
}

// syntheticContestName is the approximation shown when no calendar title exists,
// e.g. "AtCoder abc380". It is deterministic so replays never rewrite a name.
func syntheticContestName(platform, externalContestID string) string {
	label := contestPlatformLabels[platform]
	if label == "" {
		label = platform
	}
	return label + " " + externalContestID
}

// int32Clamp narrows an aggregate count without wrapping.
func int32Clamp(value int64) int32 {
	if value > math.MaxInt32 {
		return math.MaxInt32
	}
	if value < 0 {
		return 0
	}
	return int32(value)
}
