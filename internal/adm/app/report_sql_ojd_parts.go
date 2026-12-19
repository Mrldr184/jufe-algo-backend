package app

import (
	"context"
	"fmt"
	"time"
)

// ReportRanking returns one aggregate row per currently eligible member (zero included).
func (s *sqlReportSources) ReportRanking(ctx context.Context, from, to time.Time) (OJDReportRanking, error) {
	const query = `WITH eligible AS (SELECT u.id, u.name FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false),
	hist AS (SELECT s.user_id, max(s.submitted_at) AS last_submit FROM ojdata.submissions s GROUP BY s.user_id)
	SELECT u.id::text, u.name, COALESCE(c.name, '')::text, count(s.id)::bigint,
		count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint,
		count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint,
		count(DISTINCT (s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date)::bigint, h.last_submit
	FROM eligible u LEFT JOIN org.memberships m ON m.user_id = u.id
	LEFT JOIN org.classes c ON c.id = m.admin_class_id
	LEFT JOIN hist h ON h.user_id = u.id
	LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= $1 AND s.submitted_at < $2
	GROUP BY u.id, u.name, c.name, h.last_submit ORDER BY u.id`
	rows, err := s.querier(ctx).Query(ctx, query, from, to)
	if err != nil {
		return OJDReportRanking{}, fmt.Errorf("report ojd ranking: %w", err)
	}
	defer rows.Close()
	var out OJDReportRanking
	for rows.Next() {
		var m OJDReportMember
		if err := rows.Scan(&m.UserID, &m.Name, &m.AdminClass, &m.Submits, &m.ACSubmits, &m.SolvedPairs, &m.ActiveDays, &m.LastSubmit); err != nil {
			return OJDReportRanking{}, fmt.Errorf("scan ojd ranking: %w", err)
		}
		out.Members = append(out.Members, m)
	}
	if err := rows.Err(); err != nil {
		return OJDReportRanking{}, fmt.Errorf("report ojd ranking rows: %w", err)
	}
	return out, nil
}

