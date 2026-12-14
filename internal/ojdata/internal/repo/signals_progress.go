package repo

// 单用户 Signals 输入的适配：读时进度要现算，但口径必须与 signals.go 的批量查询
// 逐字段一致 —— 过滤条件从「全部合格用户」换成「当前用户」，其余不动。

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

var _ app.AchievementProgressRepo = (*Repo)(nil)

// GetSignalUser returns the caller's password counter plus the eligibility flag
// (the very same WHERE clause as ListSignalPasswordCounts).
func (r *Repo) GetSignalUser(ctx context.Context, userID string) (app.SignalUser, bool, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return app.SignalUser{}, false, fmt.Errorf("ojdata: signals user %q: %w", userID, err)
	}
	passwords, err := r.queriesFor(ctx).GetSignalUserForProgress(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SignalUser{}, false, nil
	}
	if err != nil {
		return app.SignalUser{}, false, fmt.Errorf("ojdata: signals user: %w", err)
	}
	return app.SignalUser{PasswordChangeCount: int(passwords)}, true, nil
}

// ListSignalEventsForUser returns the caller's full history (no LeetCode rows,
// ascending by time), the single-user form of ListSignalEvents.
func (r *Repo) ListSignalEventsForUser(ctx context.Context, userID string) ([]domain.Event, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals events %q: %w", userID, err)
	}
	rows, err := r.queriesFor(ctx).ListSignalEventsForUser(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals events: %w", err)
	}
	out := make([]domain.Event, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.Event{
			ProblemKey: row.ProblemKey, Verdict: row.Verdict, At: row.SubmittedAt})
	}
	return out, nil
}

// ListSignalPlatformTotalsForUser returns the caller's per-platform lifetime
// aggregates from the same view the batch job reads (LeetCode already clamped).
func (r *Repo) ListSignalPlatformTotalsForUser(ctx context.Context, userID string) ([]domain.PlatformTotal, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals totals %q: %w", userID, err)
	}
	rows, err := r.queriesFor(ctx).ListSignalPlatformTotalsForUser(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals totals: %w", err)
	}
	out := make([]domain.PlatformTotal, 0, len(rows))
	for _, row := range rows {
		out = append(out, domain.PlatformTotal{Platform: row.Platform, Solved: row.Solved,
			TotalAC: row.TotalAc, TotalSubmit: row.TotalSubmits, ACSubmit: row.AcSubmits})
	}
	return out, nil
}

// GetSignalTeamAggregateForUser returns the caller's current-team totals; no
// active team means zero (the team rules then report 0, as in the batch job).
func (r *Repo) GetSignalTeamAggregateForUser(ctx context.Context, userID string) (domain.TeamAgg, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.TeamAgg{}, fmt.Errorf("ojdata: signals team %q: %w", userID, err)
	}
	row, err := r.queriesFor(ctx).GetSignalTeamAggregateForUser(ctx, uid)
	if err != nil {
		return domain.TeamAgg{}, fmt.Errorf("ojdata: signals team: %w", err)
	}
	return domain.TeamAgg{TeamAC: row.TeamAc, TeamWA: row.TeamWa}, nil
}
