package golden_test

// W3b-07/08 — shared stack for the metrics golden suite.
//
// The suite never re-implements business rules: it seeds one fixed database
// (fixture_test.go), assembles the real OJD/ORG/IAM modules through their public
// constructors (the same wiring cmd/server uses), mounts the generated
// strict-server HTTP adapter next to them, and compares the JSON documents that
// travel over the wire with hand-derived expectations in testdata/.
//
// L3 only: without JUFE_TEST_POSTGRES_DSN every test in this package skips with
// the variable name in the reason (《测试怎么做》). Databases are named algo_test_* and are
// dropped by TestMain.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji"
	ojiapp "jufe-algo/internal/oji/app"
	"jufe-algo/internal/org"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
	"jufe-algo/test/testutil"
)

// fixedNow is the frozen business clock. 2026-12-08 is a Tuesday, so the
// Asia/Shanghai week starts Monday 2026-12-07 00:00 (+08). Every timestamp in the
// fixture is expressed relative to this instant.
var fixedNow = time.Date(2026, 12, 8, 12, 0, 0, 0, shanghai)

var shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

// Fixed user/class/team ids make tie-breaks and expected JSON deterministic.
const (
	userAlice = "0192f0c4-7a3b-7c4d-8e9f-000000000001"
	userBob   = "0192f0c4-7a3b-7c4d-8e9f-000000000002"
	userCarol = "0192f0c4-7a3b-7c4d-8e9f-000000000003"
	userDave  = "0192f0c4-7a3b-7c4d-8e9f-000000000004"
	userErin  = "0192f0c4-7a3b-7c4d-8e9f-000000000005"
	userFrank = "0192f0c4-7a3b-7c4d-8e9f-000000000006"
	userGina  = "0192f0c4-7a3b-7c4d-8e9f-000000000007"
	userHank  = "0192f0c4-7a3b-7c4d-8e9f-000000000008"
	userIvan  = "0192f0c4-7a3b-7c4d-8e9f-000000000009"
	userJudy  = "0192f0c4-7a3b-7c4d-8e9f-000000000010"

	classC1 = "0192f0c4-7a3b-7c4d-8e9f-0000000000c1"
	classC2 = "0192f0c4-7a3b-7c4d-8e9f-0000000000c2"

	teamAlpha = "0192f0c4-7a3b-7c4d-8e9f-0000000000d1"
	teamBeta  = "0192f0c4-7a3b-7c4d-8e9f-0000000000d2"
	teamGamma = "0192f0c4-7a3b-7c4d-8e9f-0000000000d3"

	contestCF = "0192f0c4-7a3b-7c4d-8e9f-0000000000e1"
	contestAT = "0192f0c4-7a3b-7c4d-8e9f-0000000000e2"
	contestNC = "0192f0c4-7a3b-7c4d-8e9f-0000000000e3"
)

// goldenStack is the assembled stack plus the throwaway database it owns.
type goldenStack struct {
	dbName   string
	dsn      string
	database *db.DB
	pool     *pgxpool.Pool
	iam      *iam.Module
	org      *org.Module
	ojd      *ojdata.Module
	oji      *oji.Module
	server   *httptest.Server
	logger   *slog.Logger
	now      time.Time
}

// requireStack skips (never fails) when the L3 database was not configured.
func requireStack(t *testing.T) *goldenStack {
	t.Helper()
	if shared == nil {
		t.Skipf("%s not set: the golden suite needs PostgreSQL (L3/nightly; the PR tier runs without a database)",
			testutil.PostgresDSNEnv)
	}
	return shared
}

// get performs a GET against the assembled HTTP surface and returns status + body.
func (s *goldenStack) get(t *testing.T, path string) (int, []byte) {
	t.Helper()
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(s.server.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET %s: %v", path, err)
	}
	return resp.StatusCode, body
}

// assertGoldenJSON compares the HTTP body with testdata/<name>.
//
// Timestamps are canonicalised to UTC (RFC3339Nano) on both sides before the
// comparison: PostgreSQL returns timestamptz in UTC while the frozen clock is in
// Asia/Shanghai, and both denote the same instant. Everything else is compared
// exactly, including null-vs-absent field presence.
func (s *goldenStack) assertGoldenJSON(t *testing.T, body []byte, name string) {
	t.Helper()
	got := canonicalJSON(t, body)
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	want := canonicalJSON(t, raw)
	if !reflect.DeepEqual(got, want) {
		gotPretty, _ := json.MarshalIndent(got, "", "  ")
		wantPretty, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("golden mismatch %s\n--- got ---\n%s\n--- want ---\n%s", name, gotPretty, wantPretty)
	}
}

// assertProblemStatus asserts the problem+json status/code of an error response.
func assertProblemStatus(t *testing.T, status int, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", status, wantStatus, body)
	}
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode problem body: %v (%s)", err, body)
	}
	if payload.Code != wantCode {
		t.Fatalf("problem code = %q, want %q; body=%s", payload.Code, wantCode, body)
	}
}

