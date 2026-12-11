//go:build integration

package perfseed

// Evidence collection: EXPLAIN (ANALYZE, BUFFERS) for each judging query plus
// latency percentiles from real round trips (time.Now around a drained query, no
// sleeps and no artificial delays).

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SolvedKeys 读视图 v_solved_problems（00005 后没有派生表；底层是 AC 部分索引）。
const solvedKeysSQL = `
SELECT user_id, problem_key
FROM ojdata.v_solved_problems
WHERE user_id = ANY($1::uuid[])
  AND platform = $2::text
  AND problem_key = ANY($3::text[])`

const countACSQL = `
SELECT user_id, count(DISTINCT (platform, problem_key))::bigint AS ac_count
FROM ojdata.submissions
WHERE user_id = ANY($1::uuid[])
  AND verdict = 'AC'
  AND platform <> 'LEETCODE'
  AND submitted_at >= $2::timestamptz
  AND submitted_at < $3::timestamptz
GROUP BY user_id`

const taskListSQL = `
SELECT t.id, t.title, t.start_at, t.due_at
FROM task.tasks t
WHERE t.status = 'ACTIVE'
  AND EXISTS (
      SELECT 1 FROM task.task_targets tt
      WHERE tt.task_id = t.id
        AND tt.target_type = 'CLASS'
        AND tt.target_id = ANY($1::uuid[]))
ORDER BY t.due_at DESC
LIMIT 50`

const taskDetailSQL = `
SELECT id, title, description, creator_id, creator_role, start_at, due_at, status, created_at
FROM task.tasks
WHERE id = $1::uuid`

const taskItemsSQL = `
SELECT id, task_id, type, sort, platform, problem_key, problem_name,
       problem_url, target_count, manual_title, manual_desc
FROM task.task_items
WHERE task_id = $1::uuid
ORDER BY sort`

const taskTargetsSQL = `
SELECT id, task_id, target_type, target_id
FROM task.task_targets
WHERE task_id = $1::uuid`

const checksSQL = `
SELECT task_id, item_id, user_id, checked_by, note, checked_at
FROM task.task_checks
WHERE task_id = $1::uuid
ORDER BY user_id`

type queryCase struct {
	Name string
	SQL  string
	Args []any
	Note string
}

// LatencyStats is one query's measured distribution.
type LatencyStats struct {
	Name    string
	Note    string
	Samples int
	Rows    int
	Min     time.Duration
	P50     time.Duration
	P95     time.Duration
	Max     time.Duration
	Avg     time.Duration
}

func fixtureQueries(fx *fixture) []queryCase {
	classUsers := fx.classMembers[fx.classIDs[0]]
	keys := problemKeys(fx.platforms[0], KeysPerPlatform)
	return []queryCase{
		{Name: "SolvedKeys / 500-user batch", SQL: solvedKeysSQL,
			Args: []any{fx.userIDs, fx.platforms[0].name, keys}, Note: "TASK PROBLEM item, whole cohort"},
		{Name: "SolvedKeys / one class", SQL: solvedKeysSQL,
			Args: []any{classUsers, fx.platforms[0].name, keys}, Note: "TASK PROBLEM item, CLASS target"},
		{Name: "CountDistinctACInWindow / 500-user batch", SQL: countACSQL,
			Args: []any{fx.userIDs, fx.windowFrom, fx.windowTo}, Note: "30-day COUNT window"},
		{Name: "CountDistinctACInWindow / one class", SQL: countACSQL,
			Args: []any{classUsers, fx.windowFrom, fx.windowTo}, Note: "30-day COUNT window, CLASS target"},
		{Name: "Task list by target", SQL: taskListSQL,
			Args: []any{[]uuid.UUID{fx.classIDs[0]}}, Note: "EXISTS on task_targets + status/due"},
		{Name: "Task detail", SQL: taskDetailSQL, Args: []any{fx.taskIDs[0]}, Note: "tasks by PK"},
		{Name: "Task items", SQL: taskItemsSQL, Args: []any{fx.taskIDs[0]}, Note: "items by task"},
		{Name: "Task targets", SQL: taskTargetsSQL, Args: []any{fx.taskIDs[0]}, Note: "targets by task"},
		{Name: "Checks by task", SQL: checksSQL, Args: []any{fx.taskIDs[0]}, Note: "manual checks by task"},
	}
}

