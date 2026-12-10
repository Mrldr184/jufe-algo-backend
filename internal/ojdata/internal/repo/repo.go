// Package repo adapts sqlc-generated ojdata queries to the OJD app ports.
//
// It owns the ojdata schema (ADR-007). Every call is tx-aware: the ambient pgx.Tx
// is resolved from the context, so the ingest use case can compose writes into
// one transaction without passing a tx explicitly (03 §1.2).
package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// Repo implements app.IngestRepo and app.ReadRepo on iam schema tables.
type Repo struct {
	pool    *pgxpool.Pool
	queries *ojdatarepo.Queries
}

// New builds the repository around a pgx pool.
func New(pool *pgxpool.Pool) *Repo {
	return &Repo{pool: pool, queries: ojdatarepo.New(pool)}
}

// queriesFor returns the sqlc handle bound to the ambient tx, or the pool.
func (r *Repo) queriesFor(ctx context.Context) *ojdatarepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojdatarepo.New(ambient)
	}
	return r.queries
}

// ── writes ────────────────────────────────────────────────────────────

// InsertSubmission inserts one real submission (conflict = replay, no-op).
func (r *Repo) InsertSubmission(ctx context.Context, userID string, sub app.NewSubmission) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("ojdata: generate submission id: %w", err)
	}
	params := ojdatarepo.InsertSubmissionParams{
		ID: id, UserID: uid, Platform: sub.Platform,
		ExternalSubmitID: sub.ExternalSubmitID, ProblemKey: sub.ProblemKey,
		ProblemName: sub.ProblemName, Verdict: sub.Verdict,
		Language: sub.Language, SubmittedAt: sub.SubmittedAt.UTC(),
		ContestID: sub.ContestID,
	}
	if err := r.queriesFor(ctx).InsertSubmission(ctx, params); err != nil {
		return fmt.Errorf("ojdata: insert submission: %w", err)
	}
	return nil
}

// InsertSolvedProblem inserts one deduplicated AC (conflict = no-op).
func (r *Repo) InsertSolvedProblem(ctx context.Context, userID string, solved app.SolvedProblem) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	if err := r.queriesFor(ctx).InsertSolvedProblem(ctx, ojdatarepo.InsertSolvedProblemParams{
		UserID: uid, Platform: solved.Platform, ProblemKey: solved.ProblemKey,
		ProblemName: solved.ProblemName, FirstAcAt: solved.FirstACAt.UTC(),
	}); err != nil {
		return fmt.Errorf("ojdata: insert solved problem: %w", err)
	}
	return nil
}

// RecomputeHistoryStats rewrites absolute counters from the stored rows, which
// makes a replayed ingest produce exactly the same values (idempotency).
func (r *Repo) RecomputeHistoryStats(ctx context.Context, userID, platform string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	if err := r.queriesFor(ctx).RecomputeHistoryStats(ctx, ojdatarepo.RecomputeHistoryStatsParams{
		UserID: uid, Platform: platform,
	}); err != nil {
		return fmt.Errorf("ojdata: recompute stats: %w", err)
	}
	return nil
}

// UpsertAggregateStats applies GREATEST so a replay never shrinks totals.
func (r *Repo) UpsertAggregateStats(ctx context.Context, userID string, stat app.AggregateStat) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	if err := r.queriesFor(ctx).UpsertAggregateStats(ctx, ojdatarepo.UpsertAggregateStatsParams{
		UserID: uid, Platform: stat.Platform, TotalAc: stat.TotalAC,
		TotalSubmits: stat.TotalSubmits, AcSubmits: stat.ACSubmits,
		RecentLogsSource: optionalText(stat.RecentLogsSource),
	}); err != nil {
		return fmt.Errorf("ojdata: upsert aggregate stats: %w", err)
	}
	return nil
}

// UpsertDailyStat applies GREATEST per day (idempotent replay).
func (r *Repo) UpsertDailyStat(ctx context.Context, userID string, stat app.DailyStat) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	if err := r.queriesFor(ctx).UpsertPlatformDailyStat(ctx, ojdatarepo.UpsertPlatformDailyStatParams{
		UserID: uid, Platform: stat.Platform,
		StatDate: dateOnly(stat.Date), Submits: stat.Submits,
	}); err != nil {
		return fmt.Errorf("ojdata: upsert daily stat: %w", err)
	}
	return nil
}

// ── reads ─────────────────────────────────────────────────────────────

// ListSubmissions returns one keyset page ordered by (submitted_at, id) DESC.
func (r *Repo) ListSubmissions(ctx context.Context, query app.SubmissionQuery) ([]app.Submission, error) {
	uid, err := uuid.Parse(query.UserID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	params := ojdatarepo.ListSubmissionsParams{
		UserID: uid, Platform: optionalText(query.Platform),
		Verdict: optionalText(query.Verdict), ContestID: optionalText(query.ContestID),
		FromAt: query.From, ToAt: query.To, RowLimit: int32(query.Limit),
	}
	if query.CursorAt != nil && query.CursorID != "" {
		cursorID, err := uuid.Parse(query.CursorID)
		if err != nil {
			return nil, domain.ErrInvalidRange
		}
		params.CursorAt = query.CursorAt
		params.CursorID = &cursorID
	}
	rows, err := r.queriesFor(ctx).ListSubmissions(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list submissions: %w", err)
	}
	out := make([]app.Submission, 0, len(rows))
	for _, row := range rows {
		out = append(out, submissionFromRow(row))
	}
	return out, nil
}

// GetSubmission loads one submission row (pgx.ErrNoRows -> domain not found).
func (r *Repo) GetSubmission(ctx context.Context, id string) (app.Submission, error) {
	sid, err := uuid.Parse(id)
	if err != nil {
		return app.Submission{}, domain.ErrSubmissionNotFound
	}
	row, err := r.queriesFor(ctx).GetSubmission(ctx, sid)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Submission{}, domain.ErrSubmissionNotFound
	}
	if err != nil {
		return app.Submission{}, fmt.Errorf("ojdata: get submission: %w", err)
	}
	return submissionFromRow(row), nil
}

