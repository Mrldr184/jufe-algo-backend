package repo

// Class statistics scoped reads (task-63): class daily activity and leader teams.
//
// OJD read-model jobs/read paths may read iam/org/team/ojdata per ADR-019; these
// two queries are class-scoped and bounded to 365 days / active teams only.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
)

var _ app.ClassStatsRepo = (*Repo)(nil)

// classMembershipColumn maps the ORG class type to its memberships column.
func classMembershipColumn(classType string) (string, error) {
	switch classType {
	case "ELECTIVE":
		return "elective_class_id", nil
	case "ADMIN", "":
		return "admin_class_id", nil
	default:
		return "", fmt.Errorf("ojdata: unknown class type %q", classType)
	}
}

// ClassDailyActivity groups class members' complete-stream submissions by day.
func (r *Repo) ClassDailyActivity(ctx context.Context, classID, classType string, from, to time.Time) ([]app.DailyActivity, error) {
	uid, err := uuid.Parse(classID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: class id %q: %w", classID, err)
	}
	column, err := classMembershipColumn(classType)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(`
SELECT to_char((s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD') AS day,
       count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') AS ac,
       count(DISTINCT s.user_id) AS active_users
FROM ojdata.submissions s
JOIN org.memberships m ON m.user_id = s.user_id AND m.%s = $1
WHERE s.platform <> 'LEETCODE'
  AND s.submitted_at >= $2 AND s.submitted_at < $3
GROUP BY day
ORDER BY day`, column)
	rows, err := r.pool.Query(ctx, query, uid, from, to)
	if err != nil {
		return nil, fmt.Errorf("ojdata: class daily activity: %w", err)
	}
	defer rows.Close()
	var out []app.DailyActivity
	for rows.Next() {
		var day app.DailyActivity
		if err := rows.Scan(&day.Date, &day.AC, &day.ActiveUsers); err != nil {
			return nil, fmt.Errorf("ojdata: scan class daily activity: %w", err)
		}
		out = append(out, day)
	}
	return out, rows.Err()
}

// ClassLeaderTeams lists ACTIVE teams whose LEADER currently belongs to the class.
func (r *Repo) ClassLeaderTeams(ctx context.Context, classID, classType string) ([]app.TeamBrief, error) {
	uid, err := uuid.Parse(classID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: class id %q: %w", classID, err)
	}
	column, err := classMembershipColumn(classType)
	if err != nil {
		return nil, err
	}
	query := fmt.Sprintf(`
SELECT DISTINCT t.id, t.name, t.status
FROM team.teams t
JOIN team.team_members tm ON tm.team_id = t.id AND tm.role = 'LEADER'
JOIN org.memberships m ON m.user_id = tm.user_id AND m.%s = $1
WHERE t.status = 'ACTIVE'
ORDER BY t.name, t.id`, column)
	rows, err := r.pool.Query(ctx, query, uid)
	if err != nil {
		return nil, fmt.Errorf("ojdata: class leader teams: %w", err)
	}
	defer rows.Close()
	var out []app.TeamBrief
	for rows.Next() {
		var brief app.TeamBrief
		var id uuid.UUID
		if err := rows.Scan(&id, &brief.Name, &brief.Status); err != nil {
			return nil, fmt.Errorf("ojdata: scan class team: %w", err)
		}
		brief.ID = id.String()
		out = append(out, brief)
	}
	return out, rows.Err()
}
