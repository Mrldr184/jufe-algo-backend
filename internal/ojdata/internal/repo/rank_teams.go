package repo

// Batch ranking read for class statistics: ONE query for every leader team of a
// class instead of the previous RankTeam-per-team loop.
//
// The SQL keeps the exact CTEs / joins / filters / ordering of the sqlc RankTeam
// query; only the team predicate changes from "tm.team_id = $1" to
// "tm.team_id = ANY($1)" and the team id is returned so rows can be grouped in Go.
// That is what makes batch results identical to per-team RankTeam results
// (including score tiebreak and empty teams).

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
WITH solved AS (
    SELECT user_id,
           count(*) FILTER (WHERE platform <> 'LEETCODE') AS non_ll,
           count(*) FILTER (WHERE platform = 'LEETCODE') AS ll_solved
    FROM ojdata.solved_problems GROUP BY user_id
), ll_stats AS (
    SELECT user_id, max(total_ac) FILTER (WHERE platform = 'LEETCODE') AS ll_total
    FROM ojdata.platform_stats GROUP BY user_id
), week AS (
    SELECT user_id, count(DISTINCT (platform, problem_key)) AS cnt
    FROM ojdata.submissions
    WHERE verdict = 'AC' AND platform <> 'LEETCODE'
      AND submitted_at >= $3::timestamptz
      AND submitted_at < $4::timestamptz
    GROUP BY user_id
), last AS (
    SELECT user_id, max(submitted_at) AS m FROM ojdata.submissions GROUP BY user_id
)
SELECT tm.team_id, u.id, u.username, u.name, u.role,
       COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0)) AS score,
       COALESCE(week.cnt, 0) AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       team.name AS team_name
FROM iam.users u
JOIN team.team_members tm ON tm.user_id = u.id AND tm.team_id = ANY($1::uuid[])
LEFT JOIN team.teams team ON team.id = tm.team_id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN solved ON solved.user_id = u.id
LEFT JOIN ll_stats ON ll_stats.user_id = u.id
LEFT JOIN week ON week.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY tm.team_id ASC,
         CASE WHEN $2::text = 'WEEK'
              THEN COALESCE(week.cnt, 0)
              ELSE COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0))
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