func problemKeys(spec platformSpec, n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = spec.key(i)
	}
	return keys
}

// PlanResult keeps one raw EXPLAIN (ANALYZE, BUFFERS) output.
type PlanResult struct {
	Name string
	SQL  string
	Plan string
}

func explainFixture(ctx context.Context, pool *pgxpool.Pool, fx *fixture) ([]PlanResult, error) {
	cases := fixtureQueries(fx)
	out := make([]PlanResult, 0, len(cases))
	for _, c := range cases {
		plan, err := explainQuery(ctx, pool, c)
		if err != nil {
			return nil, fmt.Errorf("perfseed: explain %s: %w", c.Name, err)
		}
		out = append(out, PlanResult{Name: c.Name, SQL: c.SQL, Plan: plan})
	}
	return out, nil
}

func explainQuery(ctx context.Context, pool *pgxpool.Pool, c queryCase) (string, error) {
	rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT TEXT) "+c.SQL, c.Args...)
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
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

func benchmarkFixture(ctx context.Context, pool *pgxpool.Pool, fx *fixture, samples int) ([]LatencyStats, error) {
	cases := fixtureQueries(fx)
	out := make([]LatencyStats, 0, len(cases))
	for _, c := range cases {
		stats, err := measureQuery(ctx, pool, c, samples)
		if err != nil {
			return nil, fmt.Errorf("perfseed: benchmark %s: %w", c.Name, err)
		}
		out = append(out, stats)
	}
	return out, nil
}

// measureQuery warms up once, then times every drained execution.
func measureQuery(ctx context.Context, pool *pgxpool.Pool, c queryCase, samples int) (LatencyStats, error) {
	if _, err := drainQuery(ctx, pool, c); err != nil {
		return LatencyStats{}, err
	}
	durations := make([]time.Duration, 0, samples)
	rows := 0
	for i := 0; i < samples; i++ {
		start := time.Now()
		n, err := drainQuery(ctx, pool, c)
		elapsed := time.Since(start)
		if err != nil {
			return LatencyStats{}, err
		}
		rows = n
		durations = append(durations, elapsed)
	}
	return statsFromDurations(c, durations, rows), nil
}

func drainQuery(ctx context.Context, pool *pgxpool.Pool, c queryCase) (int, error) {
	rows, err := pool.Query(ctx, c.SQL, c.Args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		_ = rows.RawValues()
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

func statsFromDurations(c queryCase, durations []time.Duration, rows int) LatencyStats {
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var total time.Duration
	for _, d := range sorted {
		total += d
	}
	return LatencyStats{
		Name: c.Name, Note: c.Note, Samples: len(sorted), Rows: rows,
		Min: sorted[0], Max: sorted[len(sorted)-1], Avg: total / time.Duration(len(sorted)),
		P50: percentile(sorted, 0.50), P95: percentile(sorted, 0.95),
	}
}

// percentile uses the nearest-rank method (no interpolation).
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// PlanSummary is the cheap, text-level reading of an EXPLAIN output used by the
// report. The full plan stays in explain.md.
type PlanSummary struct {
	TopNode string
	SeqScan bool
	Indexes []string
}

func summarizePlan(plan string) PlanSummary {
	summary := PlanSummary{}
	for i, line := range strings.Split(plan, "\n") {
		trimmed := strings.TrimSpace(line)
		if i == 0 && trimmed != "" {
			summary.TopNode = trimCost(strings.TrimPrefix(trimmed, "-> "))
		}
		if strings.Contains(trimmed, "Seq Scan") {
			summary.SeqScan = true
		}
		if name := indexName(trimmed); name != "" {
			summary.Indexes = appendUnique(summary.Indexes, name)
		}
	}
	return summary
}

// indexName extracts the index used by Index Scan / Index Only Scan / Bitmap
// Index Scan nodes. Seq Scan carries no index name.
func indexName(line string) string {
	for _, marker := range []string{"using ", "Bitmap Index Scan on "} {
		idx := strings.Index(line, marker)
		if idx < 0 {
			continue
		}
		fields := strings.Fields(line[idx+len(marker):])
		if len(fields) > 0 {
			return strings.Trim(fields[0], "(")
		}
	}
	return ""
}

func trimCost(node string) string {
	if idx := strings.Index(node, "  (cost="); idx >= 0 {
		return node[:idx]
	}
	return node
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