// canonicalJSON decodes JSON with number fidelity and normalises every RFC3339
// timestamp string to UTC. Date-only strings (heatmap/365-day points) are not
// RFC3339 and stay untouched.
func canonicalJSON(t *testing.T, raw []byte) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON: %v (%s)", err, raw)
	}
	return canonicalValue(value)
}

func canonicalValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			typed[key] = canonicalValue(item)
		}
		return typed
	case []any:
		for i := range typed {
			typed[i] = canonicalValue(typed[i])
		}
		return typed
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, typed)
		if err != nil {
			return typed
		}
		return parsed.UTC().Format(time.RFC3339Nano)
	default:
		return value
	}
}

// ojdHTTP forwards only the OJD operations of the generated private interface;
// every other operation is inherited from the embedded interface and is never
// routed to in this suite.
type ojdHTTP struct {
	privateapi.StrictServerInterface
	module *ojdata.Module
	oji    *oji.Module
}

func (h *ojdHTTP) GetAchievements(ctx context.Context, req privateapi.GetAchievementsRequestObject) (privateapi.GetAchievementsResponseObject, error) {
	return h.module.Achievements.GetAchievements(ctx, req)
}

func (h *ojdHTTP) GetClassStatistics(ctx context.Context, req privateapi.GetClassStatisticsRequestObject) (privateapi.GetClassStatisticsResponseObject, error) {
	return h.module.ClassStats.GetClassStatistics(ctx, req)
}

func (h *ojdHTTP) GetContestCalendar(ctx context.Context, req privateapi.GetContestCalendarRequestObject) (privateapi.GetContestCalendarResponseObject, error) {
	return h.module.Private.GetContestCalendar(ctx, req)
}

func (h *ojdHTTP) GetContestMatrix(ctx context.Context, req privateapi.GetContestMatrixRequestObject) (privateapi.GetContestMatrixResponseObject, error) {
	return h.oji.PrivateOJIMatrixHandler.GetContestMatrix(ctx, req)
}

func (h *ojdHTTP) GetContests(ctx context.Context, req privateapi.GetContestsRequestObject) (privateapi.GetContestsResponseObject, error) {
	return h.module.Private.GetContests(ctx, req)
}

func (h *ojdHTTP) GetRankings(ctx context.Context, req privateapi.GetRankingsRequestObject) (privateapi.GetRankingsResponseObject, error) {
	return h.module.Private.GetRankings(ctx, req)
}

func (h *ojdHTTP) GetTeamStatistics(ctx context.Context, req privateapi.GetTeamStatisticsRequestObject) (privateapi.GetTeamStatisticsResponseObject, error) {
	return h.module.TeamStats.GetTeamStatistics(ctx, req)
}

func (h *ojdHTTP) GetUserStatistics(ctx context.Context, req privateapi.GetUserStatisticsRequestObject) (privateapi.GetUserStatisticsResponseObject, error) {
	return h.module.Private.GetUserStatistics(ctx, req)
}

func (h *ojdHTTP) GetUserStatisticsHeatmap(ctx context.Context, req privateapi.GetUserStatisticsHeatmapRequestObject) (privateapi.GetUserStatisticsHeatmapResponseObject, error) {
	return h.module.Private.GetUserStatisticsHeatmap(ctx, req)
}

func (h *ojdHTTP) GetUserStatisticsPlatforms(ctx context.Context, req privateapi.GetUserStatisticsPlatformsRequestObject) (privateapi.GetUserStatisticsPlatformsResponseObject, error) {
	return h.module.Private.GetUserStatisticsPlatforms(ctx, req)
}

// orgClassSource adapts ORG's app Reader (the production cross-domain seam) to
// OJD's ClassMemberSource. The composition root is expected to do the same; the
// adapter lives in the test because test/ cannot import cmd/server.
type orgClassSource struct{ reader *orgapp.Reader }

func (s orgClassSource) ClassBrief(ctx context.Context, classID string) (ojdataapp.ClassBrief, bool, error) {
	brief, err := s.reader.GetClassBrief(ctx, classID)
	if err != nil {
		if boundary := problem.AsError(orgapp.AsProblem(err)); boundary != nil && boundary.Code == problem.NotFound {
			return ojdataapp.ClassBrief{}, false, nil
		}
		return ojdataapp.ClassBrief{}, false, err
	}
	return ojdataapp.ClassBrief{ID: brief.ID, Name: brief.Name, Type: brief.Type, Status: brief.Status}, true, nil
}

func (s orgClassSource) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return s.reader.ListClassMembers(ctx, classID, classType)
}

// teamSource adapts TEAM's app Reader (the production cross-domain seam) to OJD's
// team-statistics port. The adapter lives in the test because test/ cannot import
// cmd/server; production uses the same mapping in cmd/server/domain_adapters.go.
type teamSource struct{ reader *teamapp.Reader }

