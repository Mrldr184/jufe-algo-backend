// Package w5_test 是 CUL/CNT/EXP/ADM 四域的独立测试层。
//
// 测试协议（《测试怎么做》）：只从规范（08/07/OpenAPI）推导用例，用模块构造函数 + 真
// PostgreSQL 装配；不使用 cmd/server 全量组合根，也不改生产代码。
//
// 门控：未设置 JUFE_TEST_POSTGRES_DSN 时 testutil.NewTestDatabase 会 skip（PR 档无库）。
// 隔离：每个测试自建 algo_test_* 临时数据库并在结束时 DROP；绝不触碰共享/受保护库。
package w5_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/adm"
	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	exportapp "jufe-algo/internal/export/app"
	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	ojiapp "jufe-algo/internal/oji/app"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task"
	taskapp "jufe-algo/internal/task/app"
	"jufe-algo/internal/team"
	teamapp "jufe-algo/internal/team/app"
	"jufe-algo/test/testutil"
)

// ── 会话与 HTTP 装配 ────────────────────────────────────────────────────────

// contentPrivateHandler breaks the embedded-field name clash between IAM's and
// CNT's PrivateHandler (same technique as cmd/server/private_handlers.go).
type contentPrivateHandler = content.PrivateHandler

// w5PrivateHandlers merges every private operation of the generated contract.
//
// Wired domains: CUL / CNT / EXP / ADM (the slices wired in this harness)
// plus ORG for the roster single-row create test (POST /api/roster-students,
// 《班级与名单》) — the same handler cmd/server mounts (serve.go). The remaining slices
// stay nil-typed so the method set stays complete: an unexercised route panics
// loudly, which is intentional — serving another domain must be a wiring decision,
// never an accident. The slice list mirrors cmd/server, including the TASK/TEAM
// slices the merged contract adds.
type w5PrivateHandlers struct {
	*iam.PrivateHandler
	*org.PrivateOrgHandler
	*ojdata.PrivateOJDHandler
	*ojdata.AchievementOJDHandler
	*oji.PrivateOJIBindingHandler
	*oji.PrivateOJISyncJobHandler
	*ojdata.ClassStatsOJDHandler
	*ojdata.TeamStatsOJDHandler
	*oji.PrivateOJIEventHandler
	*task.PrivateTaskHandler
	*team.PrivateTeamHandler
	*oji.PrivateOJIMatrixHandler
	*contentPrivateHandler
	*culture.PrivateCultureHandler
	*export.PrivateExportHandler
	*adm.PrivateADMHandler
}

// Compile-time merge check: the generated private interface grows with
// every new operation (DeleteUser is the latest), and a missing method would only
// surface as a compile error at the newPrivateHTTPHandler call. DeleteUser comes
// from the embedded *iam.PrivateHandler; its route stays unexercised here because
// newW5Stack intentionally leaves the IAM handler nil (the wired set is
// CUL/CNT/EXP/ADM + ORG, and an unowned route panics loudly).
var _ privateapi.StrictServerInterface = (*w5PrivateHandlers)(nil)

// newPrivateHTTPHandler mounts the generated strict-server router with the same
// problem+json error mapping as the composition root, plus the test-caller
// injection middleware: X-Test-User names an account, which is resolved through
// IAM's reader (the production PrincipalSource) into the principal the platform
// router would put in the request context.
func newPrivateHTTPHandler(h privateapi.StrictServerInterface, logger *slog.Logger,
	identities *iamapp.Reader) http.Handler {
	strict := privateapi.NewStrictHandlerWithOptions(h, nil, privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
			problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求体不是合法的 JSON 或字段类型不正确。")))
		},
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	})
	router := privateapi.HandlerWithOptions(strict, privateapi.StdHTTPServerOptions{
		BaseRouter: http.NewServeMux(),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, _ error) {
			problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求参数格式不正确。")))
		},
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Mirror the real composition root's RequestID middleware: tests set
		// X-Request-ID so audit rows can be matched to the exact request.
		traceID := r.Header.Get("X-Request-ID")
		if traceID == "" {
			traceID = "w5-test-" + uuid.NewString()
		}
		r = r.WithContext(problem.WithTraceID(r.Context(), traceID))
		if uid := r.Header.Get("X-Test-User"); uid != "" {
			principal, err := identities.Principal(r.Context(), uid)
			if err != nil {
				problem.Write(w, r, problem.FromError(err))
				return
			}
			r = r.WithContext(testutil.PrincipalContext(r.Context(), principal))
		}
		router.ServeHTTP(w, r)
	})
}

