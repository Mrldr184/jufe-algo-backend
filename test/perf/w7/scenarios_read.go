package w7perf_test

// W7-03 read-path scenarios: personal statistics / heatmap / platforms, class and
// team statistics, four ranking scopes, task judging (PROBLEM + COUNT over a 250-member
// class), plus snapshot cold rebuild and the full periodic refresh.
//
// Budgets are declared here, before any sample, and cite their source (《测试怎么做》 /
// 《数据长什么样》 / W3b-09). A miss fails the scenario; nothing is tuned after the fact.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	budgetRead     = 300 * time.Millisecond
	budgetClass    = 500 * time.Millisecond
	budgetRanking  = 150 * time.Millisecond
	budgetCold     = 500 * time.Millisecond
	budgetRefresh  = 60 * time.Second
	readIterations = 100
	heavyIter      = 50
	taskIter       = 100
	readWarmups    = 3
)

func heatmapPath(userID string) string {
	from := perfNow.AddDate(0, 0, -364).Format("2006-01-02")
	to := perfNow.Format("2006-01-02")
	return fmt.Sprintf("/api/users/%s/statistics/heatmap?from=%s&to=%s&mode=submit", userID, from, to)
}

// measureReadPaths runs every synchronous read scenario through the real router.
func (s *perfStack) measureReadPaths(ctx context.Context, student, teacher sessionState) []scenarioResult {
	fx := s.Fixture
	user := fx.Users[0]
	classTypical := fx.Classes[perfClassTypical]
	classStress := fx.Classes[0]
	teamTypical := fx.Teams[0]
	reads := []struct {
		name       string
		path       string
		budget     time.Duration
		iterations int
	}{
		{"personal-statistics-career", "/api/users/" + user + "/statistics?period=CAREER", budgetRead, readIterations},
		{"personal-statistics-week", "/api/users/" + user + "/statistics?period=WEEK", budgetRead, readIterations},
		{"personal-statistics-today", "/api/users/" + user + "/statistics?period=TODAY", budgetRead, readIterations},
		{"personal-platforms", "/api/users/" + user + "/statistics/platforms", budgetRead, readIterations},
		{"heatmap-365d-submit", heatmapPath(user), budgetRead, readIterations},
		{"heatmap-365d-ac", strings.Replace(heatmapPath(user), "mode=submit", "mode=ac", 1), budgetRead, readIterations},
		{"class-statistics-typical", "/api/classes/" + classTypical + "/statistics", budgetClass, readIterations},
		{"class-statistics-250", "/api/classes/" + classStress + "/statistics", budgetClass, heavyIter},
		{"team-statistics", "/api/teams/" + teamTypical + "/statistics", budgetRead, readIterations},
		{"ranking-global-career", "/api/rankings?scope=GLOBAL&period=CAREER&limit=50", budgetRanking, readIterations},
		{"ranking-global-week", "/api/rankings?scope=GLOBAL&period=WEEK&limit=50", budgetRanking, readIterations},
		{"ranking-class-career", "/api/rankings?scope=CLASS&scope_id=" + classStress + "&period=CAREER&limit=50", budgetRanking, readIterations},
		{"ranking-class-week", "/api/rankings?scope=CLASS&scope_id=" + classStress + "&period=WEEK&limit=50", budgetRanking, readIterations},
		{"ranking-team-career", "/api/rankings?scope=TEAM&scope_id=" + teamTypical + "&period=CAREER&limit=50", budgetRanking, readIterations},
		{"ranking-team-week", "/api/rankings?scope=TEAM&scope_id=" + teamTypical + "&period=WEEK&limit=50", budgetRanking, readIterations},
		{"task-statistics-class250", "/api/tasks/" + fx.TaskClass250 + "/statistics", budgetRead, taskIter},
		{"task-progress-class250", "/api/tasks/" + fx.TaskClass250 + "/progress", budgetClass, heavyIter},
		{"task-statistics-team10", "/api/tasks/" + fx.TaskTeam10 + "/statistics", budgetRead, readIterations},
	}
	results := make([]scenarioResult, 0, len(reads))
	for _, read := range reads {
		cookie := student.Cookie
		if strings.HasPrefix(read.name, "task-") {
			cookie = teacher.Cookie
		}
		results = append(results, s.measureSequential(ctx, "READ", read.name, read.path,
			cookie, read.budget, read.iterations, readWarmups))
	}
	return results
}

// measureSnapshotLifecycle covers cold rebuild (cache loss recovery) and the full
// periodic refresh (142 snapshots: 2 GLOBAL + 20 CLASS + 50 TEAM, CAREER/WEEK).
func (s *perfStack) measureSnapshotLifecycle(ctx context.Context, student sessionState) []scenarioResult {
	client := s.newClient()
	cold := s.measureOp(ctx, "READ", "ranking-global-career-cold-rebuild", budgetCold, 10, 2, nil,
		func() error {
			if _, err := s.Pool.Exec(ctx,
				`DELETE FROM ojdata.ranking_snapshots WHERE scope_type='GLOBAL' AND scope_id IS NULL AND period='CAREER'`); err != nil {
				return err
			}
			return s.expectStatusOK(ctx, client, "/api/rankings?scope=GLOBAL&period=CAREER&limit=50", student.Cookie)
		})
	refreshRuns := 3
	refresh := s.measureOp(ctx, "READ", "ranking-refresh-all-cold", budgetRefresh, refreshRuns, 1,
		map[string]string{"snapshots": "142 (2 GLOBAL + 20 CLASS + 50 TEAM) x CAREER/WEEK"}, func() error {
			if _, err := s.Pool.Exec(ctx, `DELETE FROM ojdata.ranking_snapshots`); err != nil {
				return err
			}
			return s.OJD.Rankings.RefreshAll(ctx)
		})
	return []scenarioResult{cold, refresh}
}