// ReportClasses aggregates all ACTIVE classes in one query; membership predicates
// match ojdata ranking class stats exactly (admin_class_id vs elective_class_id).
func (s *sqlReportSources) ReportClasses(ctx context.Context, from, to time.Time) ([]OJDReportClass, error) {
	const query = `SELECT c.name, c.type, count(DISTINCT u.id)::bigint,
		count(DISTINCT u.id) FILTER (WHERE s.id IS NOT NULL)::bigint,
		count(s.id)::bigint, count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint,
		count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint
	FROM org.classes c
	LEFT JOIN org.memberships m ON (c.type = 'ADMIN' AND m.admin_class_id = c.id) OR (c.type = 'ELECTIVE' AND m.elective_class_id = c.id)
	LEFT JOIN iam.users u ON u.id = m.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
	LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= $1 AND s.submitted_at < $2
	WHERE c.status = 'ACTIVE' GROUP BY c.id, c.name, c.type
	ORDER BY count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') DESC,
		count(s.id) FILTER (WHERE s.verdict = 'AC') DESC, count(s.id) DESC, c.name ASC, c.id ASC`
	rows, err := s.querier(ctx).Query(ctx, query, from, to)
	if err != nil {
		return nil, fmt.Errorf("report ojd classes: %w", err)
	}
	defer rows.Close()
	var out []OJDReportClass
	for rows.Next() {
		var r OJDReportClass
		if err := rows.Scan(&r.Name, &r.Type, &r.Members, &r.ActiveMembers, &r.Submits, &r.ACSubmits, &r.SolvedPairs); err != nil {
			return nil, fmt.Errorf("scan ojd class: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("report ojd classes rows: %w", err)
	}
	return out, nil
}

// ReportTeams aggregates all ACTIVE teams once; only eligible current members count.
func (s *sqlReportSources) ReportTeams(ctx context.Context, from, to time.Time) ([]OJDReportTeam, error) {
	const query = `SELECT t.name, count(DISTINCT u.id)::bigint,
		count(DISTINCT u.id) FILTER (WHERE s.id IS NOT NULL)::bigint, count(s.id)::bigint,
		count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint,
		count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint
	FROM team.teams t LEFT JOIN team.team_members tm ON tm.team_id = t.id
	LEFT JOIN iam.users u ON u.id = tm.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
	LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= $1 AND s.submitted_at < $2
	WHERE t.status = 'ACTIVE' GROUP BY t.id, t.name
	ORDER BY count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') DESC,
		count(s.id) FILTER (WHERE s.verdict = 'AC') DESC, count(s.id) DESC, t.name ASC, t.id ASC`
	rows, err := s.querier(ctx).Query(ctx, query, from, to)
	if err != nil {
		return nil, fmt.Errorf("report ojd teams: %w", err)
	}
	defer rows.Close()
	var out []OJDReportTeam
	for rows.Next() {
		var r OJDReportTeam
		if err := rows.Scan(&r.Name, &r.Members, &r.ActiveMembers, &r.Submits, &r.ACSubmits, &r.SolvedPairs); err != nil {
			return nil, fmt.Errorf("scan ojd team: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("report ojd teams rows: %w", err)
	}
	return out, nil
}

// ReportContests lists contests starting in the window that have at least one eligible participant row.
func (s *sqlReportSources) ReportContests(ctx context.Context, from, to time.Time) ([]OJDReportContest, error) {
	const query = `SELECT c.name, c.platform, c.start_at, count(*)::bigint,
		COALESCE(sum(p.ac_count), 0)::bigint, COALESCE(max(p.ac_count), 0)::bigint
	FROM ojdata.contests c JOIN ojdata.contest_participations p ON p.contest_id = c.id
	JOIN iam.users u ON u.id = p.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
	WHERE c.start_at >= $1 AND c.start_at < $2 GROUP BY c.id, c.name, c.platform, c.start_at
	ORDER BY c.start_at ASC, c.platform ASC, c.name ASC, c.id ASC`
	rows, err := s.querier(ctx).Query(ctx, query, from, to)
	if err != nil {
		return nil, fmt.Errorf("report ojd contests: %w", err)
	}
	defer rows.Close()
	var out []OJDReportContest
	for rows.Next() {
		var r OJDReportContest
		if err := rows.Scan(&r.Name, &r.Platform, &r.StartAt, &r.Participants, &r.ACTotal, &r.ACMax); err != nil {
			return nil, fmt.Errorf("scan ojd contest: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("report ojd contests rows: %w", err)
	}
	return out, nil
}

// ReportAchievements counts eligible unlocks and returns the per-badge distribution.
func (s *sqlReportSources) ReportAchievements(ctx context.Context, from, to time.Time) (OJDReportAchievements, error) {
	q := s.querier(ctx)
	var out OJDReportAchievements
	if err := q.QueryRow(ctx, eligibleUsersCTE+`SELECT count(*), count(DISTINCT a.user_id)
		FROM eligible u JOIN ojdata.achievement_unlocks a ON a.user_id = u.id
		WHERE a.unlocked_at >= $1 AND a.unlocked_at < $2`, from, to).Scan(&out.Unlocks, &out.UnlockedMembers); err != nil {
		return OJDReportAchievements{}, fmt.Errorf("report ojd achievements: %w", err)
	}
	rows, err := q.Query(ctx, eligibleUsersCTE+`SELECT a.achievement_key, count(*)::bigint FROM eligible u
		JOIN ojdata.achievement_unlocks a ON a.user_id = u.id
		WHERE a.unlocked_at >= $1 AND a.unlocked_at < $2 GROUP BY a.achievement_key`, from, to)
	if err != nil {
		return OJDReportAchievements{}, fmt.Errorf("report ojd achievement badges: %w", err)
	}
	defer rows.Close()
	out.Counts = make(map[string]int64)
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return OJDReportAchievements{}, fmt.Errorf("scan ojd achievement badge: %w", err)
		}
		out.Counts[key] = n
	}
	if err := rows.Err(); err != nil {
		return OJDReportAchievements{}, fmt.Errorf("report ojd achievement rows: %w", err)
	}
	return out, nil
}
