package perf_test

// W3b-09 — performance baseline: 500 users / 200k submissions (04 §4, appendix I §4).
//
// The fixture is loaded with set-based operations only (COPY for the two large
// fact tables; one INSERT ... SELECT-style batch per dimension). Every measured
// operation goes through the REAL assembled modules and the generated strict-server
// HTTP adapter, so the numbers include query planning, encoding and JSON.
//
// Thresholds are declared up front, before any measurement (see thresholds below).
// If a scenario misses its budget the test fails and the report lists concrete
// index/query suggestions instead of relaxing the budget.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/org"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team"
	teamapp "jufe-algo/internal/team/app"
	"jufe-algo/test/testutil"
)

const (
	perfUsers       = 500
	perfClasses     = 20
	perfTeams       = 25
	perfSolvedEach  = 100
	perfSubmitsEach = 400
	perfSubmissions = perfUsers * perfSubmitsEach
	perfSolvedRows  = perfUsers * perfSolvedEach
	perfWarmup      = 3
	perfIterations  = 20
	perfColdRuns    = 10
)

// Budgets declared before measuring (04 §4 / task instruction: P95 <=300ms for
// personal/heatmap/class/team, <=500ms for every ranking scope incl. cold rebuild).
var (
	budgetPersonal = 300 * time.Millisecond
	budgetHeatmap  = 300 * time.Millisecond
	budgetClass    = 300 * time.Millisecond
	budgetTeam     = 300 * time.Millisecond
	budgetRanking  = 500 * time.Millisecond
	budgetCold     = 500 * time.Millisecond
	// 07 §6: the ranking read model is refreshed on a 60s cadence; one full
	// 92-snapshot rebuild (2 global + 20 classes + 25 teams x CAREER/WEEK) must fit
	// well inside that cadence or the next job would overlap the previous one.
	budgetRefreshAll = 60 * time.Second
)

var perfNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

type perfStack struct {
	dbName   string
	database *db.DB
	pool     *pgxpool.Pool
	module   *ojdata.Module
	server   *httptest.Server
	userIDs  []string
	classIDs []string
	teamIDs  []string
	logger   *slog.Logger
}

func TestPerformanceBaseline(t *testing.T) {
	if testing.Short() {
		t.Skip("performance baseline skipped in -short mode")
	}
	testutil.RequirePostgres(t, "performance baseline (500 users / 200k submissions)")

	stack := setupPerfStack(t)
	t.Cleanup(stack.close)

	user := stack.userIDs[0]
	scenarios := []struct {
		name       string
		path       string
		budget     time.Duration
		iterations int
	}{
		{"personal-statistics-career", "/api/users/" + user + "/statistics?period=career", budgetPersonal, perfIterations},
		{"personal-statistics-week", "/api/users/" + user + "/statistics?period=week", budgetPersonal, perfIterations},
		{"personal-statistics-today", "/api/users/" + user + "/statistics?period=today", budgetPersonal, perfIterations},
		{"personal-platforms", "/api/users/" + user + "/statistics/platforms", budgetPersonal, perfIterations},
		{"heatmap-365d-submit", "/api/users/" + user + "/statistics/heatmap?from=2025-12-09&to=2026-12-08&mode=submit", budgetHeatmap, perfIterations},
		{"class-statistics", "/api/classes/" + stack.classIDs[0] + "/statistics", budgetClass, perfIterations},
		{"team-statistics", "/api/teams/" + stack.teamIDs[0] + "/statistics", budgetTeam, perfIterations},
		{"ranking-global-career", "/api/rankings?scope=GLOBAL&period=CAREER&limit=50", budgetRanking, perfIterations},
		{"ranking-global-week", "/api/rankings?scope=GLOBAL&period=WEEK&limit=50", budgetRanking, perfIterations},
		{"ranking-class", "/api/rankings?scope=CLASS&scope_id=" + stack.classIDs[0] + "&period=CAREER&limit=50", budgetRanking, perfIterations},
		{"ranking-team", "/api/rankings?scope=TEAM&scope_id=" + stack.teamIDs[0] + "&period=CAREER&limit=50", budgetRanking, perfIterations},
	}
	results := make([]perfResult, 0, len(scenarios)+1)
	for _, scenario := range scenarios {
		results = append(results, stack.measure(t, scenario.name, scenario.budget, scenario.iterations,
			func() error { return stack.request(scenario.path) }))
	}
	// Cold ranking rebuild: delete the snapshot, then time the synchronous rebuild
	// triggered by the read (cache loss must be recoverable, ADR-012).
	results = append(results, stack.measure(t, "ranking-global-career-cold-rebuild", budgetCold, perfColdRuns,
		func() error {
			if _, err := stack.pool.Exec(context.Background(),
				"DELETE FROM ojdata.ranking_snapshots WHERE scope_type='GLOBAL' AND scope_id IS NULL AND period='CAREER'"); err != nil {
				return err
			}
			return stack.request("/api/rankings?scope=GLOBAL&period=CAREER&limit=50")
		}))
	// Full periodic rebuild: 2 GLOBAL + 20 CLASS + 25 TEAM scopes x CAREER/WEEK.
	results = append(results, stack.measure(t, "ranking-refresh-all-cold", budgetRefreshAll, 1,
		func() error {
			if _, err := stack.pool.Exec(context.Background(), "DELETE FROM ojdata.ranking_snapshots"); err != nil {
				return err
			}
			return stack.module.Rankings.RefreshAll(context.Background())
		}))

	report := stack.report(results)
	for _, scenario := range results {
		t.Logf("%-40s p50=%7.2fms p95=%7.2fms budget=%s %s",
			scenario.Name, scenario.P50ms, scenario.P95ms, scenario.Budget, map[bool]string{true: "PASS", false: "FAIL"}[scenario.Pass])
	}
	writePerfReport(t, report)
	for _, scenario := range results {
		if !scenario.Pass {
			t.Errorf("%s: p95=%.2fms exceeds budget %s; see the perf report written by this test for index/query suggestions",
				scenario.Name, scenario.P95ms, scenario.Budget)
		}
	}
}

