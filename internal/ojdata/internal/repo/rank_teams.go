package repo

// Batch ranking read for class statistics: ONE query for every leader team of a
// class instead of the previous RankTeam-per-team loop.
//
// The SQL keeps the exact joins / filters / ordering of the sqlc RankTeam query;
// only the team predicate changes from "tm.team_id = $1" to
// "tm.team_id = ANY($1)" and the team id is returned so rows can be grouped in Go.
// That is what makes batch results identical to per-team RankTeam results
// (including score tiebreak and empty teams).
//
// Like RankTeam (and RankClass), the member set is pushed down: scope_users only
// contains members of the requested teams, and solved/week/last are computed per
// member through index-backed lateral scans instead of aggregating the global
// v_platform_totals / submissions. Equivalence derivation: see the RankClass
// comment in queries/ojdata_part2.sql.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/tx"
)

const rankTeamsSQL = `
WITH scope_users AS (
    SELECT DISTINCT tm.user_id
    FROM team.team_members tm
    JOIN iam.users u ON u.id = tm.user_id
    WHERE tm.team_id = ANY($1::uuid[])
      AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
), stats AS (
    SELECT s.user_id,
           (COALESCE(a.solved, 0) + COALESCE(snap.total_ac, 0))::bigint AS solved,
           COALESCE(w.week, 0)::bigint AS week
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS solved
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
    ) a ON true
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS week
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
          AND b.platform <> 'LEETCODE'
          AND b.submitted_at >= $3::timestamptz
          AND b.submitted_at < $4::timestamptz
    ) w ON true
    LEFT JOIN LATERAL (
        SELECT COALESCE(sum(x.total_ac), 0)::bigint AS total_ac
        FROM (
            SELECT max(ps.total_ac)::bigint AS total_ac
            FROM ojdata.platform_snapshots ps
            WHERE ps.user_id = s.user_id
            GROUP BY ps.platform
        ) x
    ) snap ON true
), last AS (
    SELECT s.user_id, l.m
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT max(b.submitted_at) AS m
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id
    ) l ON true
)
SELECT tm.team_id, u.id, u.username, u.name, u.role,
       COALESCE(stats.solved, 0)::bigint AS score,
       COALESCE(stats.week, 0)::bigint AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       team.name AS team_name
FROM iam.users u
JOIN team.team_members tm ON tm.user_id = u.id AND tm.team_id = ANY($1::uuid[])
LEFT JOIN team.teams team ON team.id = tm.team_id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN stats ON stats.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY tm.team_id ASC,
         CASE WHEN $2::text = 'WEEK'
              THEN COALESCE(stats.week, 0)
              ELSE COALESCE(stats.solved, 0)
         END DESC, u.id ASC
`

// rankTeamsQuerier is the subset shared by *pgxpool.Pool and pgx.Tx.
type rankTeamsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// RankTeams returns the ranked member rows of every requested team, grouped by team.
//
// Empty/unknown team ids simply have no rows, matching RankTeam's empty result.
func (r *Repo) RankTeams(ctx context.Context, teamIDs []string, period string, weekStart, now time.Time) (map[string][]app.RankSourceRow, error) {
	ids := make([]uuid.UUID, 0, len(teamIDs))
	for _, raw := range teamIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, domain.ErrInvalidScope
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return map[string][]app.RankSourceRow{}, nil
	}
	var querier rankTeamsQuerier = r.pool
	if ambient, ok := tx.FromContext(ctx); ok {
		querier = ambient
	}
	rows, err := querier.Query(ctx, rankTeamsSQL, ids, period, weekStart.UTC(), now.UTC())
	if err != nil {
		return nil, fmt.Errorf("ojdata: rank teams: %w", err)
	}
	defer rows.Close()
	out := make(map[string][]app.RankSourceRow, len(ids))
	for rows.Next() {
		var teamID, userID uuid.UUID
		var username, name, role string
		var score int32
		var weekScore int64
		var lastSubmit interface{}
		var classID *uuid.UUID
		var className, teamName pgtype.Text
		if err := rows.Scan(&teamID, &userID, &username, &name, &role, &score, &weekScore,
			&lastSubmit, &classID, &className, &teamName); err != nil {
			return nil, fmt.Errorf("ojdata: scan rank teams: %w", err)
		}
		out[teamID.String()] = append(out[teamID.String()], app.RankSourceRow{
			UserID: userID.String(), Username: username, Name: name, Role: role,
			Score: int64(score), WeekScore: weekScore, LastSubmit: timeOrNil(lastSubmit),
			ClassID: uuidText(classID), ClassName: textOrNilPtr(className),
			TeamID: uuidValue(teamID), TeamName: textOrNilPtr(teamName),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ojdata: iterate rank teams: %w", err)
	}
	return out, nil
}
