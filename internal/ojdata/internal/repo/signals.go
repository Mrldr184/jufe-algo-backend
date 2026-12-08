package repo

// Signals read-model inputs (SIGNALS-SPEC §2): eligible users, their full-history
// submission events, platform aggregates, password counters and team context.

import (
	"context"
	"fmt"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

// ListEligibleSignalUsers returns the eligible user ids (ranking eligibility).
func (r *Repo) ListEligibleSignalUsers(ctx context.Context) ([]string, error) {
	ids, err := r.queriesFor(ctx).ListEligibleSignalUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals users: %w", err)
	}
	return uuidStrings(ids), nil
}

// ListSignalEvents returns full-history events for eligible users (no LeetCode).
func (r *Repo) ListSignalEvents(ctx context.Context) ([]app.SignalEvent, error) {
	rows, err := r.queriesFor(ctx).ListSignalEvents(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals events: %w", err)
	}
	out := make([]app.SignalEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.SignalEvent{UserID: row.UserID.String(), Event: domain.Event{
			ProblemKey: row.ProblemKey, Verdict: row.Verdict, At: row.SubmittedAt}})
	}
	return out, nil
}

// ListSignalPlatformTotals returns per user/platform lifetime aggregates.
func (r *Repo) ListSignalPlatformTotals(ctx context.Context) ([]app.SignalTotals, error) {
	rows, err := r.queriesFor(ctx).ListSignalPlatformTotals(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals totals: %w", err)
	}
	out := make([]app.SignalTotals, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.SignalTotals{UserID: row.UserID.String(),
			Platform: domain.PlatformTotal{Platform: row.Platform, Solved: row.Solved,
				TotalAC: row.TotalAc, TotalSubmit: row.TotalSubmits, ACSubmit: row.AcSubmits}})
	}
	return out, nil
}

// ListSignalPasswordCounts returns password_change_count per eligible user.
func (r *Repo) ListSignalPasswordCounts(ctx context.Context) (map[string]int, error) {
	rows, err := r.queriesFor(ctx).ListSignalPasswordCounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals passwords: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, row := range rows {
		out[row.ID.String()] = int(row.PasswordChangeCount)
	}
	return out, nil
}

// ListSignalTeamAggregates returns each member's current-team AC/WA totals.
func (r *Repo) ListSignalTeamAggregates(ctx context.Context) (map[string]domain.TeamAgg, error) {
	rows, err := r.queriesFor(ctx).ListSignalTeamAggregates(ctx)
	if err != nil {
		return nil, fmt.Errorf("ojdata: signals teams: %w", err)
	}
	out := make(map[string]domain.TeamAgg, len(rows))
	for _, row := range rows {
		out[row.UserID.String()] = domain.TeamAgg{TeamAC: row.TeamAc, TeamWA: row.TeamWa}
	}
	return out, nil
}