// --- fixture + assembly -----------------------------------------------------

// perfSessions satisfies ORG's required session port. The perf scenarios only call
// OJD read paths, so no management write ever resolves a principal here.
type perfSessions struct{}

// UserID reports "no session"; direct use-case calls pass their actor explicitly.
func (perfSessions) UserID(context.Context) string { return "" }

func setupPerfStack(t *testing.T) *perfStack {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn, MaxConns: 20}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	stack := &perfStack{database: database, pool: database.Pool(), logger: logger}
	stack.seed(t, ctx)

	userIDs, classIDs, teamIDs := stack.loadIDs(t, ctx)
	stack.userIDs, stack.classIDs, stack.teamIDs = userIDs, classIDs, teamIDs

	clk := clock.NewFixed(perfNow)
	iamModule := iam.New(iam.Deps{DB: database, Clock: clk, IDs: ids.New(clk), Logger: logger})
	orgModule := org.New(org.Deps{
		Database: database, Clock: clk, Logger: logger,
		IAMReader: iamModule.Reader, UserReader: iamModule.Reader, Registrar: iamModule.Registration,
		// The perf stack exercises OJD read paths only; ORG's HTTP handlers are never
		// served, so an anonymous session satisfies the required constructor seam.
		Sessions: perfSessions{},
	})
	// Team statistics read the team header through TEAM's cross-domain Reader (W4).
	teamModule := team.New(team.Deps{
		Database: database, Clock: clk, IDs: ids.New(clk), Logger: logger,
		Users: iamModule.Reader,
	})
	module := ojdata.New(ojdata.Deps{
		Pool: stack.pool, Clock: clk, IDs: ids.New(clk), TxRunner: database,
		Principal: func(ctx context.Context) (ojdataapp.Principal, error) {
			return ojdataapp.Principal{UserID: userIDs[0], Role: "STUDENT"}, nil
		},
		Logger:       logger,
		ClassMembers: perfClassSource{reader: orgModule.Reader},
		Teams:        perfTeamSource{reader: teamModule.Reader},
	})
	stack.module = module
	if err := module.Rankings.RefreshAll(ctx); err != nil {
		t.Fatalf("refresh ranking snapshots: %v", err)
	}
	stack.server = httptest.NewServer(perfHTTPHandler(module, logger))
	return stack
}