// CountSolvedProblems counts the user's deduplicated solved rows.
func (r *Repo) CountSolvedProblems(ctx context.Context, userID string) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountSolvedProblems(ctx, uid)
}

// CountSolvedByPlatform counts solved rows for one platform.
func (r *Repo) CountSolvedByPlatform(ctx context.Context, userID, platform string) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountSolvedProblemsByPlatform(ctx, ojdatarepo.CountSolvedProblemsByPlatformParams{
		UserID: uid, Platform: platform,
	})
}

// PlatformStats returns the user's stored per-platform counters.
func (r *Repo) PlatformStats(ctx context.Context, userID string) ([]app.PlatformStatRow, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).GetPlatformStats(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: platform stats: %w", err)
	}
	out := make([]app.PlatformStatRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.PlatformStatRow{
			Platform: row.Platform, TotalAC: row.TotalAc, TotalSubmits: row.TotalSubmits,
			ACSubmits: row.AcSubmits, RecentLogsSource: textOrEmpty(row.RecentLogsSource),
			UpdatedAt: row.UpdatedAt,
		})
	}
	return out, nil
}

// CountPeriodSubmissions counts stored submission rows in [from, to).
func (r *Repo) CountPeriodSubmissions(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountPeriodSubmissions(ctx, ojdatarepo.CountPeriodSubmissionsParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
}

// CountPeriodAC counts distinct (platform, key) ACs, excluding LeetCode.
func (r *Repo) CountPeriodAC(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountPeriodAC(ctx, ojdatarepo.CountPeriodACParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
}

// CountPeriodACSubmits counts AC submission rows (period_ac_rate numerator, 08 §1).
func (r *Repo) CountPeriodACSubmits(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountPeriodACSubmits(ctx, ojdatarepo.CountPeriodACSubmitsParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
}

// CountPeriodSubmissionsNonLeetCode counts submission rows excluding LeetCode
// (period_ac_rate denominator, 08 §1: same source as the numerator).
func (r *Repo) CountPeriodSubmissionsNonLeetCode(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountPeriodSubmissionsNonLeetCode(ctx, ojdatarepo.CountPeriodSubmissionsNonLeetCodeParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
}

// CountActiveDays counts distinct Shanghai days with submissions.
func (r *Repo) CountActiveDays(ctx context.Context, userID string, from, to time.Time) (int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return 0, domain.ErrForbiddenView
	}
	return r.queriesFor(ctx).CountActiveDays(ctx, ojdatarepo.CountActiveDaysParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
}

// LastSubmitAt returns the newest submission instant, or nil.
func (r *Repo) LastSubmitAt(ctx context.Context, userID string) (*time.Time, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	value, err := r.queriesFor(ctx).LastSubmitAt(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ojdata: last submit: %w", err)
	}
	utc := value.UTC()
	return &utc, nil
}

// ListDailyStats returns aggregate daily rows for the Shanghai date range.
func (r *Repo) ListDailyStats(ctx context.Context, userID string, from, to time.Time) ([]app.DailyStat, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).ListDailyStats(ctx, ojdatarepo.ListDailyStatsParams{
		UserID: uid, FromDate: dateOnly(from), ToDate: dateOnly(to),
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: list daily stats: %w", err)
	}
	out := make([]app.DailyStat, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.DailyStat{Platform: row.Platform, Date: row.StatDate, Submits: row.Submits})
	}
	return out, nil
}

// AggregateSubmitDays groups submissions per Shanghai day.
func (r *Repo) AggregateSubmitDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).AggregateSubmitDays(ctx, ojdatarepo.AggregateSubmitDaysParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: aggregate submit days: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[dayKey(row.StatDate)] = row.Cnt
	}
	return out, nil
}

// AggregateACDays groups distinct AC problems per Shanghai day (no LeetCode).
func (r *Repo) AggregateACDays(ctx context.Context, userID string, from, to time.Time) (map[string]int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).AggregateACDays(ctx, ojdatarepo.AggregateACDaysParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: aggregate ac days: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[dayKey(row.StatDate)] = row.Cnt
	}
	return out, nil
}

// submissionFromRow maps a generated submission row.
func submissionFromRow(row ojdatarepo.OjdataSubmission) app.Submission {
	return app.Submission{
		ID: row.ID.String(), UserID: row.UserID.String(), Platform: row.Platform,
		ExternalSubmitID: row.ExternalSubmitID, ProblemKey: row.ProblemKey,
		ProblemName: row.ProblemName, Verdict: row.Verdict, Language: row.Language,
		SubmittedAt: row.SubmittedAt, ContestID: row.ContestID, CreatedAt: row.CreatedAt,
	}
}

// dayKey formats a Shanghai date for the heatmap map.
func dayKey(t time.Time) string { return t.In(domain.Shanghai).Format("2006-01-02") }

// dateOnly drops the time part for a DATE column argument.
func dateOnly(t time.Time) time.Time {
	local := t.In(domain.Shanghai)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// optionalText maps "" to SQL NULL.
func optionalText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// textOrEmpty maps SQL NULL to "".
func textOrEmpty(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}
