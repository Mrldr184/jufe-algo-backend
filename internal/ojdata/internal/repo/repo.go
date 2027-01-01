// Package repo adapts sqlc-generated ojdata queries to the OJD app ports.
//
// It owns the ojdata schema (ADR-007). Every call is tx-aware: the ambient pgx.Tx
// is resolved from the context, so the ingest use case can compose writes into
// one transaction without passing a tx explicitly (《代码怎么组织》).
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

// InsertSubmission inserts one real submission. A conflict is a replay (no-op), with
// one exception: a row stored as UNKNOWN while the platform was still judging is
// corrected to its final verdict on a later fetch (《数据从哪里来》). A final verdict is
// never overwritten, so a flaky or downgraded upstream payload cannot revert it.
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

// InsertPlatformSnapshot records one lifetime aggregate observation. A replay with
// the same observed_at is merged per column with GREATEST (a same-instant larger
// observation is never swallowed); later observations are kept and the view takes
// max, so totals never shrink (《统计怎么算》 保序约束).
func (r *Repo) InsertPlatformSnapshot(ctx context.Context, userID string, stat app.AggregateStat) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	if err := r.queriesFor(ctx).InsertPlatformSnapshot(ctx, ojdatarepo.InsertPlatformSnapshotParams{
		UserID: uid, Platform: stat.Platform, ObservedAt: stat.ObservedAt.UTC(),
		TotalAc: stat.TotalAC, AcSubmits: stat.ACSubmits, TotalSubmits: stat.TotalSubmits,
		RecentLogsSource: optionalText(stat.RecentLogsSource),
	}); err != nil {
		return fmt.Errorf("ojdata: insert platform snapshot: %w", err)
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

// CareerTotals is the one SUM over v_platform_totals (《数据从哪里来》).
func (r *Repo) CareerTotals(ctx context.Context, userID string) (app.Totals, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return app.Totals{}, domain.ErrForbiddenView
	}
	row, err := r.queriesFor(ctx).CareerTotals(ctx, uid)
	if err != nil {
		return app.Totals{}, fmt.Errorf("ojdata: career totals: %w", err)
	}
	return app.Totals{Solved: row.Solved, ACSubmits: row.AcSubmits, Submits: row.Submits}, nil
}

// PeriodTotals counts the submission rows inside [from, to) (LeetCode excluded).
func (r *Repo) PeriodTotals(ctx context.Context, userID string, from, to time.Time) (app.Totals, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return app.Totals{}, domain.ErrForbiddenView
	}
	row, err := r.queriesFor(ctx).PeriodTotals(ctx, ojdatarepo.PeriodTotalsParams{
		UserID: uid, FromAt: from, ToAt: to,
	})
	if err != nil {
		return app.Totals{}, fmt.Errorf("ojdata: period totals: %w", err)
	}
	return app.Totals{Solved: row.Solved, ACSubmits: row.AcSubmits, Submits: row.Submits}, nil
}

// PlatformStats projects the user's per-platform totals from the view.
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
			Platform: row.Platform, Solved: row.Solved,
			ACSubmits: row.AcSubmits, Submits: row.Submits,
		})
	}
	return out, nil
}

// PlatformSnapshotTimes returns the latest observation instant per platform.
func (r *Repo) PlatformSnapshotTimes(ctx context.Context, userID string) (map[string]time.Time, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).ListPlatformSnapshotTimes(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: platform snapshot times: %w", err)
	}
	out := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		out[row.Platform] = row.ObservedAt
	}
	return out, nil
}

// PlatformSnapshotBaselines returns each platform's newest observation at or
// before atOrBefore, with the solved count that observation carried.
func (r *Repo) PlatformSnapshotBaselines(ctx context.Context, userID string,
	atOrBefore time.Time) (map[string]app.SnapshotBaseline, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	rows, err := r.queriesFor(ctx).ListPlatformSnapshotBaselines(ctx,
		ojdatarepo.ListPlatformSnapshotBaselinesParams{UserID: uid, AtOrBefore: atOrBefore.UTC()})
	if err != nil {
		return nil, fmt.Errorf("ojdata: platform snapshot baselines: %w", err)
	}
	out := make(map[string]app.SnapshotBaseline, len(rows))
	for _, row := range rows {
		out[row.Platform] = app.SnapshotBaseline{ObservedAt: row.ObservedAt, Solved: row.Solved}
	}
	return out, nil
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

// optionalText maps "" to SQL NULL.
func optionalText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

// PlatformSubmissionCounts implements OJD's per-platform current submission count
// (one GROUP BY query; tx-aware via ctx when an ambient transaction is present).

var _ app.SubmissionCountReader = (*Repo)(nil)

// PlatformSubmissionCounts returns platform -> count(*) of ojdata.submissions for one user.
func (r *Repo) PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: parse user id: %w", err)
	}
	var queries *ojdatarepo.Queries
	if ambient, ok := tx.FromContext(ctx); ok {
		queries = ojdatarepo.New(ambient)
	} else {
		queries = r.queries
	}
	rows, err := queries.CountSubmissionsByPlatform(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: count submissions by platform: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, row := range rows {
		out[row.Platform] = row.Total
	}
	return out, nil
}
