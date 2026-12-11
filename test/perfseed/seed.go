//go:build integration

package perfseed

// Seeding orchestration: connect, ensure the baseline schema, remove only this
// fixture's rows, load the fixture, refresh planner statistics, then collect the
// EXPLAIN/latency evidence. All row ownership is expressed by the perf_ / perf-
// prefixes; no database is ever dropped.

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixture struct {
	startedAt    time.Time
	spanStart    time.Time
	windowFrom   time.Time
	windowTo     time.Time
	userIDs      []uuid.UUID
	teacherID    uuid.UUID
	classIDs     []uuid.UUID
	classMembers map[uuid.UUID][]uuid.UUID
	teamIDs      []uuid.UUID
	teamMembers  map[uuid.UUID][]uuid.UUID
	taskIDs      []uuid.UUID
	platforms    []platformSpec
}

// Execute seeds the fixture and writes explain.md + PERF-BASELINE.md into outDir.
func Execute(ctx context.Context, dsn string, cfg Config, outDir string) (*Report, error) {
	if err := ValidateDSN(dsn); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	totalStart := time.Now()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("perfseed: connect: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("perfseed: ping: %w", err)
	}
	applied, err := ensureBaseline(ctx, pool)
	if err != nil {
		return nil, err
	}
	if err := cleanupFixture(ctx, pool); err != nil {
		return nil, err
	}
	seedStart := time.Now()
	fx, err := seedAll(ctx, pool, cfg, totalStart)
	if err != nil {
		return nil, err
	}
	seedDuration := time.Since(seedStart)
	if err := analyzeFixture(ctx, pool); err != nil {
		return nil, err
	}
	pgVersion, err := serverVersion(ctx, pool)
	if err != nil {
		return nil, err
	}
	counts, err := fixtureCounts(ctx, pool)
	if err != nil {
		return nil, err
	}
	plans, err := explainFixture(ctx, pool, fx)
	if err != nil {
		return nil, err
	}
	latencies, err := benchmarkFixture(ctx, pool, fx, cfg.Samples)
	if err != nil {
		return nil, err
	}
	report := &Report{
		GeneratedAt: time.Now(), Config: cfg, DSN: displayDSN(dsn),
		PGVersion: pgVersion, BaselineApplied: applied,
		SeedDuration: seedDuration, TotalDuration: time.Since(totalStart),
		Counts: counts, Latencies: latencies, Plans: plans,
	}
	if err := writeReports(outDir, report); err != nil {
		return nil, err
	}
	return report, nil
}

// seedAll loads people/org/team, facts and tasks in dependency order.
func seedAll(ctx context.Context, pool *pgxpool.Pool, cfg Config, started time.Time) (*fixture, error) {
	fx := &fixture{
		startedAt:    started,
		spanStart:    started.AddDate(-2, 0, 0),
		windowTo:     started,
		windowFrom:   started.AddDate(0, 0, -WindowDays),
		classMembers: make(map[uuid.UUID][]uuid.UUID, cfg.Classes),
		teamMembers:  make(map[uuid.UUID][]uuid.UUID, cfg.Teams),
		platforms:    platformSpecs(),
	}
	if err := seedPeople(ctx, pool, cfg, fx); err != nil {
		return nil, err
	}
	if err := seedSubmissions(ctx, pool, cfg, fx); err != nil {
		return nil, err
	}
	if err := seedTasks(ctx, pool, cfg, fx); err != nil {
		return nil, err
	}
	return fx, nil
}

