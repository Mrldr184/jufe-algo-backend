package w7perf_test

// W7-03 performance baseline harness: dedicated PostgreSQL (algo_w7perf), the REAL
// assembled domain modules and the REAL strict-server router (session + session_version
// + CSRF middleware), so every measured number includes SQL planning, JSON encoding,
// cookie/session reads and the generated HTTP adapter.
//
// Safety rails:
//   - the DSN is mandatory and must point at 127.0.0.1:15433/algo_w7perf (no default);
//   - the protected / shared databases (algo, algo_w5audit, algo_test_*) are refused;
//   - fixture rows are owned by the w7perf_ / w7perf- prefixes and are deleted before
//     every run, so seeding is idempotent and cannot touch a neighbour's data.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	privateapi "jufe-algo/api/gen/go/private"
	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/export"
	exportapp "jufe-algo/internal/export/app"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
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
	"jufe-algo/internal/platform/session"
	"jufe-algo/internal/platform/tx"
	"jufe-algo/internal/task"
	taskapp "jufe-algo/internal/task/app"
	"jufe-algo/internal/team"
	teamapp "jufe-algo/internal/team/app"
)

const (
	// DSNEnv is the explicit opt-in for the dedicated W7 perf database.
	DSNEnv = "JUFE_PERF_POSTGRES_DSN"
	// ReportDirEnv overrides where PERF-REPORT.md / perf-w7.json are written.
	ReportDirEnv = "JUFE_PERF_REPORT_DIR"

	perfDatabase = "algo_w7perf"
	perfPassword = "w7perf-pass-123"
	perfCookie   = "jufe_sid"
)

// perfNow is the fixed business clock: every domain module reads this instant, so
// week/today windows and ranking snapshots are deterministic across runs.
var perfNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

type sessionState struct {
	Cookie string
	CSRF   string
	UserID string
}

type perfStack struct {
	DSN        string
	ModuleRoot string
	ExportDir  string
	Database   *db.DB
	Pool       *pgxpool.Pool
	IAM        *iam.Module
	Org        *org.Module
	Team       *team.Module
	OJD        *ojdata.Module
	Task       *task.Module
	Export     *export.Module
	Sessions   *session.Manager
	Server     *httptest.Server
	Logger     *slog.Logger
	Fixture    fixtureIDs
}

// requirePerfDSN returns the validated DSN or skips (no database configured).
func requirePerfDSN(t interface {
	Helper()
	Skipf(string, ...any)
	Fatalf(string, ...any)
}) string {
	raw := strings.TrimSpace(os.Getenv(DSNEnv))
	if raw == "" {
		t.Skipf("%s not set: the W7 performance baseline needs the dedicated %s database on 127.0.0.1:15433", DSNEnv, perfDatabase)
	}
	if err := validatePerfDSN(raw); err != nil {
		t.Fatalf("invalid %s: %v", DSNEnv, err)
	}
	return raw
}

// validatePerfDSN enforces the only acceptable target: this task's dedicated DB.
func validatePerfDSN(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse DSN: %w", err)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return fmt.Errorf("DSN scheme must be postgres, got %q", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return fmt.Errorf("DSN host must be 127.0.0.1/localhost, got %q", host)
	}
	if port := parsed.Port(); port != "15433" {
		return fmt.Errorf("DSN port must be 15433, got %q", port)
	}
	database := strings.TrimPrefix(parsed.Path, "/")
	switch database {
	case perfDatabase:
		return nil
	case "algo", "algo_w5audit", "postgres", "template0", "template1":
		return fmt.Errorf("refusing protected database %q", database)
	}
	if strings.HasPrefix(database, "algo_test_") {
		return fmt.Errorf("refusing test-suite database %q", database)
	}
	return fmt.Errorf("DSN database must be %q, got %q", perfDatabase, database)
}

// moduleRoot walks up from the test working directory to the go.mod directory.
func moduleRoot(t interface {
	Helper()
	Fatalf(string, ...any)
}) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above working directory")
		}
		dir = parent
	}
}

// reportDir resolves the report destination (default: <module>/.tmp/w7perf).
func reportDir(root string) string {
	if dir := strings.TrimSpace(os.Getenv(ReportDirEnv)); dir != "" {
		return dir
	}
	return filepath.Join(root, ".tmp", "w7perf")
}