// ── 组装好的四域栈 ──────────────────────────────────────────────────────────

// w5Stack 是一个临时数据库上通过模块构造函数装配的真实四域栈。
//
// IAM/ORG/OJD 也是真实模块：CUL 的作者名/荣誉成员名、CNT 的 ACTIVE 用户 fan-out、
// EXP 的班级成员与提交流水都走真实跨域 Reader，而不是手写替身。
type w5Stack struct {
	t   *testing.T
	DSN string
	DB  *db.DB
	// Pool is the raw pool for fixtures and cross-checking persisted rows.
	Pool *pgxpool.Pool
	Log  *slog.Logger

	IAM  *iam.Module
	Org  *org.Module
	OJD  *ojdata.Module
	Task *task.Module
	Team *team.Module

	Culture *culture.Module
	Content *content.Module
	Export  *export.Module
	Adm     *adm.Module

	ExportEnqueuer    *fakeExportEnqueuer
	BroadcastEnqueuer *fakeBroadcastEnqueuer

	// UploadDir is the culture image root (t.TempDir()): the orphan-asset GC test
	// checks files there after a sweep.
	UploadDir string

	// HTTP routes the real private contract surface.
	HTTP http.Handler
}

// newW5Stack provisions a throwaway database, applies the baseline schema and
// assembles all modules through their public constructors.
//
// Without JUFE_TEST_POSTGRES_DSN the test is skipped by testutil.NewTestDatabase.
func newW5Stack(t *testing.T) *w5Stack {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, dsn := testutil.NewTestDB(t)
	pool := database.Pool()
	clk := clock.System{}
	idGen := ids.New(clk)
	auditWriter := adm.NewAuditWriter(pool, logger)

	iamModule := iam.New(iam.Deps{
		DB: database, Sessions: nil,
		ErrorHandler: nil, RequestErrorHandler: nil,
		IDs: idGen, Clock: clk, Audit: auditWriter,
		Config: emptyConfig{}, Purgers: iamapp.Purgers{}, ExportFiles: nil,
		ClaimRegistrar: nil, Logger: logger,
	})
	orgModule := org.New(org.Deps{
		Database: database, Clock: clk, Audit: auditWriter, Logger: logger,
		IAMReader: iamModule.Reader, UserReader: iamModule.Reader,
		Registrar: iamModule.Registration,
		// Production wires IAM's name projection into ORG's transaction
		// (domain_wiring.go); the roster single-row create test needs it for
		// "已认领学号同步姓名".
		NameSyncer: iamModule.NameSync,
	})
	ojdataModule := ojdata.New(ojdata.Deps{
		Pool: pool, Clock: clk, IDs: idGen, Tx: database, Logger: logger,
	})
	teamModule := team.New(team.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: auditWriter, Logger: logger,
		Users: iamModule.Reader,
	})
	taskModule := task.New(task.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: auditWriter, Logger: logger,
		Classes:       orgModule.Reader,
		Teams:         w5TaskTeamDirectory{reader: teamModule.Reader},
		Users:         iamModule.Reader,
		StudentIDs:    iamModule.Reader,
		JudgeSource:   ojdataModule.TaskJudge,
		SyncWatermark: nil,
	})

	uploadDir := t.TempDir()
	cultureModule := culture.New(culture.Deps{
		DB: database, Clock: clk, IDs: idGen,
		Audit: auditWriter, IAMReader: iamModule.Reader,
		UploadDir: uploadDir, Logger: logger,
	})

	broadcastEnqueuer := &fakeBroadcastEnqueuer{}
	contentModule := content.New(content.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: auditWriter,
		IdentityReader: iamModule.Reader, ActiveUsers: iamModule.Reader,
		BroadcastEnqueuer: broadcastEnqueuer, Logger: logger,
	})

	exportEnqueuer := &fakeExportEnqueuer{}
	exportModule := export.New(export.Deps{
		Database: database, Clock: clk, IDs: idGen, Audit: auditWriter,
		Identities:  testutil.IAMExportSource(iamModule.Reader),
		Org:         testutil.OrgExportSource(orgModule.Reader),
		Team:        w5TeamSourceAdapter{reader: teamModule.Reader},
		Task:        w5TaskSourceAdapter{reader: taskModule.Reader},
		Submissions: testutil.OJDExportSource(ojdataModule.Export),
		Enqueuer:    exportEnqueuer,
		ExportDir:   t.TempDir(),
		Logger:      logger,
	})

	admModule := adm.New(adm.Deps{
		Database: database, Clock: clk, IDs: idGen,
		Audit:      nil, // module-owned writer (with the UUIDv7 seam)
		Identities: iamModule.Reader, Logger: logger,
		Reports: admapp.PeriodReportSources{
			IAM: iamModule.Report, ORG: orgModule.Report, Team: teamModule.Report, Task: taskModule.Report,
			OJD: ojdataModule.Report, OJI: zeroOJIReportSource{}, Culture: cultureModule.Report,
			Content: contentModule.Report,
		},
	})

	handlers := &w5PrivateHandlers{
		// ORG serves the roster single-row create route (《班级与名单》); the harness
		// previously left it nil, which panicked on POST /api/roster-students.
		PrivateOrgHandler:     orgModule.Private,
		PrivateCultureHandler: cultureModule.Private,
		contentPrivateHandler: contentModule.Private,
		PrivateExportHandler:  exportModule.Private,
		PrivateADMHandler:     admModule.Private,
	}
	return &w5Stack{
		t: t, DSN: dsn, DB: database, Pool: pool, Log: logger,
		IAM: iamModule, Org: orgModule, OJD: ojdataModule, Task: taskModule, Team: teamModule,
		Culture: cultureModule, Content: contentModule, Export: exportModule, Adm: admModule,
		ExportEnqueuer: exportEnqueuer, BroadcastEnqueuer: broadcastEnqueuer,
		UploadDir: uploadDir,
		HTTP:      newPrivateHTTPHandler(handlers, logger, iamModule.Reader),
	}
}