// --- EXPLAIN evidence -------------------------------------------------------

type planEvidence struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
	Plan string `json:"plan"`
}

func (s *perfStack) capturePlans(ctx context.Context) []planEvidence {
	fx := s.Fixture
	allUsers := make([]uuid.UUID, 0, len(fx.Users))
	for _, raw := range fx.Users {
		allUsers = append(allUsers, uuid.MustParse(raw))
	}
	classMembers := make([]uuid.UUID, 0, perfExportClass)
	for _, raw := range fx.Users[:perfExportClass] {
		classMembers = append(classMembers, uuid.MustParse(raw))
	}
	keys := make([]string, 0, perfKeysPerPlat)
	for k := 0; k < perfKeysPerPlat; k++ {
		keys = append(keys, problemKey(0, k))
	}
	windowFrom := perfNow.AddDate(-1, 0, 0)
	windowTo := perfNow.AddDate(0, 0, 1)
	plans := []planEvidence{}
	add := func(name, sql string, args ...any) {
		plan, err := s.explain(ctx, sql, args...)
		if err != nil {
			plans = append(plans, planEvidence{Name: name, SQL: sql, Plan: "EXPLAIN failed: " + err.Error()})
			return
		}
		plans = append(plans, planEvidence{Name: name, SQL: sql, Plan: plan})
	}
	add("CountExportSubmissions 200k / 500 members", `
SELECT count(*)::bigint FROM ojdata.submissions
WHERE user_id = ANY($1::uuid[])`, allUsers)
	add("SolvedKeys 250 members / Codeforces", `
SELECT user_id, problem_key FROM ojdata.v_solved_problems
WHERE user_id = ANY($1::uuid[]) AND platform = $2::text AND problem_key = ANY($3::text[])`,
		classMembers, "CODEFORCES", keys)
	add("CountDistinctACInWindow 250 members / 365d", `
SELECT user_id, count(DISTINCT (platform, problem_key))::bigint AS ac_count FROM ojdata.submissions
WHERE user_id = ANY($1::uuid[]) AND verdict = 'AC' AND platform <> 'LEETCODE'
  AND submitted_at >= $2::timestamptz AND submitted_at < $3::timestamptz
GROUP BY user_id`, classMembers, windowFrom, windowTo)
	add("ClassDailyActivity 250 members / 365d", `
SELECT to_char((s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD') AS day,
       count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') AS ac,
       count(DISTINCT s.user_id) AS active_users
FROM ojdata.submissions s
JOIN org.memberships m ON m.user_id = s.user_id AND m.admin_class_id = $1
WHERE s.platform <> 'LEETCODE' AND s.submitted_at >= $2 AND s.submitted_at < $3
GROUP BY day ORDER BY day`, fx.Classes[0], windowFrom, windowTo)
	add("ClassLeaderTeams 250-member class", `
SELECT DISTINCT t.id, t.name, t.status
FROM team.teams t
JOIN team.team_members tm ON tm.team_id = t.id AND tm.role = 'LEADER'
JOIN org.memberships m ON m.user_id = tm.user_id AND m.admin_class_id = $1::uuid
WHERE t.status = 'ACTIVE'
ORDER BY t.name, t.id`, fx.Classes[0])
	var snapshotID string
	if err := s.Pool.QueryRow(ctx, `SELECT id FROM ojdata.ranking_snapshots LIMIT 1`).Scan(&snapshotID); err == nil {
		add("ListRankingEntries hot read", `
SELECT snapshot_id, rank, user_id, score, week_score, last_submit_at, meta
FROM ojdata.ranking_entries WHERE snapshot_id = $1::uuid AND rank > $2::int
ORDER BY rank ASC LIMIT $3::int`, snapshotID, 0, 50)
	}
	return plans
}

func (s *perfStack) explain(ctx context.Context, sql string, args ...any) (string, error) {
	rows, err := s.Pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+sql, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	lines := make([]string, 0, 32)
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), rows.Err()
}

// planSummary collapses one plan to the top node plus the indexes it uses.
func planSummary(plan string) (string, []string, bool) {
	top := ""
	indexes := []string{}
	seqScan := false
	for i, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		if i == 0 && trimmed != "" {
			top = trimmed
			if idx := strings.Index(top, "  (cost="); idx >= 0 {
				top = top[:idx]
			}
		}
		if strings.Contains(trimmed, "Seq Scan") {
			seqScan = true
		}
		for _, marker := range []string{"Index Only Scan using ", "Index Scan using ", "Bitmap Index Scan on "} {
			if idx := strings.Index(trimmed, marker); idx >= 0 {
				fields := strings.Fields(trimmed[idx+len(marker):])
				if len(fields) > 0 {
					indexes = appendUnique(indexes, strings.Trim(fields[0], "("))
				}
			}
		}
	}
	sort.Strings(indexes)
	return top, indexes, seqScan
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