// applyBaseline runs the whole migrations/ chain on a fresh database, once.
// It is applied directly through pgx so the perf package never depends on cmd/server.
//
// 00005 不是纯幂等 DDL（先搬迁 platform_stats 再 DROP），重复执行会红，所以用
// v_platform_totals 是否存在作为「已迁移」标记：存在即跳过，空库/旧库才灌整条链。
func applyBaseline(ctx context.Context, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect for migration: %w", err)
	}
	defer conn.Close(ctx)
	var migrated bool
	if err := conn.QueryRow(ctx,
		"SELECT to_regclass('ojdata.v_platform_totals') IS NOT NULL").Scan(&migrated); err != nil {
		return fmt.Errorf("check baseline: %w", err)
	}
	if migrated {
		return nil
	}
	paths, err := filepath.Glob(filepath.Join(moduleRootForMigration(), "migrations", "*.sql"))
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	if len(paths) == 0 {
		return fmt.Errorf("no migrations found")
	}
	sort.Strings(paths)
	var sb strings.Builder
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("read migration %s: %w", path, readErr)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "-- +goose") || strings.HasPrefix(trimmed, "--+goose") {
				continue
			}
			sb.WriteString(line)
			sb.WriteString("\n")
		}
	}
	if _, err := conn.Exec(ctx, sb.String()); err != nil {
		return fmt.Errorf("apply baseline migrations: %w", err)
	}
	return nil
}

func moduleRootForMigration() string {
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

// newPerfStack provisions the dedicated database, seeds the fixture and assembles
// IAM/ORG/TEAM/OJD/TASK/EXP plus the real production router.
func newPerfStack(t *testing.T) *perfStack {
	t.Helper()
	dsn := requirePerfDSN(t)
	root := moduleRoot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	t.Cleanup(cancel)
	if err := applyBaseline(ctx, dsn); err != nil {
		t.Fatalf("baseline migration: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn, MaxConns: 60, MinConns: 4}, logger)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	stack := &perfStack{DSN: dsn, ModuleRoot: root, Database: database, Pool: database.Pool(),
		Logger: logger, ExportDir: filepath.Join(root, ".tmp", "w7perf", "exports")}
	t.Cleanup(stack.close)

	clk := clock.NewFixed(perfNow)
	idGen := ids.New(clk)
	stack.Sessions = session.NewManager(session.NewStore(stack.Pool), session.Options{
		CookieName: perfCookie, Secure: false, Logger: logger,
	})

	stack.IAM = iam.New(iam.Deps{
		DB: database, Sessions: stack.Sessions,
		ErrorHandler: httpapi.ErrorEncoder(logger), RequestErrorHandler: httpapi.RequestErrorEncoder(),
		IDs: idGen, Clock: clk, Audit: nil, Config: perfConfig{},
		Purgers: iamapp.Purgers{}, ExportFiles: nil, ClaimRegistrar: nil, Logger: logger,
	})
	stack.Org = org.New(org.Deps{
		Database: database, Clock: clk, Audit: nil, Logger: logger,
		IAMReader: stack.IAM.Reader, UserReader: stack.IAM.Reader,
		Registrar: stack.IAM.Registration, Sessions: stack.Sessions,
	})
	stack.Team = team.New(team.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: nil, Logger: logger,
		Principal: teamPrincipal(stack.Sessions, stack.IAM.Reader), Users: stack.IAM.Reader,
	})
	stack.OJD = ojdata.New(ojdata.Deps{
		Pool: stack.Pool, Clock: clk, IDs: idGen, TxRunner: database,
		Principal:    ojdPrincipal(stack.Sessions, stack.IAM.Reader),
		ClassMembers: orgClassMembers{reader: stack.Org.Reader},
		Teams:        ojdTeamSource{reader: stack.Team.Reader},
		UserReader:   stack.IAM.Reader, OrgReader: stack.Org.Reader, Logger: logger,
	})
	stack.Task = task.New(task.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: nil, Logger: logger,
		Principal:     taskPrincipal(stack.Sessions, stack.IAM.Reader),
		Classes:       stack.Org.Reader,
		Teams:         taskTeamSource{reader: stack.Team.Reader},
		Users:         stack.IAM.Reader,
		StudentIDs:    stack.IAM.Reader,
		JudgeSource:   stack.OJD.TaskJudge,
		SyncWatermark: nil,
	})
	stack.Export = export.New(export.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: nil, Sessions: stack.Sessions,
		Identities:  exportIdentitySource{reader: stack.IAM.Reader},
		Org:         exportOrgSource{reader: stack.Org.Reader},
		Submissions: exportSubmissionSource{service: stack.OJD.Export},
		Enqueuer:    &perfEnqueuer{},
		ExportDir:   stack.ExportDir,
		Logger:      logger,
	})

	router := httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public: newW7PublicHandler(&w7Public{iam: stack.IAM.Public}, logger),
		Private: newW7PrivateHandler(&w7Private{
			ojd: stack.OJD.Private, classStats: stack.OJD.ClassStats, teamStats: stack.OJD.TeamStats,
			task: stack.Task.Private, export: stack.Export.Private,
		}, logger),
		Sessions: stack.Sessions, Versions: stack.IAM.Reader,
		Logger: logger, Clock: clock.System{},
	})
	stack.Server = httptest.NewServer(router)
	t.Cleanup(stack.Server.Close)
	return stack
}