// ── 跨域适配器（与 cmd/server 相同的接线形状）──────────────────────────────

// zeroOJIReportSource keeps the harness independent of OJI's full pipeline;
// its report endpoints are covered by the dedicated period-report integration tests.
type zeroOJIReportSource struct{}

func (zeroOJIReportSource) ReportOJIState(context.Context, []string, time.Time) (ojiapp.ReportOJIState, error) {
	return ojiapp.ReportOJIState{}, nil
}

func (zeroOJIReportSource) ReportOJIWindow(context.Context, []string, time.Time, time.Time) (ojiapp.ReportOJIWindow, error) {
	return ojiapp.ReportOJIWindow{}, nil
}

// emptyConfig implements IAM's ops.system_configs read port (invite code absent).
type emptyConfig struct{}

func (emptyConfig) Get(context.Context, string) (json.RawMessage, error) {
	return nil, iamapp.ErrConfigNotFound
}

// w5TaskTeamDirectory adapts TEAM's Reader to TASK's TeamDirectory port.
type w5TaskTeamDirectory struct{ reader *teamapp.Reader }

func (d w5TaskTeamDirectory) TeamBrief(ctx context.Context, teamID string) (taskapp.TeamBrief, bool, error) {
	brief, ok, err := d.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return taskapp.TeamBrief{}, ok, err
	}
	return taskapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status, LeaderID: brief.LeaderID}, true, nil
}

func (d w5TaskTeamDirectory) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	return d.reader.ListTeamMembers(ctx, teamID)
}

// w5TeamSourceAdapter implements export/app.TeamSource on TEAM's Reader.
type w5TeamSourceAdapter struct{ reader *teamapp.Reader }

func (a w5TeamSourceAdapter) TeamBrief(ctx context.Context, teamID string) (exportapp.TeamBrief, bool, error) {
	brief, ok, err := a.reader.TeamBrief(ctx, teamID)
	if err != nil || !ok {
		return exportapp.TeamBrief{}, ok, err
	}
	return exportapp.TeamBrief{ID: brief.ID, Name: brief.Name, Status: brief.Status}, true, nil
}

func (a w5TeamSourceAdapter) ListTeamMembers(ctx context.Context, teamID string) ([]string, error) {
	return a.reader.ListTeamMembers(ctx, teamID)
}

// w5TaskSourceAdapter implements export/app.TaskSource on TASK's Reader.
type w5TaskSourceAdapter struct{ reader *task.Reader }

func (a w5TaskSourceAdapter) TaskBrief(ctx context.Context, taskID string) (exportapp.TaskBrief, bool, error) {
	brief, err := a.reader.TaskBrief(ctx, taskID)
	if err != nil {
		if boundary := problem.AsError(taskapp.AsProblem(err)); boundary != nil && boundary.Code == problem.NotFound {
			return exportapp.TaskBrief{}, false, nil
		}
		return exportapp.TaskBrief{}, false, err
	}
	title := brief.Title
	if brief.Status == "ARCHIVED" {
		if snapshot, ok, snapErr := a.reader.TaskSnapshot(ctx, taskID); snapErr != nil {
			return exportapp.TaskBrief{}, false, snapErr
		} else if ok {
			title = snapshot.Title
		}
	}
	return exportapp.TaskBrief{ID: brief.ID, Title: title, Status: brief.Status}, true, nil
}

