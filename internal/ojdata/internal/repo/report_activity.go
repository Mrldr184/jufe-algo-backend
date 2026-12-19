package repo

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"jufe-algo/internal/ojdata/app"
	ojdb "jufe-algo/internal/ojdata/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// ReportRepo owns OJD report SQL; it may read ojdata plus the ADR-019 allowlist.
type ReportRepo struct {
	pool    *pgxpool.Pool
	queries *ojdb.Queries
}

func NewReportRepo(pool *pgxpool.Pool) *ReportRepo {
	return &ReportRepo{pool: pool, queries: ojdb.New(pool)}
}

func (r *ReportRepo) queriesFor(ctx context.Context) *ojdb.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojdb.New(ambient)
	}
	return r.queries
}

func (r *ReportRepo) ReportActivity(ctx context.Context, from, to time.Time) (app.ReportActivity, error) {
	q := r.queriesFor(ctx)
	var d app.ReportActivity
	steps := []func(context.Context, *ojdb.Queries, time.Time, time.Time, *app.ReportActivity) error{
		r.loadActivityHead, r.loadActivityFirstAC, r.loadActivityDays, r.loadActivityDaily,
		r.loadActivityHours, r.loadActivityWeekdays, r.loadActivityVerdicts, r.loadActivityLanguages,
		r.loadActivityPlatforms, r.loadActivityProblems, r.loadActivityLeetcode,
	}
	for _, step := range steps {
		if err := step(ctx, q, from, to, &d); err != nil {
			return app.ReportActivity{}, err
		}
	}
	return d, nil
}

func (r *ReportRepo) loadActivityHead(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	row, err := q.ReportActivityHead(ctx, ojdb.ReportActivityHeadParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report headline: %w", err)
	}
	d.Submits, d.ACSubmits, d.ActiveMembers, d.ACMembers = row.Submits, row.AcSubmits, row.ActiveMembers, row.AcMembers
	d.SolvedPairs, d.DistinctACProblems = row.SolvedPairs, row.DistinctAcProblems
	return nil
}

func (r *ReportRepo) loadActivityFirstAC(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	value, err := q.ReportFirstACPairs(ctx, ojdb.ReportFirstACPairsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report first ac: %w", err)
	}
	d.FirstACPairs = value
	return nil
}

func (r *ReportRepo) loadActivityDays(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportActiveDayCounts(ctx, ojdb.ReportActiveDayCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report active days: %w", err)
	}
	d.DayCounts = make(map[int]int64, len(rows))
	for _, row := range rows {
		days := int(row.Days)
		d.DayCounts[days] = row.Users
		d.ActiveDaysSum += int64(days) * row.Users
	}
	return nil
}

func (r *ReportRepo) loadActivityDaily(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportDailyActivity(ctx, ojdb.ReportDailyActivityParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report daily: %w", err)
	}
	for _, row := range rows {
		d.Daily = append(d.Daily, app.ReportDay{Date: row.Day, Submits: row.Submits, ACSubmits: row.AcSubmits,
			ActiveUsers: row.ActiveUsers, SolvedPairs: row.SolvedPairs})
	}
	return nil
}

func (r *ReportRepo) loadActivityHours(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportHourBuckets(ctx, ojdb.ReportHourBucketsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report hours: %w", err)
	}
	for _, row := range rows {
		if row.Bucket >= 0 && row.Bucket < 4 {
			d.HourBuckets[row.Bucket] = row.Value
		}
	}
	return nil
}

func (r *ReportRepo) loadActivityWeekdays(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportWeekdayCounts(ctx, ojdb.ReportWeekdayCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report weekdays: %w", err)
	}
	for _, row := range rows {
		if row.Weekday >= 0 && row.Weekday < 7 {
			d.Weekdays[row.Weekday] = row.Value
		}
	}
	return nil
}

func (r *ReportRepo) loadActivityVerdicts(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportVerdictCounts(ctx, ojdb.ReportVerdictCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report verdicts: %w", err)
	}
	d.Verdicts = make(map[string]int64, len(rows))
	for _, row := range rows {
		d.Verdicts[row.Verdict] = row.Value
	}
	return nil
}

func (r *ReportRepo) loadActivityLanguages(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportLanguageCounts(ctx, ojdb.ReportLanguageCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report languages: %w", err)
	}
	for _, row := range rows {
		d.Languages = append(d.Languages, app.ReportLanguage{Label: row.Label, Value: row.Value})
	}
	sort.SliceStable(d.Languages, func(i, j int) bool {
		if d.Languages[i].Value != d.Languages[j].Value {
			return d.Languages[i].Value > d.Languages[j].Value
		}
		return d.Languages[i].Label < d.Languages[j].Label
	})
	return nil
}

func (r *ReportRepo) loadActivityPlatforms(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportPlatformCounts(ctx, ojdb.ReportPlatformCountsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report platforms: %w", err)
	}
	for _, row := range rows {
		d.Platforms = append(d.Platforms, app.ReportPlatform{Platform: row.Platform, ActiveUsers: row.ActiveUsers,
			Submits: row.Submits, ACSubmits: row.AcSubmits, SolvedPairs: row.SolvedPairs})
	}
	return nil
}

func (r *ReportRepo) loadActivityProblems(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	rows, err := q.ReportHotProblems(ctx, ojdb.ReportHotProblemsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report hot problems: %w", err)
	}
	for _, row := range rows {
		d.HotProblems = append(d.HotProblems, app.ReportHotProblem{Platform: row.Platform, ProblemKey: row.ProblemKey,
			ProblemName: row.ProblemName, Submitters: row.Submitters, ACMembers: row.AcMembers, Submits: row.Submits})
	}
	return nil
}

func (r *ReportRepo) loadActivityLeetcode(ctx context.Context, q *ojdb.Queries, from, to time.Time, d *app.ReportActivity) error {
	row, err := q.ReportLeetcodeSnapshots(ctx, ojdb.ReportLeetcodeSnapshotsParams{FromAt: from, ToAt: to})
	if err != nil {
		return fmt.Errorf("ojd report leetcode: %w", err)
	}
	d.Leetcode = app.ReportLeetcode{SnapshotUsers: row.SnapshotUsers, BaselineUsers: row.BaselineUsers,
		SolvedTotal: row.SolvedTotal, IncreasedUsers: row.IncreasedUsers}
	if row.BaselineUsers > 0 {
		v := row.SolvedIncrease
		d.Leetcode.SolvedIncrease = &v
	}
	return nil
}
