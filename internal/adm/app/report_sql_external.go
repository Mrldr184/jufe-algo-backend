package app

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// ReportOJI aggregates current binding coverage, activity counters and source health.
func (s *sqlReportSources) ReportOJI(ctx context.Context, from, to, now time.Time) (OJIReportData, error) {
	q := s.querier(ctx)
	var d OJIReportData
	rows, err := q.Query(ctx, eligibleUsersCTE+` , bounds AS (
		SELECT pa.user_id, pa.platform FROM oj.platform_accounts pa JOIN eligible e ON e.id = pa.user_id
		UNION SELECT pa.user_id, pa.platform FROM oj.plugin_authorizations pa JOIN eligible e ON e.id = pa.user_id
		WHERE pa.status = 'ACTIVE' AND pa.revoked_at IS NULL AND pa.expires_at > $1)
		SELECT platform, count(*)::bigint FROM bounds GROUP BY platform`, now)
	if err != nil {
		return OJIReportData{}, fmt.Errorf("report oji bindings: %w", err)
	}
	for rows.Next() {
		var b OJIReportBinding
		if err := rows.Scan(&b.Platform, &b.BoundMembers); err != nil {
			rows.Close()
			return OJIReportData{}, err
		}
		d.Bindings = append(d.Bindings, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return OJIReportData{}, err
	}
	const activity = `SELECT
		(SELECT count(*) FROM oj.sync_jobs j WHERE j.created_at >= $1 AND j.created_at < $2),
		(SELECT count(*) FROM oj.sync_jobs WHERE created_at >= $1 AND created_at < $2 AND status = 'SUCCEEDED'),
		(SELECT count(*) FROM oj.sync_jobs WHERE created_at >= $1 AND created_at < $2 AND status = 'FAILED'),
		(SELECT count(*) FROM oj.plugin_sync_runs WHERE started_at >= $1 AND started_at < $2),
		(SELECT count(*) FROM oj.plugin_sync_runs WHERE started_at >= $1 AND started_at < $2 AND status = 'FAILED'),
		(SELECT count(*) FROM oj.platform_accounts pa JOIN iam.users u ON u.id = pa.user_id
		 WHERE pa.bound_at >= $1 AND pa.bound_at < $2 AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false)`
	if err := q.QueryRow(ctx, activity, from, to).Scan(&d.SyncJobsCreated, &d.SyncJobsSucceeded, &d.SyncJobsFailed, &d.PluginRunsStarted, &d.PluginRunsFailed, &d.BindingsTouched); err != nil {
		return OJIReportData{}, fmt.Errorf("report oji activity: %w", err)
	}
	rows, err = q.Query(ctx, `SELECT platform, status, last_upstream_at, consecutive_empty, consecutive_failed FROM oj.source_health ORDER BY platform ASC`)
	if err != nil {
		return OJIReportData{}, fmt.Errorf("report oji source health: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h OJIReportSourceHealth
		var last pgtype.Timestamptz
		var empty, failed int32
		if err := rows.Scan(&h.Platform, &h.Status, &last, &empty, &failed); err != nil {
			return OJIReportData{}, fmt.Errorf("scan oji source health: %w", err)
		}
		h.ConsecutiveEmpty, h.ConsecutiveFailed = int64(empty), int64(failed)
		if last.Valid {
			t := last.Time
			h.LastUpstreamAt = &t
		}
		d.SourceHealth = append(d.SourceHealth, h)
	}
	if err := rows.Err(); err != nil {
		return OJIReportData{}, fmt.Errorf("report oji source health rows: %w", err)
	}
	return d, nil
}

// ReportCulture aggregates published/created article counters, categories, top list and honors.
func (s *sqlReportSources) ReportCulture(ctx context.Context, from, to, asOf time.Time) (CultureReportData, error) {
	q := s.querier(ctx)
	var d CultureReportData
	if err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM culture.articles a WHERE a.status = 'PUBLISHED' AND a.published_at >= $1 AND a.published_at < $2),
		(SELECT count(*) FROM culture.articles WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FROM culture.likes WHERE created_at >= $1 AND created_at < $2),
		(SELECT count(*) FROM culture.favorites WHERE created_at >= $1 AND created_at < $2)`, from, to).Scan(
		&d.ArticlesPublished, &d.ArticlesCreated, &d.LikesAdded, &d.FavoritesAdded); err != nil {
		return CultureReportData{}, fmt.Errorf("report culture counts: %w", err)
	}
	if err := s.loadCultureCategories(ctx, &d, from, to); err != nil {
		return CultureReportData{}, err
	}
	if err := s.loadCultureTopArticles(ctx, &d, from, to); err != nil {
		return CultureReportData{}, err
	}
	if err := s.loadCultureHonors(ctx, &d, from, to, asOf); err != nil {
		return CultureReportData{}, err
	}
	d.HonorsCount = int64(len(d.Honors))
	return d, nil
}

func (s *sqlReportSources) loadCultureCategories(ctx context.Context, d *CultureReportData, from, to time.Time) error {
	d.CategoryCounts = make(map[string]int64)
	rows, err := s.querier(ctx).Query(ctx, `SELECT category, count(*)::bigint FROM culture.articles WHERE status = 'PUBLISHED' AND published_at >= $1 AND published_at < $2 GROUP BY category`, from, to)
	if err != nil {
		return fmt.Errorf("report culture categories: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return err
		}
		d.CategoryCounts[k] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadCultureTopArticles(ctx context.Context, d *CultureReportData, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, `SELECT title, category, view_count, like_count, favorite_count FROM culture.articles
		WHERE status = 'PUBLISHED' AND published_at >= $1 AND published_at < $2 ORDER BY view_count DESC, published_at DESC, id ASC LIMIT 5`, from, to)
	if err != nil {
		return fmt.Errorf("report culture top articles: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a CultureArticleReport
		var views, likes, favorites int32
		if err := rows.Scan(&a.Title, &a.Category, &views, &likes, &favorites); err != nil {
			return err
		}
		a.Views, a.Likes, a.Favorites = int64(views), int64(likes), int64(favorites)
		d.TopArticles = append(d.TopArticles, a)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadCultureHonors(ctx context.Context, d *CultureReportData, from, to, asOf time.Time) error {
	lower := from.In(shanghai).Format("2006-01-02")
	upper := to.Add(-time.Nanosecond).In(shanghai).Format("2006-01-02")
	if asOfDate := asOf.In(shanghai).Format("2006-01-02"); asOfDate < upper {
		upper = asOfDate
	}
	if lower > upper {
		return nil
	}
	rows, err := s.querier(ctx).Query(ctx, `SELECT contest_name, award_level, to_char(awarded_on, 'YYYY-MM-DD') FROM culture.honors
		WHERE awarded_on >= $1::date AND awarded_on <= $2::date ORDER BY awarded_on DESC, contest_name ASC, id ASC`, lower, upper)
	if err != nil {
		return fmt.Errorf("report culture honors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h CultureHonorReport
		if err := rows.Scan(&h.ContestName, &h.AwardLevel, &h.AwardedOn); err != nil {
			return err
		}
		d.Honors = append(d.Honors, h)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) ReportBulletins(ctx context.Context, from, to time.Time) (int64, error) {
	var n int64
	err := s.querier(ctx).QueryRow(ctx, `SELECT count(*) FROM content.bulletins WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("report content bulletins: %w", err)
	}
	return n, nil
}