func (a w5TaskSourceAdapter) TaskMembers(ctx context.Context, taskID string) ([]exportapp.TaskMember, error) {
	members, err := a.reader.TaskMembers(ctx, taskID)
	if err != nil {
		return nil, err
	}
	out := make([]exportapp.TaskMember, 0, len(members))
	for _, member := range members {
		out = append(out, exportapp.TaskMember{UserID: member.UserID, Name: member.Name})
	}
	return out, nil
}

// fakeExportEnqueuer records InsertTx calls (the River seam) so tests can drive
// the worker body explicitly (worker.Run) instead of a real River client.
type fakeExportEnqueuer struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeExportEnqueuer) InsertTx(context.Context, uuid.UUID) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return int64(f.calls), nil
}

func (f *fakeExportEnqueuer) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeBroadcastEnqueuer records the fan-out enqueue inside the caller's tx.
type fakeBroadcastEnqueuer struct {
	mu  sync.Mutex
	ids []uuid.UUID
}

func (f *fakeBroadcastEnqueuer) EnqueueBroadcast(_ context.Context, broadcastID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, broadcastID)
	return nil
}

func (f *fakeBroadcastEnqueuer) IDs() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uuid.UUID(nil), f.ids...)
}

// ── HTTP 测试辅助 ───────────────────────────────────────────────────────────

// httpResponse keeps the local name for the shared response shape; RequestID
// carries the X-Request-ID attached to the request so audit assertions can
// match request_id exactly.
type httpResponse = testutil.Response

// request performs one HTTP request against the assembled private surface.
//
// unsafe methods carry X-CSRF-Token: the generated router binds the required
// header (the real value check is middleware outside this harness).
func (s *w5Stack) request(t *testing.T, method, path, userID string, body []byte, contentType string) httpResponse {
	t.Helper()
	return s.requestWithHeaders(t, method, path, userID, body, contentType, nil)
}

// requestWithHeaders is request plus extra headers set after the harness defaults.
func (s *w5Stack) requestWithHeaders(t *testing.T, method, path, userID string, body []byte, contentType string, headers map[string]string) httpResponse {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-Request-ID", "w5-test-"+uuid.NewString())
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		req.Header.Set("X-CSRF-Token", "test-csrf-token")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return s.serve(t, req)
}

// serve executes one prepared request and reads the response.
func (s *w5Stack) serve(t *testing.T, req *http.Request) httpResponse {
	t.Helper()
	return testutil.Serve(t, s.HTTP, req)
}

// doJSON performs a JSON request.
func (s *w5Stack) doJSON(t *testing.T, method, path, userID string, payload any) httpResponse {
	t.Helper()
	var raw []byte
	if payload != nil {
		raw = testutil.JSONBytes(t, payload)
	}
	return s.request(t, method, path, userID, raw, "application/json")
}

// postJSONWith is POST with extra headers (Idempotency-Key).
func (s *w5Stack) postJSONWith(t *testing.T, path, userID string, payload any, headers map[string]string) httpResponse {
	t.Helper()
	return s.requestWithHeaders(t, http.MethodPost, path, userID, testutil.JSONBytes(t, payload), "application/json", headers)
}

// getWith is GET with extra request headers (Range, If-None-Match).
func (s *w5Stack) getWith(t *testing.T, path, userID string, headers map[string]string) httpResponse {
	t.Helper()
	return s.requestWithHeaders(t, http.MethodGet, path, userID, nil, "", headers)
}

