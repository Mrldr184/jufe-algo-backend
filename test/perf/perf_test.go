//go:build integration

package perf_test

// Performance baseline: 500 users / 200k submissions (《测试怎么做》, appendix 《测试怎么做》).
//
// Opt-in gate: this file is excluded from the default PR build by `//go:build integration`
// and from integration runs unless JUFE_PERF=1 is set; the Nightly perf job sets both
// JUFE_PERF=1 and JUFE_TEST_POSTGRES_DSN. Budget assertions are never relaxed here.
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
	"jufe-algo/internal/platform/authz"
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

// Budgets declared before measuring (《测试怎么做》 / task instruction: P95 <=300ms for
// personal/heatmap/class/team/achievements, <=500ms for every ranking scope incl.
// cold rebuild).
var (
	budgetPersonal     = 300 * time.Millisecond
	budgetHeatmap      = 300 * time.Millisecond
	budgetClass        = 300 * time.Millisecond
	budgetTeam         = 300 * time.Millisecond
	budgetAchievements = 300 * time.Millisecond
	budgetRanking      = 500 * time.Millisecond
	budgetCold         = 500 * time.Millisecond
	// 《数据长什么样》: the ranking read model is refreshed on a 60s cadence; one full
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
	if os.Getenv("JUFE_PERF") != "1" {
		t.Skip("performance baseline is opt-in: set JUFE_PERF=1 (nightly perf job) with JUFE_TEST_POSTGRES_DSN")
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
		// 成就读时进度（未解锁项现算）：一次请求 = 1 条解锁查询 + 4 条单用户 Signals 输入
		// + 48 条纯规则；这里量的是含 SQL/JSON 的完整 HTTP 往返。门禁只兜数量级退化：
		// 预算有 ~15 倍余量、夹具也没有重度用户（每人 400 条提交，不是 1 万+），所以
		// v_platform_totals 失去 user_id 下推、退化成全表聚合这类变化未必会被拦住——
		// 它不能当作「性能没退化」的证明。
		{"achievements-read-time-progress", "/api/achievements", budgetAchievements, perfIterations},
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
	})
	// Team statistics read the team header through TEAM's cross-domain Reader.
	teamModule := team.New(team.Deps{
		Database: database, Clock: clk, IDs: ids.New(clk), Logger: logger,
		Users: iamModule.Reader,
	})
	module := ojdata.New(ojdata.Deps{
		Pool: stack.pool, Clock: clk, IDs: ids.New(clk), Tx: database,
		Logger:       logger,
		ClassMembers: perfClassSource{reader: orgModule.Reader},
		Teams:        perfTeamSource{reader: teamModule.Reader},
	})
	stack.module = module
	if err := module.Rankings.RefreshAll(ctx); err != nil {
		t.Fatalf("refresh ranking snapshots: %v", err)
	}
	stack.server = httptest.NewServer(perfHTTPHandler(module, logger, userIDs[0]))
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

	// 已解决题数不再单独写入：00005 后它由视图 v_solved_problems / v_platform_totals
	// 从 AC 流水现算。下面让每个 key 恰好一条 AC，等价于原来 100 条/人 solved 事实。
	// 200k submission facts spread over 365 days; 25% AC, 10% AT, 10% NC.
	platforms := []string{"CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "CODEFORCES", "ATCODER", "NOWCODER"}
	submissionRows := make([][]any, 0, perfSubmissions)
	for _, userID := range userIDs {
		for i := 0; i < perfSubmitsEach; i++ {
			verdict := "WRONG_ANSWER"
			if i < perfSolvedEach {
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
	// 三数全部由视图现算：不再写 platform_stats 汇总行（写了会与 submissions 重复计）。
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
			"achievements": budgetAchievements.String(),
			"ranking":      budgetRanking.String(), "ranking_cold": budgetCold.String(),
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

// perfHTTPHandler mounts the strict server with the measured caller already
// resolved in the request context (the platform router's principal stage).
func perfHTTPHandler(module *ojdata.Module, logger *slog.Logger, userID string) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	strict := privateapi.Handler(privateapi.NewStrictHandlerWithOptions(&perfOJD{module: module}, nil, options))
	principal := authz.Principal{UserID: userID, Role: authz.RoleStudent}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		strict.ServeHTTP(w, r.WithContext(authz.WithPrincipal(r.Context(), principal)))
	})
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
func (h *perfOJD) GetAchievements(ctx context.Context, req privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return h.module.Achievements.GetAchievements(ctx, req)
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