// ensureBaseline applies the whole migrations/ chain when iam.users is absent.
// The migrations are themselves idempotent (CREATE ... IF NOT EXISTS)；00005 删除
// 派生表并创建 platform_snapshots + 两个视图，只灌 00001 会让读侧（视图）全红。
func ensureBaseline(ctx context.Context, pool *pgxpool.Pool) (bool, error) {
	var exists bool
	err := pool.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE n.nspname = 'iam' AND c.relname = 'users')`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("perfseed: check baseline schema: %w", err)
	}
	if exists {
		return false, nil
	}
	root, err := moduleRoot()
	if err != nil {
		return false, err
	}
	paths, err := filepath.Glob(filepath.Join(root, "migrations", "*.sql"))
	if err != nil {
		return false, fmt.Errorf("perfseed: list migrations: %w", err)
	}
	if len(paths) == 0 {
		return false, fmt.Errorf("perfseed: no migrations found under %s", filepath.Join(root, "migrations"))
	}
	sort.Strings(paths)
	var script strings.Builder
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return false, fmt.Errorf("perfseed: read migration %s: %w", path, readErr)
		}
		script.WriteString(stripGoose(string(raw)))
		script.WriteString("\n")
	}
	if _, err := pool.Exec(ctx, script.String()); err != nil {
		return false, fmt.Errorf("perfseed: apply baseline migrations: %w", err)
	}
	return true, nil
}

// cleanupFixture deletes only rows owned by the fixture prefixes. Tasks go first
// so their items/targets/checks cascade.
func cleanupFixture(ctx context.Context, pool *pgxpool.Pool) error {
	ids, err := perfUserIDs(ctx, pool)
	if err != nil {
		return err
	}
	taskSteps := []string{
		`DELETE FROM task.tasks WHERE starts_with(title, $1)`,
	}
	if err := execAll(ctx, pool, taskSteps, TaskPrefix); err != nil {
		return err
	}
	if len(ids) > 0 {
		userSteps := []string{
			`DELETE FROM ojdata.submissions WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM ojdata.platform_snapshots WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM team.team_members WHERE user_id = ANY($1::uuid[])`,
			`DELETE FROM org.memberships WHERE user_id = ANY($1::uuid[])`,
		}
		if err := execAll(ctx, pool, userSteps, ids); err != nil {
			return err
		}
	}
	nameSteps := []string{
		`DELETE FROM team.teams WHERE starts_with(name, $1)`,
		`DELETE FROM org.classes WHERE starts_with(name, $1)`,
	}
	if err := execAll(ctx, pool, nameSteps, TeamPrefix); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `DELETE FROM iam.users WHERE starts_with(username, $1)`, UserPrefix); err != nil {
		return fmt.Errorf("perfseed: cleanup users: %w", err)
	}
	return nil
}

// execAll runs the same parameter against each statement.
func execAll(ctx context.Context, pool *pgxpool.Pool, statements []string, arg any) error {
	for _, stmt := range statements {
		if _, err := pool.Exec(ctx, stmt, arg); err != nil {
			return fmt.Errorf("perfseed: cleanup %q: %w", firstLine(stmt), err)
		}
	}
	return nil
}

func perfUserIDs(ctx context.Context, pool *pgxpool.Pool) ([]uuid.UUID, error) {
	rows, err := pool.Query(ctx, `SELECT id FROM iam.users WHERE starts_with(username, $1)`, UserPrefix)
	if err != nil {
		return nil, fmt.Errorf("perfseed: list fixture users: %w", err)
	}
	defer rows.Close()
	ids := make([]uuid.UUID, 0, 512)
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("perfseed: scan fixture user: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("perfseed: iterate fixture users: %w", err)
	}
	return ids, nil
}

// analyzeFixture refreshes planner statistics after the bulk load so the recorded
// plans reflect the fixture instead of an empty-table estimate.
func analyzeFixture(ctx context.Context, pool *pgxpool.Pool) error {
	tables := []string{
		"iam.users", "org.classes", "org.memberships", "team.teams", "team.team_members",
		"ojdata.submissions", "ojdata.platform_snapshots",
		"task.tasks", "task.task_items", "task.task_targets", "task.task_checks",
	}
	for _, table := range tables {
		if _, err := pool.Exec(ctx, "ANALYZE "+table); err != nil {
			return fmt.Errorf("perfseed: analyze %s: %w", table, err)
		}
	}
	return nil
}

func serverVersion(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	var version string
	if err := pool.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
		return "", fmt.Errorf("perfseed: server version: %w", err)
	}
	return version, nil
}

// fixtureCounts reads the real row counts back from the database (evidence, not
// the generator's own counters).
func fixtureCounts(ctx context.Context, pool *pgxpool.Pool) ([]CountRow, error) {
	specs := []struct {
		label  string
		sql    string
		prefix string
	}{
		{"students", `SELECT count(*) FROM iam.users WHERE starts_with(username, $1) AND role = 'STUDENT'`, UserPrefix},
		{"teacher", `SELECT count(*) FROM iam.users WHERE starts_with(username, $1) AND role = 'TEACHER'`, UserPrefix},
		{"classes", `SELECT count(*) FROM org.classes WHERE starts_with(name, $1)`, ClassPrefix},
		{"memberships", `SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id = m.user_id WHERE starts_with(u.username, $1)`, UserPrefix},
		{"teams", `SELECT count(*) FROM team.teams WHERE starts_with(name, $1)`, TeamPrefix},
		{"team_members", `SELECT count(*) FROM team.team_members tm JOIN iam.users u ON u.id = tm.user_id WHERE starts_with(u.username, $1)`, UserPrefix},
		{"submissions", `SELECT count(*) FROM ojdata.submissions s JOIN iam.users u ON u.id = s.user_id WHERE starts_with(u.username, $1)`, UserPrefix},
		{"ac_submissions", `SELECT count(*) FROM ojdata.submissions s JOIN iam.users u ON u.id = s.user_id WHERE starts_with(u.username, $1) AND s.verdict = 'AC'`, UserPrefix},
		{"solved_problems(view)", `SELECT count(*) FROM ojdata.v_solved_problems p JOIN iam.users u ON u.id = p.user_id WHERE starts_with(u.username, $1)`, UserPrefix},
		{"tasks", `SELECT count(*) FROM task.tasks WHERE starts_with(title, $1)`, TaskPrefix},
		{"task_items", `SELECT count(*) FROM task.task_items i JOIN task.tasks t ON t.id = i.task_id WHERE starts_with(t.title, $1)`, TaskPrefix},
		{"task_targets", `SELECT count(*) FROM task.task_targets g JOIN task.tasks t ON t.id = g.task_id WHERE starts_with(t.title, $1)`, TaskPrefix},
		{"task_checks", `SELECT count(*) FROM task.task_checks c JOIN task.tasks t ON t.id = c.task_id WHERE starts_with(t.title, $1)`, TaskPrefix},
	}
	out := make([]CountRow, 0, len(specs))
	for _, spec := range specs {
		var n int64
		if err := pool.QueryRow(ctx, spec.sql, spec.prefix).Scan(&n); err != nil {
			return nil, fmt.Errorf("perfseed: count %s: %w", spec.label, err)
		}
		out = append(out, CountRow{Label: spec.label, Rows: n})
	}
	return out, nil
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("perfseed: getwd: %w", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("perfseed: go.mod not found above working directory")
		}
		dir = parent
	}
}

func stripGoose(raw string) string {
	lines := strings.Split(raw, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "-- +goose") || strings.HasPrefix(trimmed, "--+goose") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

func displayDSN(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "postgres://<unparsable>"
	}
	user := ""
	if parsed.User != nil {
		user = parsed.User.Username() + "@"
	}
	return fmt.Sprintf("%s://%s%s%s?%s", parsed.Scheme, user, parsed.Host, parsed.Path, parsed.RawQuery)
}
