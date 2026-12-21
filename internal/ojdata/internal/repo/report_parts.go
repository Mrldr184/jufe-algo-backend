package repo

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/internal/ojdata/app"
	ojdb "jufe-algo/internal/ojdata/internal/repo/db"
)

func (r *ReportRepo) ReportRanking(ctx context.Context, from, to time.Time) (app.ReportRanking, error) {
	rows, err := r.queriesFor(ctx).ReportRanking(ctx, ojdb.ReportRankingParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportRanking{}, fmt.Errorf("ojd report ranking: %w", err)
	}
	var out app.ReportRanking
	for _, row := range rows {
		m := app.ReportMember{UserID: row.UserID, Name: row.Name, StudentID: row.StudentID, AdminClass: row.AdminClass,
			Submits: row.Submits, ACSubmits: row.AcSubmits, SolvedPairs: row.SolvedPairs, ActiveDays: row.ActiveDays}
		if row.LastSubmit.Year() != 1 {
			last := row.LastSubmit
			m.LastSubmit = &last
		}
		out.Members = append(out.Members, m)
	}
	return out, nil
}

func (r *ReportRepo) ReportClasses(ctx context.Context, from, to time.Time) ([]app.ReportClass, error) {
	rows, err := r.queriesFor(ctx).ReportClassActivity(ctx, ojdb.ReportClassActivityParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("ojd report classes: %w", err)
	}
	out := make([]app.ReportClass, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportClass{Name: row.Name, Type: row.Type, Members: row.Members,
			ActiveMembers: row.ActiveMembers, Submits: row.Submits, ACSubmits: row.AcSubmits, SolvedPairs: row.SolvedPairs})
	}
	return out, nil
}

func (r *ReportRepo) ReportTeams(ctx context.Context, from, to time.Time) ([]app.ReportTeam, error) {
	rows, err := r.queriesFor(ctx).ReportTeamRows(ctx, ojdb.ReportTeamRowsParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("ojd report teams: %w", err)
	}
	out := make([]app.ReportTeam, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportTeam{Name: row.Name, Members: row.Members, ActiveMembers: row.ActiveMembers,
			Submits: row.Submits, ACSubmits: row.AcSubmits, SolvedPairs: row.SolvedPairs})
	}
	return out, nil
}

func (r *ReportRepo) ReportContests(ctx context.Context, from, to time.Time) ([]app.ReportContest, error) {
	rows, err := r.queriesFor(ctx).ReportContestRows(ctx, ojdb.ReportContestRowsParams{FromAt: from, ToAt: to})
	if err != nil {
		return nil, fmt.Errorf("ojd report contests: %w", err)
	}
	out := make([]app.ReportContest, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReportContest{Name: row.Name, Platform: row.Platform, StartAt: row.StartAt,
			Participants: row.Participants, ACTotal: row.AcTotal, ACMax: row.AcMax})
	}
	return out, nil
}

func (r *ReportRepo) ReportAchievements(ctx context.Context, from, to time.Time) (app.ReportAchievements, error) {
	q := r.queriesFor(ctx)
	totals, err := q.ReportAchievementTotals(ctx, ojdb.ReportAchievementTotalsParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportAchievements{}, fmt.Errorf("ojd report achievements: %w", err)
	}
	rows, err := q.ReportAchievementBadgeCounts(ctx, ojdb.ReportAchievementBadgeCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return app.ReportAchievements{}, fmt.Errorf("ojd report achievement badges: %w", err)
	}
	out := app.ReportAchievements{Unlocks: totals.Unlocks, UnlockedMembers: totals.UnlockedMembers, Counts: make(map[string]int64, len(rows))}
	for _, row := range rows {
		out.Counts[row.AchievementKey] = row.Value
	}
	return out, nil
}