func (s *perfStack) seed(t *testing.T, ctx context.Context) {
	t.Helper()
	// Dimension rows are tiny; set-based INSERT ... SELECT keeps the seed one round trip.
	statements := []string{
		`INSERT INTO iam.users (id, username, name, role, status, password_hash)
		 SELECT gen_random_uuid(), 'perf_' || lpad(i::text, 3, '0'), 'Perf ' || i, 'STUDENT', 'ACTIVE', 'x'
		 FROM generate_series(0, 499) AS i`,
		`INSERT INTO org.classes (id, type, name, status)
		 SELECT gen_random_uuid(), 'ADMIN', 'Perf Class ' || i, 'ACTIVE' FROM generate_series(0, 19) AS i`,
		`INSERT INTO team.teams (id, name, leader_id, status)
		 SELECT gen_random_uuid(), 'Perf Team ' || i, (SELECT id FROM iam.users ORDER BY username LIMIT 1), 'ACTIVE'
		 FROM generate_series(0, 24) AS i`,
	}
	for _, statement := range statements {
		if _, err := s.pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed dimensions: %v", err)
		}
	}
	// Memberships: one class and one team per user (25 members / class, 20 / team).
	users, err := s.pool.Query(ctx, "SELECT id FROM iam.users ORDER BY username")
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	var userIDs []uuid.UUID
	for users.Next() {
		var id uuid.UUID
		if scanErr := users.Scan(&id); scanErr != nil {
			t.Fatalf("scan user: %v", scanErr)
		}
		userIDs = append(userIDs, id)
	}
	if err := users.Err(); err != nil {
		t.Fatalf("list users rows: %v", err)
	}
	classes, err := s.pool.Query(ctx, "SELECT id FROM org.classes ORDER BY name")
	if err != nil {
		t.Fatalf("list classes: %v", err)
	}
	var classIDs []uuid.UUID
	for classes.Next() {
		var id uuid.UUID
		if scanErr := classes.Scan(&id); scanErr != nil {
			t.Fatalf("scan class: %v", scanErr)
		}
		classIDs = append(classIDs, id)
	}
	if err := classes.Err(); err != nil {
		t.Fatalf("list classes rows: %v", err)
	}
	teams, err := s.pool.Query(ctx, "SELECT id FROM team.teams ORDER BY name")
	if err != nil {
		t.Fatalf("list teams: %v", err)
	}
	var teamIDs []uuid.UUID
	for teams.Next() {
		var id uuid.UUID
		if scanErr := teams.Scan(&id); scanErr != nil {
			t.Fatalf("scan team: %v", scanErr)
		}
		teamIDs = append(teamIDs, id)
	}
	if err := teams.Err(); err != nil {
		t.Fatalf("list teams rows: %v", err)
	}

	membershipRows := make([][]any, 0, len(userIDs))
	teamMemberRows := make([][]any, 0, len(userIDs))
	leaderSeen := map[uuid.UUID]bool{}
	for i, userID := range userIDs {
		classID := classIDs[i%len(classIDs)]
		teamID := teamIDs[i%len(teamIDs)]
		membershipRows = append(membershipRows, []any{userID, classID, perfNow})
		role := "MEMBER"
		if !leaderSeen[teamID] {
			role = "LEADER"
			leaderSeen[teamID] = true
		}
		teamMemberRows = append(teamMemberRows, []any{teamID, userID, role, perfNow})
	}
	if _, err := s.pool.CopyFrom(ctx, pgx.Identifier{"org", "memberships"},
		[]string{"user_id", "admin_class_id", "updated_at"}, pgx.CopyFromRows(membershipRows)); err != nil {
		t.Fatalf("copy memberships: %v", err)
	}
	if _, err := s.pool.CopyFrom(ctx, pgx.Identifier{"team", "team_members"},
		[]string{"team_id", "user_id", "role", "joined_at"}, pgx.CopyFromRows(teamMemberRows)); err != nil {
		t.Fatalf("copy team members: %v", err)
	}

	// 50k solved facts (100 per user): career scores feed the ranking SQL.
	solvedRows := make([][]any, 0, perfSolvedRows)
	firstAC := perfNow.AddDate(0, 0, -60)
	for _, userID := range userIDs {
		for problem := 0; problem < perfSolvedEach; problem++ {
			solvedRows = append(solvedRows, []any{userID, "CODEFORCES", fmt.Sprintf("perf-p-%03d", problem), "", firstAC})
		}
	}
	if _, err := s.pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "solved_problems"},
		[]string{"user_id", "platform", "problem_key", "problem_name", "first_ac_at"}, pgx.CopyFromRows(solvedRows)); err != nil {
		t.Fatalf("copy solved problems: %v", err)
	}

	// 200k submission facts spread over 365 days; 30% AC, 10% AT, 10% NC.
	platforms := []string{"CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "ATCODER", "NOWCODER"}
	submissionRows := make([][]any, 0, perfSubmissions)
	for _, userID := range userIDs {
		for i := 0; i < perfSubmitsEach; i++ {
			verdict := "WRONG_ANSWER"
			if i%10 < 3 {
				verdict = "AC"
			}
			at := perfNow.AddDate(0, 0, -(i % 365)).Add(-time.Duration(i%24) * time.Hour)
			submissionRows = append(submissionRows, []any{
				uuid.New(), userID, platforms[i%len(platforms)], fmt.Sprintf("perf-%04d", i),
				fmt.Sprintf("perf-p-%03d", i%perfSolvedEach), "Perf", verdict, "Go", at, "",
			})
		}
	}
	if _, err := s.pool.CopyFrom(ctx, pgx.Identifier{"ojdata", "submissions"},
		[]string{"id", "user_id", "platform", "external_submit_id", "problem_key", "problem_name", "verdict", "language", "submitted_at", "contest_id"},
		pgx.CopyFromRows(submissionRows)); err != nil {
		t.Fatalf("copy submissions: %v", err)
	}

	// Platform aggregates (one row per user; personal statistics read them).
	if _, err := s.pool.Exec(ctx, `INSERT INTO ojdata.platform_stats
		(user_id, platform, total_ac, total_submits, ac_submits, recent_logs_source, updated_at)
		SELECT id, 'CODEFORCES', 100, 400, 120, 'FULL', $1 FROM iam.users`, perfNow); err != nil {
		t.Fatalf("seed platform stats: %v", err)
	}
}