func (s teamSource) TeamBrief(ctx context.Context, teamID string) (ojdataapp.TeamBrief, bool, error) {
	brief, ok, err := s.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return ojdataapp.TeamBrief{}, ok, err
	}
	return ojdataapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

// goldenSessions pins OJI's session seam to Alice (same caller as principalResolver).
type goldenSessions struct{}

func (goldenSessions) UserID(context.Context) string { return userAlice }

// goldenBoundPlatforms late-binds OJI's cross-domain reader into OJD, mirroring
// cmd/server's deferredBoundPlatforms (OJD is constructed before OJI).
type goldenBoundPlatforms struct{ reader *ojiapp.Reader }

func (g *goldenBoundPlatforms) bind(reader *ojiapp.Reader) { g.reader = reader }

func (g *goldenBoundPlatforms) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	if g == nil || g.reader == nil {
		return nil, nil
	}
	return g.reader.ListBoundPlatforms(ctx, userID)
}

// goldenRoles resolves Alice's role through IAM's reader (production seam).
type goldenRoles struct{ reader *iamapp.Reader }

func (r goldenRoles) Principal(ctx context.Context, userID string) (authz.Principal, error) {
	if userID == "" {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	role := authz.RoleStudent
	users, err := r.reader.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		return authz.Principal{}, err
	}
	if len(users) > 0 {
		role = authz.Role(users[0].Role)
	}
	return authz.Principal{UserID: userID, Role: role}, nil
}

// principalResolver pins the golden caller to Alice (an eligible student).
func principalResolver(ctx context.Context) (ojdataapp.Principal, error) {
	return ojdataapp.Principal{UserID: userAlice, Role: "STUDENT"}, nil
}

// newGoldenHTTP mounts the real generated strict-server around the OJD module.
func (s *goldenStack) newGoldenHTTP() http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(s.logger),
	}
	return privateapi.Handler(privateapi.NewStrictHandlerWithOptions(
		&ojdHTTP{module: s.ojd, oji: s.oji}, nil, options))
}

// close releases HTTP/pool and drops the throwaway database.
func (s *goldenStack) close() {
	if s == nil {
		return
	}
	if s.server != nil {
		s.server.Close()
	}
	if s.database != nil {
		s.database.Close()
	}
	dropGoldenDatabase(s.dbName)
}

// --- database lifecycle (no *testing.T: TestMain owns it) --------------------

// protectedGoldenDatabases mirrors test/testutil.ProtectedDatabases: a golden run
// must never drop another workstream's evidence database.
var protectedGoldenDatabases = map[string]bool{
	"algo": true, "algo_fix": true, "algo_ver": true, "postgres": true,
	"template0": true, "template1": true,
}

func goldenDBName() string {
	return fmt.Sprintf("algo_test_golden_%d_%d", os.Getpid(), time.Now().UnixNano())
}

func createGoldenDatabase(maintenanceDSN, name string) (string, error) {
	if !strings.HasPrefix(name, testutil.TestDBPrefix) || protectedGoldenDatabases[name] {
		return "", fmt.Errorf("refusing to create %q: must be algo_test_* and not protected", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, maintenanceDSN)
	if err != nil {
		return "", fmt.Errorf("connect maintenance database: %w", err)
	}
	defer admin.Close(ctx)
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted); err != nil {
		return "", fmt.Errorf("drop stale %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		return "", fmt.Errorf("create %s: %w", name, err)
	}
	return testutil.DSNForDatabase(maintenanceDSN, name), nil
}

func dropGoldenDatabase(name string) {
	if name == "" || !strings.HasPrefix(name, testutil.TestDBPrefix) || protectedGoldenDatabases[name] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, testutil.PostgresDSN())
	if err != nil {
		return
	}
	defer conn.Close(ctx)
	_, _ = conn.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
	_, _ = conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize())
}

// applyMigrations executes every migration in filename order (goose markers are
// SQL comments, so each file runs in one simple-protocol round trip). The whole
// chain is applied — not just the baseline — so the golden database has the
// production schema, including ADR-029's platform_snapshots table and the two
// ojdata views the read model depends on.
func applyMigrations(dsn string) error {
	root, err := findModuleRoot()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(root, "migrations"))
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		names = append(names, entry.Name())
	}
	if len(names) == 0 {
		return errors.New("no migrations found")
	}
	sort.Strings(names)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect migration database: %w", err)
	}
	defer conn.Close(ctx)
	for _, name := range names {
		raw, readErr := os.ReadFile(filepath.Join(root, "migrations", name))
		if readErr != nil {
			return fmt.Errorf("read migration %s: %w", name, readErr)
		}
		if _, execErr := conn.Exec(ctx, string(raw)); execErr != nil {
			return fmt.Errorf("apply migration %s: %w", name, execErr)
		}
	}
	return nil
}

func findModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("go.mod not found above test working directory")
		}
		dir = parent
	}
}
