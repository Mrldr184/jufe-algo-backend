package repo

// Part-2 repository: ranking snapshots, contests/matrix and the contest calendar.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// ── rankings ─────────────────────────────────────────────────────────

// RankGlobal returns the full global leaderboard (ordered in SQL).
func (r *Repo) RankGlobal(ctx context.Context, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	rows, err := r.queriesFor(ctx).RankGlobal(ctx, ojdatarepo.RankGlobalParams{
		WeekStart: weekStart.UTC(), NowAt: now.UTC(), Period: period,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: rank global: %w", err)
	}
	out := make([]app.RankSourceRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.RankSourceRow{UserID: row.ID.String(), Username: row.Username,
			Name: row.Name, Role: row.Role, Score: int64(row.Score), WeekScore: row.WeekScore,
			LastSubmit: timeOrNil(row.LastSubmitAt), ClassID: uuidText(row.ClassID),
			ClassName: textOrNilPtr(row.ClassName), TeamID: uuidText(row.TeamID),
			TeamName: textOrNilPtr(row.TeamName)})
	}
	return out, nil
}

// RankClass returns the full leaderboard of one admin class.
func (r *Repo) RankClass(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	id, err := uuid.Parse(scopeID)
	if err != nil {
		return nil, domain.ErrInvalidScope
	}
	rows, err := r.queriesFor(ctx).RankClass(ctx, ojdatarepo.RankClassParams{
		ScopeID: id, WeekStart: weekStart.UTC(), NowAt: now.UTC(), Period: period,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: rank class: %w", err)
	}
	out := make([]app.RankSourceRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.RankSourceRow{UserID: row.ID.String(), Username: row.Username,
			Name: row.Name, Role: row.Role, Score: int64(row.Score), WeekScore: row.WeekScore,
			LastSubmit: timeOrNil(row.LastSubmitAt), ClassID: uuidText(row.ClassID),
			ClassName: textOrNilPtr(row.ClassName), TeamID: uuidText(row.TeamID),
			TeamName: textOrNilPtr(row.TeamName)})
	}
	return out, nil
}

// RankTeam returns the full leaderboard of one team.
func (r *Repo) RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	id, err := uuid.Parse(scopeID)
	if err != nil {
		return nil, domain.ErrInvalidScope
	}
	rows, err := r.queriesFor(ctx).RankTeam(ctx, ojdatarepo.RankTeamParams{
		ScopeID: id, WeekStart: weekStart.UTC(), NowAt: now.UTC(), Period: period,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: rank team: %w", err)
	}
	out := make([]app.RankSourceRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.RankSourceRow{UserID: row.ID.String(), Username: row.Username,
			Name: row.Name, Role: row.Role, Score: int64(row.Score), WeekScore: row.WeekScore,
			LastSubmit: timeOrNil(row.LastSubmitAt), ClassID: uuidText(row.ClassID),
			ClassName: textOrNilPtr(row.ClassName), TeamID: uuidValue(row.TeamID),
			TeamName: textOrNilPtr(row.TeamName)})
	}
	return out, nil
}

// ListActiveClassIDs lists active class ids for snapshot fan-out.
func (r *Repo) ListActiveClassIDs(ctx context.Context) ([]string, error) {
	ids, err := r.queriesFor(ctx).ListActiveClassIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list classes: %w", err)
	}
	return uuidStrings(ids), nil
}

// ListActiveTeamIDs lists active team ids for snapshot fan-out.
func (r *Repo) ListActiveTeamIDs(ctx context.Context) ([]string, error) {
	ids, err := r.queriesFor(ctx).ListActiveTeamIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list teams: %w", err)
	}
	return uuidStrings(ids), nil
}

// DeleteSnapshotsForScope removes the previous snapshot of one scope/period.
func (r *Repo) DeleteSnapshotsForScope(ctx context.Context, scopeType, scopeID, period string) error {
	params := ojdatarepo.DeleteSnapshotsForScopeParams{ScopeType: scopeType, Period: period}
	if scopeID != "" {
		id, err := uuid.Parse(scopeID)
		if err != nil {
			return domain.ErrInvalidScope
		}
		params.ScopeID = &id
	}
	if err := r.queriesFor(ctx).DeleteSnapshotsForScope(ctx, params); err != nil {
		return fmt.Errorf("ojdata: delete snapshots: %w", err)
	}
	return nil
}

