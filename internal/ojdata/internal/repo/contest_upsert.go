package repo

// Contest / participation write path (《数据长什么样》, 《数据从哪里来》).
//
// The use case owns validation and normalization; this adapter only maps the
// normalized payload onto sqlc, resolves the ambient transaction from ctx and
// translates "no such contest" into the app sentinel. The queries are upserts
// with ON CONFLICT, so a replay updates the same rows instead of duplicating
// them (never delete).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/ojdata/app"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// UpsertContest inserts or updates one contest by (platform, external_contest_id)
// and returns the stored id (existing id on conflict).
func (r *Repo) UpsertContest(ctx context.Context, contest app.ContestWrite, now time.Time) (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("ojdata: generate contest id: %w", err)
	}
	var endAt *time.Time
	if contest.EndAt != nil {
		utc := contest.EndAt.UTC()
		endAt = &utc
	}
	row, err := r.queriesFor(ctx).UpsertContest(ctx, ojdatarepo.UpsertContestParams{
		ID: id, Platform: contest.Platform, ExternalContestID: contest.ExternalContestID,
		Name: contest.Name, Url: contest.URL, StartAt: contest.StartAt.UTC(), EndAt: endAt,
		TotalCount: contest.TotalCount, NowAt: now.UTC(),
	})
	if err != nil {
		return "", fmt.Errorf("ojdata: upsert contest: %w", err)
	}
	return row.String(), nil
}

// UpsertContestParticipation inserts or updates one (contest_id, user_id) row.
func (r *Repo) UpsertContestParticipation(ctx context.Context, contestID string, row app.Participation) error {
	contestUUID, err := uuid.Parse(contestID)
	if err != nil {
		return app.ErrContestNotFound
	}
	userID, err := uuid.Parse(row.UserID)
	if err != nil {
		return fmt.Errorf("ojdata: invalid participation user id: %w", err)
	}
	if err := r.queriesFor(ctx).UpsertContestParticipation(ctx, ojdatarepo.UpsertContestParticipationParams{
		ContestID: contestUUID, UserID: userID, Rank: row.Rank, AcCount: row.ACCount,
		TotalCount: row.TotalCount,
	}); err != nil {
		return fmt.Errorf("ojdata: upsert contest participation: %w", err)
	}
	return nil
}

// ContestRefByID loads the stable identity of one stored contest.
func (r *Repo) ContestRefByID(ctx context.Context, contestID string) (app.ContestRef, error) {
	id, err := uuid.Parse(contestID)
	if err != nil {
		return app.ContestRef{}, app.ErrContestNotFound
	}
	row, err := r.queriesFor(ctx).GetContestRefByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.ContestRef{}, app.ErrContestNotFound
	}
	if err != nil {
		return app.ContestRef{}, fmt.Errorf("ojdata: get contest ref: %w", err)
	}
	return app.ContestRef{ID: row.ID.String(), Platform: row.Platform,
		ExternalContestID: row.ExternalContestID}, nil
}

// ContestRefByExternal loads the stable identity of one stored contest by its
// (platform, external_contest_id) unique key.
func (r *Repo) ContestRefByExternal(ctx context.Context, platform, externalContestID string) (app.ContestRef, error) {
	row, err := r.queriesFor(ctx).GetContestRefByExternal(ctx, ojdatarepo.GetContestRefByExternalParams{
		Platform: platform, ExternalContestID: externalContestID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.ContestRef{}, app.ErrContestNotFound
	}
	if err != nil {
		return app.ContestRef{}, fmt.Errorf("ojdata: get contest ref by external key: %w", err)
	}
	return app.ContestRef{ID: row.ID.String(), Platform: row.Platform,
		ExternalContestID: row.ExternalContestID}, nil
}