// pageIDs projects one list page onto its item ids.
func pageIDs(page map[string]any) []string {
	items, _ := page["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, item := range items {
		row, _ := item.(map[string]any)
		id, _ := row["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

// collectPageIDs walks a cursor-paginated list and returns all item ids.
func (s *w5Stack) collectPageIDs(t *testing.T, path, userID string, maxPages int) []string {
	t.Helper()
	return s.collectPageIDsLimited(t, path, userID, maxPages, 0)
}

// collectPageIDsLimited is collectPageIDs that also enforces a per-page item
// ceiling when maxPerPage > 0.
func (s *w5Stack) collectPageIDsLimited(t *testing.T, path, userID string, maxPages, maxPerPage int) []string {
	t.Helper()
	ids := make([]string, 0)
	for page := 0; page < maxPages && path != ""; page++ {
		resp := s.get(t, path, userID)
		requireStatus(t, resp, http.StatusOK)
		body := decodeMap(t, resp)
		items, _ := body["items"].([]any)
		if maxPerPage > 0 && len(items) > maxPerPage {
			t.Fatalf("page size = %d, want <= %d", len(items), maxPerPage)
		}
		ids = append(ids, pageIDs(body)...)
		next, _ := body["next"].(string)
		path = next
	}
	return ids
}

// uploadFile posts one multipart image part with an explicit declared Content-Type.
func (s *w5Stack) uploadFile(t *testing.T, userID, filename, declaredMIME string, data []byte) httpResponse {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	header.Set("Content-Type", declaredMIME)
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return s.request(t, http.MethodPost, "/api/culture/assets", userID, buf.Bytes(), writer.FormDataContentType())
}

// ── 断言辅助 ───────────────────────────────────────────────────────────────

// Assertion helpers keep their local names while delegating to testutil so the
// existing w5 cases stay readable.
var (
	requireStatus         = testutil.RequireStatus
	requireProblem        = testutil.RequireProblem
	decodeMap             = testutil.DecodeMap
	requireHeader         = testutil.RequireHeader
	requireContainsHeader = testutil.RequireContainsHeader
)

// decodeJSON decodes the response body into T.
func decodeJSON[T any](t *testing.T, resp httpResponse) T {
	t.Helper()
	return testutil.DecodeJSON[T](t, resp)
}

// ── 数据夹具 ───────────────────────────────────────────────────────────────

// seedUser inserts one real iam.users row and returns its id.
func (s *w5Stack) seedUser(t *testing.T, role, name, username string, studentID *string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if err := s.insertUser(t, id, role, name, username, studentID, "ACTIVE"); err != nil {
		t.Fatalf("seed user %q: %v", username, err)
	}
	return id
}

// insertUser inserts one iam.users row with an explicit status.
func (s *w5Stack) insertUser(t *testing.T, id uuid.UUID, role, name, username string, studentID *string, status string) error {
	t.Helper()
	_, err := s.Pool.Exec(context.Background(),
		`INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		 VALUES ($1, $2, $3, $4, $5, $6, 'x')`,
		id, username, name, role, status, studentID)
	return err
}

// seedClass inserts one class and its membership rows for the given users.
func (s *w5Stack) seedClass(t *testing.T, classType, name string, memberIDs ...uuid.UUID) uuid.UUID {
	t.Helper()
	classID := uuid.New()
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO org.classes (id, type, name) VALUES ($1, $2, $3)`, classID, classType, name); err != nil {
		t.Fatalf("seed class: %v", err)
	}
	for _, userID := range memberIDs {
		s.addMembership(t, classID, classType, userID)
	}
	return classID
}

// addMembership adds one member to a class (ORG's projection table).
func (s *w5Stack) addMembership(t *testing.T, classID uuid.UUID, classType string, userID uuid.UUID) {
	t.Helper()
	column := "admin_class_id"
	if classType == "ELECTIVE" {
		column = "elective_class_id"
	}
	query := `INSERT INTO org.memberships (user_id, ` + column + `) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET ` + column + ` = EXCLUDED.` + column
	if _, err := s.Pool.Exec(context.Background(), query, userID, classID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
}

// seedSubmission inserts one real ojdata.submissions row.
func (s *w5Stack) seedSubmission(t *testing.T, userID uuid.UUID, platform, key, name, verdict string, at time.Time) {
	t.Helper()
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO ojdata.submissions
		 (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		uuid.New(), userID, platform, uuid.NewString(), key, name, verdict, at); err != nil {
		t.Fatalf("seed submission: %v", err)
	}
}

// countRows runs a count query and fails the test on error.
func (s *w5Stack) countRows(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := s.Pool.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return count
}

// countOperationLogs counts audit rows for one action (optionally target id).
func (s *w5Stack) countOperationLogs(t *testing.T, action, targetID string) int64 {
	t.Helper()
	if targetID == "" {
		return s.countRows(t, `SELECT count(*) FROM ops.operation_logs WHERE action = $1`, action)
	}
	return s.countRows(t, `SELECT count(*) FROM ops.operation_logs WHERE action = $1 AND target_id = $2`, action, targetID)
}

// pngBytes encodes a tiny valid PNG image.
func pngBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			img.Set(x, y, color.RGBA{R: 10, G: 200, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// get is the GET convenience.
func (s *w5Stack) get(t *testing.T, path, userID string) httpResponse {
	t.Helper()
	return s.request(t, http.MethodGet, path, userID, nil, "")
}