func (s *sqlReportSources) ReportExport(ctx context.Context, from, to time.Time) (ExportReportData, error) {
	const query = `SELECT count(*), count(*) FILTER (WHERE status = 'SUCCEEDED'), count(*) FILTER (WHERE status = 'FAILED'),
		COALESCE(sum(rows), 0)::bigint, COALESCE(sum(bytes), 0)::bigint FROM export.export_jobs WHERE created_at >= $1 AND created_at < $2`
	var d ExportReportData
	err := s.querier(ctx).QueryRow(ctx, query, from, to).Scan(&d.JobsCreated, &d.JobsSucceeded, &d.JobsFailed, &d.Rows, &d.Bytes)
	if err != nil {
		return ExportReportData{}, fmt.Errorf("report export jobs: %w", err)
	}
	return d, nil
}

func (s *sqlReportSources) ReportOperations(ctx context.Context, from, to time.Time) (OpsReportData, error) {
	q := s.querier(ctx)
	var d OpsReportData
	if err := q.QueryRow(ctx, `SELECT count(*), count(DISTINCT COALESCE(actor_id::text, '__system__')) FROM ops.operation_logs WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(&d.Total, &d.Actors); err != nil {
		return OpsReportData{}, fmt.Errorf("report ops totals: %w", err)
	}
	rows, err := q.Query(ctx, `SELECT action, count(*)::bigint FROM ops.operation_logs WHERE created_at >= $1 AND created_at < $2 GROUP BY action ORDER BY count(*) DESC, action ASC LIMIT 8`, from, to)
	if err != nil {
		return OpsReportData{}, fmt.Errorf("report ops actions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a OpsActionReport
		if err := rows.Scan(&a.Action, &a.Value); err != nil {
			return OpsReportData{}, err
		}
		d.Actions = append(d.Actions, a)
	}
	if err := rows.Err(); err != nil {
		return OpsReportData{}, err
	}
	return d, nil
}
