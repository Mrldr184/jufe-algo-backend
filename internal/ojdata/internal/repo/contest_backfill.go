package repo

// Contest backfill adapter (08 §2.16): maps the candidate/insert queries onto
// app.ContestBackfillRepo.
//
// Candidates are read-only projections. The insert is a guarded insert
// (ON CONFLICT DO NOTHING), so a replay — or a concurrent calendar projection —
// never overwrites a stored contest row; the participation statement is a
// derived upsert whose CASE guard keeps an existing non-zero rank.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// ListCalendarContestCandidates returns calendar rows with no contests row yet.
func (r *Repo) ListCalendarContestCandidates(ctx context.Context) ([]app.CalendarContestCandidate, error) {
	rows, err := r.queriesFor(ctx).ListCalendarContestCandidates(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list calendar contest candidates: %w", err)
	}
	out := make([]app.CalendarContestCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.CalendarContestCandidate{
			Platform: row.Platform, ExternalContestID: row.ExternalContestID,
			Title: row.Title, URL: row.Url, StartAt: row.StartAt, EndAt: row.EndAt,
		})
	}
	return out, nil
}

// ListSubmissionContestCandidates returns one row per (platform, contest_id) group
// that no stored contest covers yet.
func (r *Repo) ListSubmissionContestCandidates(ctx context.Context) ([]app.SubmissionContestCandidate, error) {
	rows, err := r.queriesFor(ctx).ListSubmissionContestCandidates(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list submission contest candidates: %w", err)
	}
	out := make([]app.SubmissionContestCandidate, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.SubmissionContestCandidate{
			Platform: row.Platform, ExternalContestID: row.ContestID,
			CalendarTitle: row.CalendarTitle, CalendarURL: row.CalendarUrl,
			CalendarStartAt: utcPtr(row.CalendarStartAt), CalendarEndAt: utcPtr(row.CalendarEndAt),
			FirstSubmitAt: row.FirstSubmitAt, LastSubmitAt: row.LastSubmitAt,
			ProblemCount: row.ProblemCount,
		})
	}
	return out, nil
}

// InsertContestIfAbsent inserts one contest row unless its unique key exists.
func (r *Repo) InsertContestIfAbsent(ctx context.Context, contest app.ContestWrite, now time.Time) (bool, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return false, fmt.Errorf("ojdata: generate contest id: %w", err)
	}
	var endAt *time.Time
	if contest.EndAt != nil {
		utc := contest.EndAt.UTC()
		endAt = &utc
	}
	inserted, err := r.queriesFor(ctx).InsertContestIfAbsent(ctx, ojdatarepo.InsertContestIfAbsentParams{
		ID: id, Platform: contest.Platform, ExternalContestID: contest.ExternalContestID,
		Name: contest.Name, Url: contest.URL, StartAt: contest.StartAt.UTC(), EndAt: endAt,
		TotalCount: contest.TotalCount, NowAt: now.UTC(),
	})
	if err != nil {
		return false, fmt.Errorf("ojdata: insert contest if absent: %w", err)
	}
	return inserted > 0, nil
}

// BackfillContestParticipations derives participation rows from stored submissions.
func (r *Repo) BackfillContestParticipations(ctx context.Context) (int64, error) {
	affected, err := r.queriesFor(ctx).BackfillContestParticipations(ctx)
	if err != nil {
		return 0, fmt.Errorf("ojdata: backfill contest participations: %w", err)
	}
	return affected, nil
}

// utcPtr normalizes an optional instant to UTC.
func utcPtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}