func (s *perfStack) close() {
	if s.Database != nil {
		s.Database.Close()
	}
}

// login performs a real POST /api/auth/session and captures the session cookie + CSRF.
func (s *perfStack) login(ctx context.Context, username string) (sessionState, error) {
	request := map[string]string{"username": username, "password": perfPassword}
	raw, err := json.Marshal(request)
	if err != nil {
		return sessionState{}, err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Server.URL+"/api/auth/session", bytes.NewReader(raw))
	if err != nil {
		return sessionState{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return sessionState{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return sessionState{}, fmt.Errorf("login %s: status %d body %s", username, resp.StatusCode, truncate(body, 300))
	}
	var payload struct {
		CSRF string `json:"csrf_token"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return sessionState{}, fmt.Errorf("decode login response: %w", err)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == perfCookie {
			return sessionState{Cookie: cookie.Name + "=" + cookie.Value, CSRF: payload.CSRF, UserID: payload.User.ID}, nil
		}
	}
	return sessionState{}, fmt.Errorf("login %s: no %s cookie in response", username, perfCookie)
}

func truncate(raw []byte, limit int) string {
	if len(raw) <= limit {
		return string(raw)
	}
	return string(raw[:limit]) + "..."
}

// do executes one HTTP request against the in-process server and drains the body.
func (s *perfStack) do(ctx context.Context, client *http.Client, method, path, cookie, csrf string,
	body []byte, headers ...map[string]string) (int, []byte, http.Header, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.Server.URL+path, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if csrf != "" {
		req.Header.Set(httpapi.CSRFHeaderName, csrf)
	}
	for _, extra := range headers {
		for key, value := range extra {
			req.Header.Set(key, value)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, resp.Header, err
}

// --- cross-domain adapters (same mapping as the cmd/server composition root) ---

type perfConfig struct{}

func (perfConfig) Get(context.Context, string) (json.RawMessage, error) {
	return nil, iamapp.ErrConfigNotFound
}

type perfEnqueuer struct{ next int64 }

func (e *perfEnqueuer) InsertTx(ctx context.Context, _ uuid.UUID) (int64, error) {
	if _, ok := tx.FromContext(ctx); !ok {
		return 0, fmt.Errorf("perf enqueuer: no ambient transaction")
	}
	e.next++
	return e.next, nil
}

type sessionUser struct {
	ID   string
	Name string
	Role authz.Role
}

func resolveSessionUser(ctx context.Context, sessions *session.Manager, reader *iamapp.Reader) (sessionUser, error) {
	userID := sessions.UserID(ctx)
	if userID == "" {
		return sessionUser{}, problem.ErrUnauthenticated("请先登录。")
	}
	user := sessionUser{ID: userID, Role: authz.RoleStudent}
	users, err := reader.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return sessionUser{}, err
	}
	if len(users) > 0 {
		user.Name = users[0].Name
		user.Role = authz.Role(users[0].Role)
	}
	return user, nil
}

func ojdPrincipal(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (ojdataapp.Principal, error) {
	return func(ctx context.Context) (ojdataapp.Principal, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return ojdataapp.Principal{}, err
		}
		return ojdataapp.Principal{UserID: user.ID, Role: string(user.Role)}, nil
	}
}

func taskPrincipal(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (taskapp.Actor, error) {
	return func(ctx context.Context) (taskapp.Actor, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return taskapp.Actor{}, err
		}
		return taskapp.Actor{ID: user.ID, Name: user.Name, Role: user.Role, RequestID: problem.TraceID(ctx)}, nil
	}
}

func teamPrincipal(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (authz.Principal, error) {
	return func(ctx context.Context) (authz.Principal, error) {
		user, err := resolveSessionUser(ctx, sessions, reader)
		if err != nil {
			return authz.Principal{}, err
		}
		return authz.Principal{UserID: user.ID, Role: user.Role}, nil
	}
}

type orgClassMembers struct{ reader *orgapp.Reader }

func (a orgClassMembers) ClassBrief(ctx context.Context, classID string) (ojdataapp.ClassBrief, bool, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		if boundary := problem.AsError(orgapp.AsProblem(err)); boundary != nil && boundary.Code == problem.NotFound {
			return ojdataapp.ClassBrief{}, false, nil
		}
		return ojdataapp.ClassBrief{}, false, err
	}
	return ojdataapp.ClassBrief{ID: brief.ID, Name: brief.Name, Type: brief.Type, Status: brief.Status}, true, nil
}

func (a orgClassMembers) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

type ojdTeamSource struct{ reader *teamapp.Reader }

func (s ojdTeamSource) TeamBrief(ctx context.Context, teamID string) (ojdataapp.TeamBrief, bool, error) {
	brief, ok, err := s.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return ojdataapp.TeamBrief{}, ok, err
	}
	return ojdataapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

type taskTeamSource struct{ reader *teamapp.Reader }

func (s taskTeamSource) TeamBrief(ctx context.Context, teamID string) (taskapp.TeamBrief, bool, error) {
	brief, ok, err := s.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return taskapp.TeamBrief{}, ok, err
	}
	return taskapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status, LeaderID: brief.LeaderID}, true, nil
}

func (s taskTeamSource) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	return s.reader.ListTeamMembers(ctx, teamID)
}

type exportIdentitySource struct{ reader *iamapp.Reader }

func (a exportIdentitySource) GetUsersByIDs(ctx context.Context, userIDs []string) ([]exportapp.UserSummary, error) {
	users, err := a.reader.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make([]exportapp.UserSummary, 0, len(users))
	for _, user := range users {
		out = append(out, exportapp.UserSummary{ID: user.ID, Username: user.Username, Name: user.Name, Role: user.Role})
	}
	return out, nil
}

func (a exportIdentitySource) GetExportIdentities(ctx context.Context, userIDs []string) (map[string]exportapp.ExportIdentity, error) {
	raw, err := a.reader.GetExportIdentities(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]exportapp.ExportIdentity, len(raw))
	for id, identity := range raw {
		out[id] = exportapp.ExportIdentity{StudentID: identity.StudentID, Name: identity.Name, Username: identity.Username}
	}
	return out, nil
}

type exportOrgSource struct{ reader *orgapp.Reader }

func (a exportOrgSource) GetClassBrief(ctx context.Context, classID string) (exportapp.ClassBrief, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		return exportapp.ClassBrief{}, orgapp.AsProblem(err)
	}
	return exportapp.ClassBrief{ID: brief.ID, Type: brief.Type, Name: brief.Name}, nil
}

func (a exportOrgSource) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

func (a exportOrgSource) GetUserOrg(ctx context.Context, userID string) (exportapp.UserOrg, error) {
	org, err := a.reader.GetUserOrg(ctx, userID)
	if err != nil {
		return exportapp.UserOrg{}, err
	}
	var out exportapp.UserOrg
	if org.AdminClass != nil {
		out.AdminClassID = org.AdminClass.ID
	}
	if org.ElectiveClass != nil {
		out.ElectiveClassID = org.ElectiveClass.ID
	}
	return out, nil
}

type exportSubmissionSource struct{ service *ojdataapp.ExportService }

func (a exportSubmissionSource) ExportPage(ctx context.Context, userID string, query exportapp.ExportQuery,
	after exportapp.ExportCursor, limit int) ([]exportapp.ExportRow, exportapp.ExportCursor, error) {
	rows, next, err := a.service.ExportPage(ctx, userID, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	}, ojdataapp.ExportCursor{SubmittedAt: after.SubmittedAt, ID: after.ID}, limit)
	if err != nil {
		return nil, exportapp.ExportCursor{}, err
	}
	out := make([]exportapp.ExportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, exportapp.ExportRow{ID: row.ID, SubmittedAt: row.SubmittedAt, Platform: row.Platform,
			ProblemKey: row.ProblemKey, ProblemName: row.ProblemName, Verdict: row.Verdict})
	}
	return out, exportapp.ExportCursor{SubmittedAt: next.SubmittedAt, ID: next.ID}, nil
}

func (a exportSubmissionSource) CountExportRows(ctx context.Context, userIDs []string, query exportapp.ExportQuery) (int64, error) {
	return a.service.CountExportRows(ctx, userIDs, ojdataapp.ExportQuery{
		From: query.From, To: query.To, Platforms: query.Platforms, OnlyAC: query.OnlyAC,
	})
}

// --- merged strict-server handlers (the same embedding pattern as cmd/server) ---

type w7Public struct {
	publicapi.StrictServerInterface
	iam *iam.PublicHandler
}

func (h *w7Public) PostAuthSession(ctx context.Context, request publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	return h.iam.PostAuthSession(ctx, request)
}

var _ publicapi.StrictServerInterface = (*w7Public)(nil)

type w7Private struct {
	privateapi.StrictServerInterface
	ojd        *ojdata.PrivateOJDHandler
	classStats *ojdata.ClassStatsOJDHandler
	teamStats  *ojdata.TeamStatsOJDHandler
	task       *task.PrivateTaskHandler
	export     *export.PrivateExportHandler
}

func (h *w7Private) GetUserStatistics(ctx context.Context, request privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	return h.ojd.GetUserStatistics(ctx, request)
}

func (h *w7Private) GetUserStatisticsHeatmap(ctx context.Context, request privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	return h.ojd.GetUserStatisticsHeatmap(ctx, request)
}

func (h *w7Private) GetUserStatisticsPlatforms(ctx context.Context, request privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	return h.ojd.GetUserStatisticsPlatforms(ctx, request)
}

func (h *w7Private) GetRankings(ctx context.Context, request privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	return h.ojd.GetRankings(ctx, request)
}

func (h *w7Private) GetClassStatistics(ctx context.Context, request privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return h.classStats.GetClassStatistics(ctx, request)
}

func (h *w7Private) GetTeamStatistics(ctx context.Context, request privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return h.teamStats.GetTeamStatistics(ctx, request)
}

func (h *w7Private) GetTaskStatistics(ctx context.Context, request privateapi.GetTaskStatisticsRequestObject) (privateapi.GetTaskStatisticsResponseObject, error) {
	return h.task.GetTaskStatistics(ctx, request)
}

func (h *w7Private) GetTaskProgress(ctx context.Context, request privateapi.GetTaskProgressRequestObject) (privateapi.GetTaskProgressResponseObject, error) {
	return h.task.GetTaskProgress(ctx, request)
}

func (h *w7Private) PostExportJob(ctx context.Context, request privateapi.PostExportJobRequestObject) (privateapi.PostExportJobResponseObject, error) {
	return h.export.PostExportJob(ctx, request)
}

func (h *w7Private) GetExportJob(ctx context.Context, request privateapi.GetExportJobRequestObject) (privateapi.GetExportJobResponseObject, error) {
	return h.export.GetExportJob(ctx, request)
}

func (h *w7Private) GetExportJobFile(ctx context.Context, request privateapi.GetExportJobFileRequestObject) (privateapi.GetExportJobFileResponseObject, error) {
	return h.export.GetExportJobFile(ctx, request)
}

var _ privateapi.StrictServerInterface = (*w7Private)(nil)

func newW7PublicHandler(handlers publicapi.StrictServerInterface, logger *slog.Logger) http.Handler {
	options := publicapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return publicapi.HandlerWithOptions(
		publicapi.NewStrictHandlerWithOptions(handlers, nil, options),
		publicapi.StdHTTPServerOptions{ErrorHandlerFunc: httpapi.RequestErrorEncoder()},
	)
}

func newW7PrivateHandler(handlers privateapi.StrictServerInterface, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return privateapi.HandlerWithOptions(
		privateapi.NewStrictHandlerWithOptions(handlers, nil, options),
		privateapi.StdHTTPServerOptions{ErrorHandlerFunc: httpapi.RequestErrorEncoder()},
	)
}