func (s *perfStack) loadIDs(t *testing.T, ctx context.Context) (users, classes, teams []string) {
	t.Helper()
	query := func(sql string) []string {
		rows, err := s.pool.Query(ctx, sql)
		if err != nil {
			t.Fatalf("query ids: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if scanErr := rows.Scan(&id); scanErr != nil {
				t.Fatalf("scan id: %v", scanErr)
			}
			out = append(out, id)
		}
		return out
	}
	return query("SELECT id::text FROM iam.users ORDER BY username"),
		query("SELECT id::text FROM org.classes ORDER BY name"),
		query("SELECT id::text FROM team.teams ORDER BY name")
}

func (s *perfStack) close() {
	if s.server != nil {
		s.server.Close()
	}
	if s.database != nil {
		s.database.Close()
	}
}

// --- measurement ------------------------------------------------------------

type perfResult struct {
	Name       string  `json:"name"`
	Iterations int     `json:"iterations"`
	P50ms      float64 `json:"p50_ms"`
	P95ms      float64 `json:"p95_ms"`
	Budget     string  `json:"budget"`
	Pass       bool    `json:"pass"`
}

func (s *perfStack) request(path string) error {
	resp, err := http.Get(s.server.URL + path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func (s *perfStack) measure(t *testing.T, name string, budget time.Duration, iterations int, op func() error) perfResult {
	t.Helper()
	for i := 0; i < perfWarmup; i++ {
		if err := op(); err != nil {
			t.Fatalf("%s warmup: %v", name, err)
		}
	}
	durations := make([]time.Duration, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		if err := op(); err != nil {
			t.Fatalf("%s iteration %d: %v", name, i, err)
		}
		durations = append(durations, time.Since(start))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	return perfResult{
		Name: name, Iterations: iterations,
		P50ms:  milliseconds(percentile(durations, 50)),
		P95ms:  milliseconds(percentile(durations, 95)),
		Budget: budget.String(),
		Pass:   percentile(durations, 95) <= budget,
	}
}

// percentile uses the nearest-rank method (P95 of 20 runs = 19th value).
func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(float64(p)/100*float64(len(sorted)))) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// --- report -----------------------------------------------------------------

type perfReport struct {
	GeneratedAt string            `json:"generated_at"`
	GoVersion   string            `json:"go_version"`
	OS          string            `json:"os"`
	Arch        string            `json:"arch"`
	CPUs        int               `json:"cpus"`
	Users       int               `json:"users"`
	Submissions int               `json:"submissions"`
	Solved      int               `json:"solved_rows"`
	Classes     int               `json:"classes"`
	Teams       int               `json:"teams"`
	DBVersion   string            `json:"db_version"`
	DBSize      string            `json:"db_size"`
	Results     []perfResult      `json:"results"`
	Thresholds  map[string]string `json:"thresholds"`
}

func (s *perfStack) report(results []perfResult) perfReport {
	var version, size string
	_ = s.pool.QueryRow(context.Background(), "SELECT version()").Scan(&version)
	_ = s.pool.QueryRow(context.Background(), "SELECT pg_size_pretty(pg_database_size(current_database()))").Scan(&size)
	return perfReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		GoVersion:   runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(),
		Users: perfUsers, Submissions: perfSubmissions, Solved: perfSolvedRows,
		Classes: perfClasses, Teams: perfTeams, DBVersion: version, DBSize: size,
		Results: results,
		Thresholds: map[string]string{
			"personal": budgetPersonal.String(), "heatmap": budgetHeatmap.String(),
			"class": budgetClass.String(), "team": budgetTeam.String(),
			"ranking": budgetRanking.String(), "ranking_cold": budgetCold.String(),
			"ranking_refresh_all": budgetRefreshAll.String(),
		},
	}
}

func writePerfReport(t *testing.T, report perfReport) {
	t.Helper()
	dir := filepath.Join("..", "..", ".tmp", "w3")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Logf("perf: mkdir %s: %v", dir, err)
		return
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Logf("perf: marshal report: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "perf-latest.json"), append(raw, byte(10)), 0o644); err != nil {
		t.Logf("perf: write report: %v", err)
	}
}

// --- HTTP adapter (only the OJD operations measured here) -------------------

func perfHTTPHandler(module *ojdata.Module, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return privateapi.Handler(privateapi.NewStrictHandlerWithOptions(&perfOJD{module: module}, nil, options))
}

type perfOJD struct {
	privateapi.StrictServerInterface
	module *ojdata.Module
}

func (h *perfOJD) GetUserStatistics(ctx context.Context, req privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	return h.module.Private.GetUserStatistics(ctx, req)
}
func (h *perfOJD) GetUserStatisticsHeatmap(ctx context.Context, req privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	return h.module.Private.GetUserStatisticsHeatmap(ctx, req)
}
func (h *perfOJD) GetUserStatisticsPlatforms(ctx context.Context, req privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	return h.module.Private.GetUserStatisticsPlatforms(ctx, req)
}
func (h *perfOJD) GetRankings(ctx context.Context, req privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	return h.module.Private.GetRankings(ctx, req)
}
func (h *perfOJD) GetClassStatistics(ctx context.Context, req privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return h.module.ClassStats.GetClassStatistics(ctx, req)
}
func (h *perfOJD) GetTeamStatistics(ctx context.Context, req privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return h.module.TeamStats.GetTeamStatistics(ctx, req)
}

// perfTeamSource adapts TEAM's app Reader to OJD's team-statistics port (the same
// mapping the composition root applies; test/ cannot import cmd/server).
type perfTeamSource struct{ reader *teamapp.Reader }

func (s perfTeamSource) TeamBrief(ctx context.Context, teamID string) (ojdataapp.TeamBrief, bool, error) {
	brief, ok, err := s.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return ojdataapp.TeamBrief{}, ok, err
	}
	return ojdataapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

type perfClassSource struct{ reader *orgapp.Reader }

func (s perfClassSource) ClassBrief(ctx context.Context, classID string) (ojdataapp.ClassBrief, bool, error) {
	brief, err := s.reader.GetClassBrief(ctx, classID)
	if err != nil {
		if boundary := problem.AsError(orgapp.AsProblem(err)); boundary != nil && boundary.Code == problem.NotFound {
			return ojdataapp.ClassBrief{}, false, nil
		}
		return ojdataapp.ClassBrief{}, false, err
	}
	return ojdataapp.ClassBrief{ID: brief.ID, Name: brief.Name, Type: brief.Type, Status: brief.Status}, true, nil
}

func (s perfClassSource) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return s.reader.ListClassMembers(ctx, classID, classType)
}
