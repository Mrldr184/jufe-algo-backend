package app

import (
	"context"
	"fmt"
	"sort"
	"time"
)

const eligibleUsersCTE = `WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) `

// ReportActivity computes every OJD window aggregate in a fixed number of set queries.
func (s *sqlReportSources) ReportActivity(ctx context.Context, from, to time.Time) (OJDReportActivity, error) {
	q := s.querier(ctx)
	var d OJDReportActivity
	row := q.QueryRow(ctx, eligibleUsersCTE+`SELECT count(s.id), count(s.id) FILTER (WHERE s.verdict = 'AC'),
		count(DISTINCT s.user_id), count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC'),
		count(DISTINCT (s.user_id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC'),
		count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2`, from, to)
	if err := row.Scan(&d.Submits, &d.ACSubmits, &d.ActiveMembers, &d.ACMembers, &d.SolvedPairs, &d.DistinctACProblems); err != nil {
		return OJDReportActivity{}, fmt.Errorf("report ojd overview: %w", err)
	}
	if err := q.QueryRow(ctx, eligibleUsersCTE+`SELECT count(*) FROM ojdata.v_solved_problems v
		JOIN eligible u ON u.id = v.user_id WHERE v.first_ac_at >= $1 AND v.first_ac_at < $2`, from, to).Scan(&d.FirstACPairs); err != nil {
		return OJDReportActivity{}, fmt.Errorf("report ojd first ac: %w", err)
	}
	if err := s.loadOJDUserDays(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDDaily(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDTimeBuckets(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDLanguages(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDPlatforms(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDProblems(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	if err := s.loadOJDLeetcode(ctx, &d, from, to); err != nil {
		return OJDReportActivity{}, err
	}
	return d, nil
}

// loadOJDUserDays derives active-day histogram and its sum from one eligible-wide query.
func (s *sqlReportSources) loadOJDUserDays(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+` , d AS (
		SELECT s.user_id, count(DISTINCT (s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date)::int AS days
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY s.user_id)
		SELECT COALESCE(d.days, 0) AS days, count(*)::bigint FROM eligible u LEFT JOIN d ON d.user_id = u.id GROUP BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd active days: %w", err)
	}
	defer rows.Close()
	d.DayCounts = make(map[int]int64)
	for rows.Next() {
		var days int
		var users int64
		if err := rows.Scan(&days, &users); err != nil {
			return fmt.Errorf("scan ojd active days: %w", err)
		}
		d.DayCounts[days] = users
		d.ActiveDaysSum += int64(days) * users
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("report ojd active days rows: %w", err)
	}
	return nil
}

func (s *sqlReportSources) loadOJDDaily(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT to_char((s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD'),
		count(*), count(*) FILTER (WHERE s.verdict = 'AC'), count(DISTINCT s.user_id),
		count(DISTINCT (s.user_id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2
		GROUP BY 1 ORDER BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd daily: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p OJDReportDay
		if err := rows.Scan(&p.Date, &p.Submits, &p.ACSubmits, &p.ActiveUsers, &p.SolvedPairs); err != nil {
			return fmt.Errorf("scan ojd daily: %w", err)
		}
		d.Daily = append(d.Daily, p)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("report ojd daily rows: %w", err)
	}
	return nil
}

func (s *sqlReportSources) loadOJDTimeBuckets(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	if err := s.loadOJDHours(ctx, d, from, to); err != nil {
		return err
	}
	if err := s.loadOJDWeekdays(ctx, d, from, to); err != nil {
		return err
	}
	return s.loadOJDVerdicts(ctx, d, from, to)
}

func (s *sqlReportSources) loadOJDHours(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT floor(EXTRACT(HOUR FROM s.submitted_at AT TIME ZONE 'Asia/Shanghai') / 6)::int, count(*)::bigint
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd hour buckets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var idx int
		var n int64
		if err := rows.Scan(&idx, &n); err != nil {
			return err
		}
		if idx >= 0 && idx < 4 {
			d.HourBuckets[idx] = n
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadOJDWeekdays(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT EXTRACT(ISODOW FROM s.submitted_at AT TIME ZONE 'Asia/Shanghai')::int - 1, count(*)::bigint
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd weekdays: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var idx int
		var n int64
		if err := rows.Scan(&idx, &n); err != nil {
			return err
		}
		if idx >= 0 && idx < 7 {
			d.Weekdays[idx] = n
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadOJDVerdicts(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT s.verdict, count(*)::bigint FROM eligible u
		JOIN ojdata.submissions s ON s.user_id = u.id WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd verdicts: %w", err)
	}
	defer rows.Close()
	d.Verdicts = make(map[string]int64)
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return err
		}
		d.Verdicts[key] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadOJDLanguages(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT COALESCE(NULLIF(btrim(s.language), ''), '__none__') AS label, count(*)::bigint
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY 1`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd languages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var l OJDReportLanguage
		if err := rows.Scan(&l.Label, &l.Value); err != nil {
			return err
		}
		d.Languages = append(d.Languages, l)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	sort.SliceStable(d.Languages, func(i, j int) bool {
		if d.Languages[i].Value != d.Languages[j].Value {
			return d.Languages[i].Value > d.Languages[j].Value
		}
		return d.Languages[i].Label < d.Languages[j].Label
	})
	return nil
}

func (s *sqlReportSources) loadOJDPlatforms(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT s.platform, count(DISTINCT s.user_id), count(*),
		count(*) FILTER (WHERE s.verdict = 'AC'), count(DISTINCT (s.user_id, s.problem_key)) FILTER (WHERE s.verdict = 'AC')
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY s.platform`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd platforms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p OJDReportPlatform
		if err := rows.Scan(&p.Platform, &p.ActiveUsers, &p.Submits, &p.ACSubmits, &p.SolvedPairs); err != nil {
			return err
		}
		d.Platforms = append(d.Platforms, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadOJDProblems(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	rows, err := s.querier(ctx).Query(ctx, eligibleUsersCTE+`SELECT s.platform, s.problem_key,
		COALESCE(NULLIF(max(btrim(s.problem_name)), ''), s.problem_key),
		count(DISTINCT s.user_id), count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC'), count(*)
		FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
		WHERE s.submitted_at >= $1 AND s.submitted_at < $2 GROUP BY s.platform, s.problem_key
		ORDER BY count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC') DESC, count(DISTINCT s.user_id) DESC,
		count(*) DESC, s.platform ASC, s.problem_key ASC LIMIT 10`, from, to)
	if err != nil {
		return fmt.Errorf("report ojd problems: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p OJDReportHotProblem
		if err := rows.Scan(&p.Platform, &p.ProblemKey, &p.ProblemName, &p.Submitters, &p.ACMembers, &p.Submits); err != nil {
			return err
		}
		d.HotProblems = append(d.HotProblems, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}

func (s *sqlReportSources) loadOJDLeetcode(ctx context.Context, d *OJDReportActivity, from, to time.Time) error {
	const query = `WITH eligible AS (SELECT u.id FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false),
		snap AS (SELECT u.id, max(ps.total_ac) FILTER (WHERE ps.observed_at < $2) AS end_solved,
			max(ps.total_ac) FILTER (WHERE ps.observed_at < $1) AS start_solved
			FROM eligible u LEFT JOIN ojdata.platform_snapshots ps ON ps.user_id = u.id AND ps.platform = 'LEETCODE' GROUP BY u.id)
		SELECT count(*) FILTER (WHERE end_solved IS NOT NULL), count(*) FILTER (WHERE start_solved IS NOT NULL),
		COALESCE(sum(end_solved) FILTER (WHERE end_solved IS NOT NULL), 0)::bigint,
		COALESCE(sum(end_solved - start_solved) FILTER (WHERE start_solved IS NOT NULL AND end_solved IS NOT NULL), 0)::bigint,
		count(*) FILTER (WHERE start_solved IS NOT NULL AND end_solved IS NOT NULL AND end_solved > start_solved) FROM snap`
	var inc int64
	if err := s.querier(ctx).QueryRow(ctx, query, from, to).Scan(&d.Leetcode.SnapshotUsers, &d.Leetcode.BaselineUsers, &d.Leetcode.SolvedTotal, &inc, &d.Leetcode.IncreasedUsers); err != nil {
		return fmt.Errorf("report ojd leetcode: %w", err)
	}
	if d.Leetcode.BaselineUsers > 0 {
		d.Leetcode.SolvedIncrease = &inc
	}
	return nil
}