// InsertSnapshot persists one snapshot header.
func (r *Repo) InsertSnapshot(ctx context.Context, snapshot app.Snapshot) error {
	id, err := uuid.Parse(snapshot.ID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	params := ojdatarepo.InsertRankingSnapshotParams{ID: id, ScopeType: snapshot.ScopeType,
		Period: snapshot.Period, GeneratedAt: snapshot.GeneratedAt.UTC(), ExpiresAt: snapshot.ExpiresAt.UTC()}
	if snapshot.ScopeID != nil {
		scope, err := uuid.Parse(*snapshot.ScopeID)
		if err != nil {
			return domain.ErrInvalidScope
		}
		params.ScopeID = &scope
	}
	if err := r.queriesFor(ctx).InsertRankingSnapshot(ctx, params); err != nil {
		return fmt.Errorf("ojdata: insert snapshot: %w", err)
	}
	return nil
}

// InsertRankingEntry persists one ranked row with its display snapshot.
func (r *Repo) InsertRankingEntry(ctx context.Context, entry app.SnapshotEntry) error {
	snapshotID, err := uuid.Parse(entry.SnapshotID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	userID, err := uuid.Parse(entry.UserID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	meta, err := json.Marshal(entry.Meta)
	if err != nil {
		return fmt.Errorf("ojdata: encode rank meta: %w", err)
	}
	if err := r.queriesFor(ctx).InsertRankingEntry(ctx, ojdatarepo.InsertRankingEntryParams{
		SnapshotID: snapshotID, Rank: int32(entry.Rank), UserID: userID, Score: entry.Score,
		WeekScore: entry.WeekScore, LastSubmitAt: entry.LastSubmit, Meta: meta,
	}); err != nil {
		return fmt.Errorf("ojdata: insert ranking entry: %w", err)
	}
	return nil
}

// GetLatestSnapshot returns the newest unexpired snapshot for a scope/period.
func (r *Repo) GetLatestSnapshot(ctx context.Context, scopeType, scopeID, period string, now time.Time) (*app.Snapshot, error) {
	params := ojdatarepo.GetLatestSnapshotParams{ScopeType: scopeType, Period: period, NowAt: now.UTC()}
	if scopeID != "" {
		id, err := uuid.Parse(scopeID)
		if err != nil {
			return nil, domain.ErrInvalidScope
		}
		params.ScopeID = &id
	}
	row, err := r.queriesFor(ctx).GetLatestSnapshot(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ojdata: latest snapshot: %w", err)
	}
	snapshot := &app.Snapshot{ID: row.ID.String(), ScopeType: row.ScopeType, Period: row.Period,
		GeneratedAt: row.GeneratedAt, ExpiresAt: row.ExpiresAt, ScopeID: uuidText(row.ScopeID)}
	return snapshot, nil
}

// ListRankingEntries returns one rank-keyset page of a snapshot.
func (r *Repo) ListRankingEntries(ctx context.Context, snapshotID string, afterRank, limit int) ([]app.RankingRow, error) {
	id, err := uuid.Parse(snapshotID)
	if err != nil {
		return nil, domain.ErrSubmissionNotFound
	}
	rows, err := r.queriesFor(ctx).ListRankingEntries(ctx, ojdatarepo.ListRankingEntriesParams{
		SnapshotID: id, AfterRank: int32(afterRank), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: list ranking entries: %w", err)
	}
	out := make([]app.RankingRow, 0, len(rows))
	for _, row := range rows {
		var meta app.RankMeta
		if len(row.Meta) > 0 {
			_ = json.Unmarshal(row.Meta, &meta)
		}
		out = append(out, app.RankingRow{Rank: int(row.Rank), UserID: row.UserID.String(),
			Username: meta.Username, Name: meta.Name, Role: meta.Role,
			ClassID: meta.ClassID, ClassName: meta.ClassName, TeamID: meta.TeamID,
			TeamName: meta.TeamName, Score: row.Score, WeekScore: row.WeekScore,
			LastSubmit: row.LastSubmitAt})
	}
	return out, nil
}

// DeleteExpiredSnapshots drops expired snapshots (entries cascade).
func (r *Repo) DeleteExpiredSnapshots(ctx context.Context, now time.Time) error {
	if err := r.queriesFor(ctx).DeleteExpiredSnapshots(ctx, now.UTC()); err != nil {
		return fmt.Errorf("ojdata: delete expired snapshots: %w", err)
	}
	return nil
}

// ── contests / matrix ────────────────────────────────────────────────

// ListContests returns the keyset page for one user (phase filter in SQL).
func (r *Repo) ListContests(ctx context.Context, query app.ContestQuery, now time.Time) ([]app.ContestRow, error) {
	userID, err := uuid.Parse(query.UserID)
	if err != nil {
		return nil, domain.ErrForbiddenView
	}
	params := ojdatarepo.ListContestsParams{UserID: userID, Platform: optionalText(query.Platform),
		Phase: optionalText(query.Phase), NowAt: now.UTC(), RowLimit: int32(query.Limit)}
	if query.After != nil {
		cursorID, err := uuid.Parse(query.After.ID)
		if err != nil {
			return nil, domain.ErrInvalidRange
		}
		params.CursorStartAt = &query.After.StartAt
		params.CursorID = &cursorID
	}
	rows, err := r.queriesFor(ctx).ListContests(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list contests: %w", err)
	}
	out := make([]app.ContestRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ContestRow{ID: row.ID.String(), Platform: row.Platform,
			ExternalContestID: row.ExternalContestID, Name: row.Name, URL: row.Url,
			StartAt: row.StartAt, EndAt: row.EndAt, TotalCount: row.TotalCount,
			Rank: int4Ptr(row.Rank), ACCount: int4Ptr(row.AcCount)})
	}
	return out, nil
}

// GetContest loads one contest row (pgx.ErrNoRows -> not found).
func (r *Repo) GetContest(ctx context.Context, id string) (app.ContestRow, error) {
	contestID, err := uuid.Parse(id)
	if err != nil {
		return app.ContestRow{}, domain.ErrSubmissionNotFound
	}
	row, err := r.queriesFor(ctx).GetContest(ctx, contestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.ContestRow{}, domain.ErrSubmissionNotFound
	}
	if err != nil {
		return app.ContestRow{}, fmt.Errorf("ojdata: get contest: %w", err)
	}
	return app.ContestRow{ID: row.ID.String(), Platform: row.Platform,
		ExternalContestID: row.ExternalContestID, Name: row.Name, URL: row.Url,
		StartAt: row.StartAt, EndAt: row.EndAt, TotalCount: row.TotalCount}, nil
}

// ContestMatrixProblems returns the per-problem AC counts.
func (r *Repo) ContestMatrixProblems(ctx context.Context, platform, externalContestID string) ([]app.MatrixProblem, error) {
	rows, err := r.queriesFor(ctx).ContestMatrixProblems(ctx, ojdatarepo.ContestMatrixProblemsParams{
		Platform: platform, ContestID: externalContestID,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: matrix problems: %w", err)
	}
	out := make([]app.MatrixProblem, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.MatrixProblem{ProblemKey: row.ProblemKey,
			ProblemName: row.ProblemName, ACCount: row.AcCount})
	}
	return out, nil
}

// ContestMatrixRows returns the per-user AC counts (SQL order defines rank).
func (r *Repo) ContestMatrixRows(ctx context.Context, platform, externalContestID string) ([]app.MatrixRow, error) {
	rows, err := r.queriesFor(ctx).ContestMatrixRows(ctx, ojdatarepo.ContestMatrixRowsParams{
		Platform: platform, ContestID: externalContestID,
	})
	if err != nil {
		return nil, fmt.Errorf("ojdata: matrix rows: %w", err)
	}
	out := make([]app.MatrixRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.MatrixRow{UserID: row.UserID.String(), Username: row.Username,
			Name: row.Name, ClassName: emptyToNil(row.ClassName), ACCount: row.AcCount})
	}
	return out, nil
}
