//go:build integration

package oji_test

// W3 独立测试（第二段）· 插件同步公开接口的真 PG 端到端（08 §2.9；public.yaml）。
//
// 链路：生成的 public strict-server -> 生产错误编码器 -> OJI Module（真 repo/事务）
//       -> OJD IngestPluginPage（真写 ojdata.submissions / solved_problems）。
// 因此断言同时覆盖 HTTP 契约、会话状态机、落库事实与审计行。
//
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每个用例自建 algo_test_* 库并 DROP
// （testutil.NewTestDatabase），-p 1 串行。
//
// 缺陷边界：cmd/server 的协议闸门（package main）不可 import，HTTP 426 未覆盖；
// cmd/server 当前也未把 RequestErrorEncoder 装到 StdHTTPServerOptions，Header 绑定
// 错误会是 text/plain——本夹具按契约装编码器，见交付 defect 清单。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/contractkit"
	"jufe-algo/test/testutil"
)

const (
	w3cOpCreate = "postPluginSyncSession"
	w3cOpPage   = "postPluginSyncSessionPage"
	w3cOpStatus = "getPluginSyncSession"
)

var (
	w3cContractOnce sync.Once
	w3cContractDoc  *openapi3.T
	w3cContractErr  error
)

func w3cContract(t *testing.T) *openapi3.T {
	t.Helper()
	w3cContractOnce.Do(func() { w3cContractDoc, w3cContractErr = contractkit.LoadSpec() })
	if w3cContractErr != nil {
		t.Fatalf("加载 OpenAPI 契约失败: %v", w3cContractErr)
	}
	return w3cContractDoc
}

// integrationPublicSurface 只为满足 StrictServerInterface：业务只用到 5 个插件 operation，
// IAM 的 6 个公共 operation 在本文件永不调用。
type integrationPublicSurface struct {
	*oji.PublicOJIEventHandler
}

func (integrationPublicSurface) PostAuthClaimRegistration(context.Context, publicapi.PostAuthClaimRegistrationRequestObject) (publicapi.PostAuthClaimRegistrationResponseObject, error) {
	return nil, fmt.Errorf("test harness: postAuthClaimRegistration 不在本组用例范围")
}

func (integrationPublicSurface) PatchAuthPassword(context.Context, publicapi.PatchAuthPasswordRequestObject) (publicapi.PatchAuthPasswordResponseObject, error) {
	return nil, fmt.Errorf("test harness: patchAuthPassword 不在本组用例范围")
}

func (integrationPublicSurface) DeleteAuthSession(context.Context, publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error) {
	return nil, fmt.Errorf("test harness: deleteAuthSession 不在本组用例范围")
}

func (integrationPublicSurface) GetAuthSession(context.Context, publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error) {
	return nil, fmt.Errorf("test harness: getAuthSession 不在本组用例范围")
}

func (integrationPublicSurface) PostAuthSession(context.Context, publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	return nil, fmt.Errorf("test harness: postAuthSession 不在本组用例范围")
}

func (integrationPublicSurface) PostAuthTeacherRegistration(context.Context, publicapi.PostAuthTeacherRegistrationRequestObject) (publicapi.PostAuthTeacherRegistrationResponseObject, error) {
	return nil, fmt.Errorf("test harness: postAuthTeacherRegistration 不在本组用例范围")
}

// w3cEnv 是一个已迁移、已装配 OJI+OJD 的临时库与 HTTP 服务。
type w3cEnv struct {
	t        *testing.T
	ctx      context.Context
	pool     *pgxpool.Pool
	server   *httptest.Server
	userID   string
	platform string
}

func w3cOpen(t *testing.T, platform string) *w3cEnv {
	t.Helper()
	testutil.RequirePostgres(t, "OJI 插件同步会话 HTTP（真 PostgreSQL）")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn, MaxConns: 5, MinConns: 1}, logger)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(database.Close)

	ojdataModule := ojdata.New(ojdata.Deps{
		Pool: database.Pool(), Clock: clock.System{}, IDs: ids.New(clock.System{}),
		TxRunner: database, Logger: logger,
	})
	ojiModule := oji.New(oji.Deps{
		DB: database, Logger: logger,
		Purger:     ojdataModule.Purger,
		PageIngest: oji.OJDPluginPageIngest{Ingest: ojdataModule.Ingest},
	})
	strict := publicapi.NewStrictHandlerWithOptions(
		integrationPublicSurface{PublicOJIEventHandler: ojiModule.PublicOJIEventHandler}, nil,
		publicapi.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
			ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
		},
	)
	server := httptest.NewServer(publicapi.HandlerWithOptions(strict, publicapi.StdHTTPServerOptions{
		ErrorHandlerFunc: httpapi.RequestErrorEncoder(),
	}))
	t.Cleanup(server.Close)
	return &w3cEnv{t: t, ctx: ctx, pool: database.Pool(), server: server,
		userID: uuid.NewString(), platform: platform}
}

// seedAuthorization 写一条 device-token 授权行（token 只存 SHA-256 hex，08 §2.8）。
func (e *w3cEnv) seedAuthorization(platform, token, status string, expiresAt time.Time) string {
	e.t.Helper()
	id := uuid.NewString()
	_, err := e.pool.Exec(e.ctx,
		"INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, token_hash, scope, expires_at) "+
			"VALUES ($1, $2, $3, $4, $5, 'oj.sync', $6)",
		uuid.MustParse(id), uuid.MustParse(e.userID), platform, status, w3cHash(token), expiresAt)
	if err != nil {
		e.t.Fatalf("seed authorization: %v", err)
	}
	return id
}

// seedBinding 写一条 platform_accounts 行，用 binding_version 断言 generation 语义（I-167）。
func (e *w3cEnv) seedBinding(version int) {
	e.t.Helper()
	_, err := e.pool.Exec(e.ctx,
		"INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at) "+
			"VALUES ($1, $2, $3, $4, $5, now())",
		uuid.New(), uuid.MustParse(e.userID), e.platform, "w3c-"+uuid.NewString()[:8], version)
	if err != nil {
		e.t.Fatalf("seed binding: %v", err)
	}
}

func w3cHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

type w3cHTTPResult struct {
	Status int
	Header http.Header
	Body   []byte
}

func (e *w3cEnv) do(method, path string, body any, headers map[string]string) w3cHTTPResult {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("encode body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(e.ctx, method, e.server.URL+path, reader)
	if err != nil {
		e.t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := e.server.Client().Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response: %v", err)
	}
	return w3cHTTPResult{Status: resp.StatusCode, Header: resp.Header, Body: raw}
}

func (e *w3cEnv) createSession(token, platform, requestID string, perPage, remoteCount int) w3cHTTPResult {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/plugin/sync-sessions", map[string]any{
		"platform": platform, "request_id": requestID, "per_page": perPage, "remote_count": remoteCount,
	}, map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Token":            token,
	})
}

func (e *w3cEnv) submitPage(sessionID, sessionToken string, body map[string]any) w3cHTTPResult {
	e.t.Helper()
	return e.do(http.MethodPost, "/api/plugin/sync-sessions/"+sessionID+"/pages", body, map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Session-Token":    sessionToken,
	})
}

func (e *w3cEnv) getStatus(sessionID, token string) w3cHTTPResult {
	e.t.Helper()
	return e.do(http.MethodGet, "/api/plugin/sync-sessions/"+sessionID, nil, map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Session-Token":    token,
	})
}

// syncRecord 是页内一条记录的最小字段集（public.yaml PluginSyncRecord.required）。
type syncRecord struct {
	ID        string
	Key       string
	Verdict   string
	Submitted time.Time
}

func (e *w3cEnv) digest(records []syncRecord) string {
	e.t.Helper()
	encoded := make([]string, 0, len(records))
	for _, record := range records {
		encoded = append(encoded, strings.Join([]string{
			record.ID, record.Key, record.Verdict,
			fmt.Sprintf("%d", record.Submitted.UnixMilli()),
		}, "\x1f"))
	}
	sum := sha256.Sum256([]byte(strings.Join(encoded, "\x1e")))
	return hex.EncodeToString(sum[:])
}

func (e *w3cEnv) pageBody(page int, records []syncRecord, hasNext bool, checkpoint *string) map[string]any {
	e.t.Helper()
	items := make([]map[string]any, 0, len(records))
	for _, record := range records {
		items = append(items, map[string]any{
			"external_submit_id": record.ID, "problem_key": record.Key,
			"verdict": record.Verdict, "submitted_at": record.Submitted.UTC().Format(time.RFC3339),
		})
	}
	body := map[string]any{
		"page": page, "records": items, "digest": e.digest(records), "has_next": hasNext,
	}
	if checkpoint != nil {
		body["checkpoint"] = *checkpoint
	}
	return body
}

func (e *w3cEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, query, args...).Scan(&n); err != nil {
		e.t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func (e *w3cEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, query, args...); err != nil {
		e.t.Fatalf("exec %q: %v", query, err)
	}
}

type w3cSessionRow struct {
	Status       string
	ExpectedPage int
	PerPage      int
	Generation   int
	RemoteCount  int64
	Checkpoint   string
}

func (e *w3cEnv) sessionRow(id string) w3cSessionRow {
	e.t.Helper()
	var row w3cSessionRow
	err := e.pool.QueryRow(e.ctx,
		"SELECT status, expected_page, per_page, generation, remote_count, checkpoint "+
			"FROM oj.plugin_sync_sessions WHERE id = $1", uuid.MustParse(id)).
		Scan(&row.Status, &row.ExpectedPage, &row.PerPage, &row.Generation, &row.RemoteCount, &row.Checkpoint)
	if err != nil {
		e.t.Fatalf("load session %s: %v", id, err)
	}
	return row
}

type w3cRunRow struct {
	Status  string
	Reason  *string
	Fetched int64
}

func (e *w3cEnv) runRow(id string) w3cRunRow {
	e.t.Helper()
	var row w3cRunRow
	err := e.pool.QueryRow(e.ctx,
		"SELECT status, completion_reason, fetched_count FROM oj.plugin_sync_runs WHERE id = $1",
		uuid.MustParse(id)).Scan(&row.Status, &row.Reason, &row.Fetched)
	if err != nil {
		e.t.Fatalf("load run %s: %v", id, err)
	}
	return row
}

func w3cAssertProblem(t *testing.T, result w3cHTTPResult, operationID string, wantStatus int, wantCode string) {
	t.Helper()
	if result.Status != wantStatus {
		t.Fatalf("%s status = %d，want %d；body=%s", operationID, result.Status, wantStatus, result.Body)
	}
	contractkit.AssertProblem(t, w3cContract(t), operationID, result.Status, result.Header, result.Body, wantCode)
}

func w3cAssertResponse(t *testing.T, result w3cHTTPResult, operationID string) {
	t.Helper()
	contractkit.AssertResponse(t, w3cContract(t), operationID, result.Status, result.Header, result.Body)
}

func w3cDecode(t *testing.T, result w3cHTTPResult) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(result.Body, &object); err != nil {
		t.Fatalf("decode: %v (%s)", err, result.Body)
	}
	return object
}

func w3cSessionID(t *testing.T, result w3cHTTPResult) (string, string) {
	t.Helper()
	object := w3cDecode(t, result)
	sessionID, _ := object["session_id"].(string)
	token, _ := object["session_token"].(string)
	if sessionID == "" || token == "" {
		t.Fatalf("201 body 缺少 session_id/session_token: %v", object)
	}
	return sessionID, token
}

// TestW3CIntegrationStartAuthReplay（08 §2.8-4/2.8-5、§2.9-1；I-167）
//
// 201+Location、同 request_id 200 重放（不重复建会话/run）、device token 认证
// （错误/过期/撤销/平台不匹配/Header 混用一律 401）、generation=binding_version。
func TestW3CIntegrationStartAuthReplay(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedBinding(3) // I-167：generation 是绑定代次，不是 restart 计数
	env.seedAuthorization("LUOGU", "device-token-A", "ACTIVE", time.Now().Add(90*24*time.Hour))

	body := map[string]any{"platform": "LUOGU", "request_id": "request-0001", "per_page": 20, "remote_count": 3}
	headers := map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": "device-token-A"}
	first := env.do(http.MethodPost, "/api/plugin/sync-sessions", body, headers)
	if first.Status != http.StatusCreated {
		t.Fatalf("新建 status = %d，want 201；body=%s", first.Status, first.Body)
	}
	w3cAssertResponse(t, first, w3cOpCreate)
	sessionID, sessionToken := w3cSessionID(t, first)
	if location := first.Header.Get("Location"); location != "/api/plugin/sync-sessions/"+sessionID {
		t.Fatalf("Location = %q，want /api/plugin/sync-sessions/%s", location, sessionID)
	}
	created := w3cDecode(t, first)
	expiresRaw, _ := created["expires_at"].(string)
	expiresAt, err := time.Parse(time.RFC3339, expiresRaw)
	if err != nil {
		t.Fatalf("expires_at 解析失败: %v (%q)", err, expiresRaw)
	}
	if ttl := time.Until(expiresAt); ttl < 25*time.Minute || ttl > 35*time.Minute {
		t.Fatalf("expires_at 距今 %v，want 约 30min TTL（08 §2.9）", ttl)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_sessions"); got != 1 {
		t.Fatalf("sessions = %d，want 1", got)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_runs"); got != 1 {
		t.Fatalf("runs = %d，want 1", got)
	}
	if row := env.sessionRow(sessionID); row.Status != "ACTIVE" || row.ExpectedPage != 1 ||
		row.PerPage != 20 || row.RemoteCount != 3 || row.Generation != 3 {
		t.Fatalf("session row = %+v，want ACTIVE/1/20/3/generation=3", row)
	}

	// 同 request_id 重放：200、同会话、token 轮换、不重复建 run。
	replay := env.do(http.MethodPost, "/api/plugin/sync-sessions", body, headers)
	if replay.Status != http.StatusOK {
		t.Fatalf("重放 status = %d，want 200；body=%s", replay.Status, replay.Body)
	}
	w3cAssertResponse(t, replay, w3cOpCreate)
	replayID, replayToken := w3cSessionID(t, replay)
	if replayID != sessionID {
		t.Fatalf("重放 session_id = %s，want 同一会话 %s", replayID, sessionID)
	}
	if replayToken == sessionToken {
		t.Fatal("重放必须轮换 session token（明文只在本次响应）")
	}
	if location := replay.Header.Get("Location"); location != "" {
		t.Fatalf("重放不应返回 Location，got %q", location)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_sessions"); got != 1 {
		t.Fatalf("重放后 sessions = %d，want 1", got)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_runs"); got != 1 {
		t.Fatalf("重放后 runs = %d，want 1", got)
	}

	// 错误凭据一律 401，且不落任何会话。
	invalidCases := []struct {
		name     string
		token    string
		platform string
	}{
		{"wrong token", "no-such-token", "LUOGU"},
		{"platform mismatch", "device-token-A", "QOJ"},
		{"session token as device token", replayToken, "LUOGU"},
	}
	for _, tc := range invalidCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			result := env.do(http.MethodPost, "/api/plugin/sync-sessions", map[string]any{
				"platform": tc.platform, "request_id": "request-bad-" + strings.ReplaceAll(tc.name, " ", "-"),
				"per_page": 20, "remote_count": 1,
			}, map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": tc.token})
			w3cAssertProblem(t, result, w3cOpCreate, http.StatusUnauthorized, string(problem.Unauthenticated))
		})
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_sessions"); got != 1 {
		t.Fatalf("失败请求后 sessions = %d，want 1", got)
	}

	// 过期/撤销授权 fail-closed。
	env.seedAuthorization("LUOGU", "device-token-expired", "ACTIVE", time.Now().Add(-time.Minute))
	env.seedAuthorization("LUOGU", "device-token-revoked", "REVOKED", time.Now().Add(time.Hour))
	for _, token := range []string{"device-token-expired", "device-token-revoked"} {
		result := env.do(http.MethodPost, "/api/plugin/sync-sessions", map[string]any{
			"platform": "LUOGU", "request_id": "request-auth-" + token, "per_page": 20, "remote_count": 1,
		}, map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token})
		w3cAssertProblem(t, result, w3cOpCreate, http.StatusUnauthorized, string(problem.Unauthenticated))
	}

	// 分页接口不认 device token（两种 token 必须分开）。
	crossUse := env.submitPage(sessionID, "device-token-A", env.pageBody(1, nil, true, nil))
	w3cAssertProblem(t, crossUse, w3cOpPage, http.StatusUnauthorized, string(problem.Unauthenticated))
}

// TestW3CIntegrationPageLifecycle（08 §2.9-2/2.9-3/2.9-5）
//
// 正常页 -> 重复页幂等 -> 页序/digest/页大小 422 -> 完成 -> 完成态幂等读取；
// 同时断言只写 submissions/solved_problems。
func TestW3CIntegrationPageLifecycle(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedAuthorization("LUOGU", "device-token-page", "ACTIVE", time.Now().Add(90*24*time.Hour))
	start := env.createSession("device-token-page", "LUOGU", "request-page-1", 20, 3)
	if start.Status != http.StatusCreated {
		t.Fatalf("start status = %d；body=%s", start.Status, start.Body)
	}
	sessionID, sessionToken := w3cSessionID(t, start)

	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	firstPage := []syncRecord{
		{ID: "1001", Key: "P1001", Verdict: "AC", Submitted: base},
		{ID: "1002", Key: "P1002", Verdict: "WA", Submitted: base.Add(time.Minute)},
	}
	checkpoint := "cp-1"
	page1 := env.submitPage(sessionID, sessionToken, env.pageBody(1, firstPage, true, &checkpoint))
	if page1.Status != http.StatusOK {
		t.Fatalf("page1 status = %d；body=%s", page1.Status, page1.Body)
	}
	w3cAssertResponse(t, page1, w3cOpPage)
	if body := w3cDecode(t, page1); body["accepted"] != float64(2) || body["duplicated"] != false ||
		body["next_expected_page"] != float64(2) || body["checkpoint"] != checkpoint {
		t.Fatalf("page1 receipt = %v，want accepted=2 next=2 checkpoint=cp-1", body)
	}
	if got := env.count("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = 'LUOGU'",
		uuid.MustParse(env.userID)); got != 2 {
		t.Fatalf("submissions = %d，want 2（插件页只写真实明细）", got)
	}
	if got := env.count("SELECT count(*) FROM ojdata.solved_problems WHERE user_id = $1 AND platform = 'LUOGU'",
		uuid.MustParse(env.userID)); got != 1 {
		t.Fatalf("solved = %d，want 1（仅 AC 题）", got)
	}
	if row := env.sessionRow(sessionID); row.ExpectedPage != 2 || row.Checkpoint != checkpoint {
		t.Fatalf("session = %+v，want expected_page=2 checkpoint=cp-1", row)
	}

	// 重复页：幂等回执，不重复 ingest、不推进。
	duplicate := env.submitPage(sessionID, sessionToken, env.pageBody(1, firstPage, true, &checkpoint))
	if duplicate.Status != http.StatusOK {
		t.Fatalf("重复页 status = %d；body=%s", duplicate.Status, duplicate.Body)
	}
	if body := w3cDecode(t, duplicate); body["duplicated"] != true || body["accepted"] != float64(0) {
		t.Fatalf("重复页回执 = %v，want duplicated=true accepted=0", body)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_pages"); got != 1 {
		t.Fatalf("receipts = %d，want 1", got)
	}
	if got := env.count("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = 'LUOGU'",
		uuid.MustParse(env.userID)); got != 2 {
		t.Fatalf("重复页后 submissions = %d，want 2", got)
	}

	// 页序错误：422 UNPROCESSABLE，会话仍 ACTIVE。
	outOfOrder := env.submitPage(sessionID, sessionToken, env.pageBody(3, nil, true, nil))
	w3cAssertProblem(t, outOfOrder, w3cOpPage, http.StatusUnprocessableEntity, string(problem.Unprocessable))
	if row := env.sessionRow(sessionID); row.Status != "ACTIVE" || row.ExpectedPage != 2 {
		t.Fatalf("页序错误后 session = %+v，want ACTIVE/2", row)
	}

	// digest 不匹配：422，不写回执。
	mismatch := env.pageBody(2, nil, true, nil)
	mismatch["digest"] = strings.Repeat("0", 64)
	w3cAssertProblem(t, env.submitPage(sessionID, sessionToken, mismatch), w3cOpPage,
		http.StatusUnprocessableEntity, string(problem.Unprocessable))
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_pages"); got != 1 {
		t.Fatalf("digest 失败后 receipts = %d，want 1", got)
	}

	// 页内条数 > 会话 per_page：422，不 ingest。
	tooMany := make([]syncRecord, 21)
	for index := range tooMany {
		tooMany[index] = syncRecord{ID: fmt.Sprintf("9%03d", index), Key: "P9", Verdict: "WA", Submitted: base}
	}
	w3cAssertProblem(t, env.submitPage(sessionID, sessionToken, env.pageBody(2, tooMany, true, nil)), w3cOpPage,
		http.StatusUnprocessableEntity, string(problem.Unprocessable))

	// 完成：has_next=false -> remote_end，run SUCCEEDED。
	finish := env.submitPage(sessionID, sessionToken, env.pageBody(2, nil, false, nil))
	if finish.Status != http.StatusOK {
		t.Fatalf("完成页 status = %d；body=%s", finish.Status, finish.Body)
	}
	if body := w3cDecode(t, finish); body["completed"] != true {
		t.Fatalf("完成页回执 = %v，want completed=true", body)
	}
	if row := env.sessionRow(sessionID); row.Status != "DONE" || row.ExpectedPage != 3 {
		t.Fatalf("完成后 session = %+v，want DONE/3", row)
	}
	run := env.runRow(sessionID)
	if run.Status != "SUCCEEDED" || run.Reason == nil || *run.Reason != "remote_end" || run.Fetched != 2 {
		t.Fatalf("完成后 run = %+v，want SUCCEEDED/remote_end/fetched=2", run)
	}

	// 完成态幂等读取：连续两次 GET body 相同，不改变状态。
	status1 := env.getStatus(sessionID, sessionToken)
	if status1.Status != http.StatusOK {
		t.Fatalf("完成态 GET = %d；body=%s", status1.Status, status1.Body)
	}
	w3cAssertResponse(t, status1, w3cOpStatus)
	status2 := env.getStatus(sessionID, sessionToken)
	if status2.Status != http.StatusOK || !bytes.Equal(status1.Body, status2.Body) {
		t.Fatalf("完成态 GET 不幂等：first=%s second=%s", status1.Body, status2.Body)
	}
	if body := w3cDecode(t, status1); body["status"] != "DONE" || body["completed"] != true ||
		body["pages_received"] != float64(2) || body["records_received"] != float64(2) {
		t.Fatalf("status body = %v，want DONE/completed/2 页 2 条", body)
	}
	if got := env.count("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = 'LUOGU'",
		uuid.MustParse(env.userID)); got != 2 {
		t.Fatalf("完成后 submissions = %d，want 2", got)
	}
	// 写死红线：不得有汇总表行（插件页只写两张事实表）。
	if got := env.count("SELECT count(*) FROM ojdata.platform_stats WHERE user_id = $1",
		uuid.MustParse(env.userID)); got != 0 {
		t.Fatalf("plugin page 写了 platform_stats %d 行（08 §2.9-5 红线）", got)
	}
	if got := env.count("SELECT count(*) FROM ojdata.platform_daily_stats WHERE user_id = $1",
		uuid.MustParse(env.userID)); got != 0 {
		t.Fatalf("plugin page 写了 platform_daily_stats %d 行（08 §2.9-5 红线）", got)
	}
}

// TestW3CIntegrationRestartExceeded（I-167；08 §2.9-4）
//
// MAX(restart)=3 后同页内容再变化：409 FAILED_PRECONDITION，会话/运行 TERMINATED，
// completion_reason=restart_exceeded，且不 ingest。
func TestW3CIntegrationRestartExceeded(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedAuthorization("LUOGU", "device-token-restart", "ACTIVE", time.Now().Add(90*24*time.Hour))
	start := env.createSession("device-token-restart", "LUOGU", "request-restart-1", 20, 100)
	if start.Status != http.StatusCreated {
		t.Fatalf("start status = %d；body=%s", start.Status, start.Body)
	}
	sessionID, sessionToken := w3cSessionID(t, start)
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if got := env.submitPage(sessionID, sessionToken, env.pageBody(1,
		[]syncRecord{{ID: "1", Key: "P1", Verdict: "AC", Submitted: base}}, true, nil)); got.Status != http.StatusOK {
		t.Fatalf("page1 status = %d；body=%s", got.Status, got.Body)
	}
	// 模拟已完成 3 次重扫（restart=1..3 的回执由重启路径写入；这里直接落库）。
	for restart := 1; restart <= 3; restart++ {
		env.exec("INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest, records_count) "+
			"VALUES ($1, $2, 1, $3, 1)",
			uuid.MustParse(sessionID), restart, strings.Repeat("b", 64))
	}
	// 页面内容再次变化（digest 与 restart=3 的回执不同）→ 第 4 次重扫超限。
	changed := env.pageBody(1, []syncRecord{{ID: "2", Key: "P2", Verdict: "WA", Submitted: base}}, true, nil)
	result := env.submitPage(sessionID, sessionToken, changed)
	w3cAssertProblem(t, result, w3cOpPage, http.StatusConflict, string(problem.FailedPrecondition))
	if got := env.count("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1",
		uuid.MustParse(env.userID)); got != 1 {
		t.Fatalf("restart 超限页被 ingest：submissions = %d，want 1", got)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_pages"); got != 4 {
		t.Fatalf("receipts = %d，want 4（1 正常页 + 3 重扫，超限页不写回执）", got)
	}
	// 规范要求“终止会话/运行并保留断点”（I-167、08 §2.9-4）：终止态必须落库。
	// G-34（P3）：实现已修复（internal/oji/app/plugin_sync_page_integration_test.go:105 独立
	// 硬验证），此处由 KNOWN DEFECT 软断言升级为硬断言，防止回退。
	row, run := env.sessionRow(sessionID), env.runRow(sessionID)
	if row.Status != "TERMINATED" || run.Status != "TERMINATED" {
		t.Fatalf("restart 超限后终止状态未落库：session=%s expected_page=%d run=%s；"+
			"规范要求 TERMINATED 且 completion_reason=restart_exceeded（08 §2.9-4 / I-167）",
			row.Status, row.ExpectedPage, run.Status)
	}
	if run.Reason == nil || *run.Reason != "restart_exceeded" {
		t.Fatalf("restart 超限 completion_reason = %v，want restart_exceeded", run.Reason)
	}
}

// TestW3CIntegrationPageLimitExceeded（08 §2.9-4）
//
// 单页页码超过平台 MaxPages：422 UNPROCESSABLE，会话/运行 TERMINATED，
// completion_reason=page_limit，且不 ingest。
func TestW3CIntegrationPageLimitExceeded(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedAuthorization("LUOGU", "device-token-limit", "ACTIVE", time.Now().Add(90*24*time.Hour))
	start := env.createSession("device-token-limit", "LUOGU", "request-limit-1", 20, 100)
	if start.Status != http.StatusCreated {
		t.Fatalf("start status = %d；body=%s", start.Status, start.Body)
	}
	sessionID, sessionToken := w3cSessionID(t, start)

	result := env.submitPage(sessionID, sessionToken, env.pageBody(501, nil, true, nil))
	w3cAssertProblem(t, result, w3cOpPage, http.StatusUnprocessableEntity, string(problem.Unprocessable))
	if got := env.count("SELECT count(*) FROM ojdata.submissions WHERE user_id = $1",
		uuid.MustParse(env.userID)); got != 0 {
		t.Fatalf("超限页被 ingest：submissions = %d", got)
	}
	// 规范要求超限“终止会话并保留断点”（08 §2.9-4）：终止态必须落库。
	// G-34（P3）：硬断言化（实现修复见 internal/oji/app/plugin_sync_page_integration_test.go:130）。
	row, run := env.sessionRow(sessionID), env.runRow(sessionID)
	if row.Status != "TERMINATED" || run.Status != "TERMINATED" {
		t.Fatalf("页超限后终止状态未落库：session=%s expected_page=%d run=%s；"+
			"规范要求 TERMINATED 且 completion_reason=page_limit（08 §2.9-4）",
			row.Status, row.ExpectedPage, run.Status)
	}
	if run.Reason == nil || *run.Reason != "page_limit" {
		t.Fatalf("页超限 completion_reason = %v，want page_limit", run.Reason)
	}
}

// TestW3CIntegrationSessionTTL（08 §2.9-1：30 分钟会话）
//
// 完成后可读；expires_at 过去后 page/status 一律 401（fail-closed），状态行不被改写。
func TestW3CIntegrationSessionTTL(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedAuthorization("LUOGU", "device-token-ttl", "ACTIVE", time.Now().Add(90*24*time.Hour))
	start := env.createSession("device-token-ttl", "LUOGU", "request-ttl-1", 20, 1)
	if start.Status != http.StatusCreated {
		t.Fatalf("start status = %d；body=%s", start.Status, start.Body)
	}
	sessionID, sessionToken := w3cSessionID(t, start)
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	record := syncRecord{ID: "1", Key: "P1", Verdict: "AC", Submitted: base}
	if got := env.submitPage(sessionID, sessionToken, env.pageBody(1, []syncRecord{record}, false, nil)); got.Status != http.StatusOK {
		t.Fatalf("完成页 status = %d；body=%s", got.Status, got.Body)
	}
	if got := env.getStatus(sessionID, sessionToken); got.Status != http.StatusOK {
		t.Fatalf("完成态 GET = %d，want 200", got.Status)
	}

	// TTL 过期：直接改 DB 的 expires_at 模拟时间流逝（服务用系统时钟）。
	env.exec("UPDATE oj.plugin_sync_sessions SET expires_at = now() - interval '1 minute' WHERE id = $1",
		uuid.MustParse(sessionID))
	w3cAssertProblem(t, env.getStatus(sessionID, sessionToken), w3cOpStatus,
		http.StatusUnauthorized, string(problem.Unauthenticated))
	w3cAssertProblem(t, env.submitPage(sessionID, sessionToken, env.pageBody(2, nil, true, nil)), w3cOpPage,
		http.StatusUnauthorized, string(problem.Unauthenticated))
	// 过期读取/上报不得改写终态。
	if row := env.sessionRow(sessionID); row.Status != "DONE" || row.ExpectedPage != 2 {
		t.Fatalf("过期请求改写了 session: %+v", row)
	}
}

// TestW3CIntegrationNoCookieFallback（08 §2.8-5）
//
// 带 Session Cookie 而无 X-Plugin-Token：生成层 400，业务零调用、零落库；
// 带 Cookie + 合法 Header：只认 Header，会话归属 token 的用户。
func TestW3CIntegrationNoCookieFallback(t *testing.T) {
	env := w3cOpen(t, "LUOGU")
	env.seedAuthorization("LUOGU", "device-token-cookie", "ACTIVE", time.Now().Add(90*24*time.Hour))
	body := map[string]any{"platform": "LUOGU", "request_id": "request-cookie-1", "per_page": 20, "remote_count": 1}

	noHeader := env.do(http.MethodPost, "/api/plugin/sync-sessions", body, map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"Cookie":                    "jufe_sid=an-existing-session",
	})
	// 契约把 X-Plugin-Token 声明为 required：缺失是 400，不是 401；关键是不得回落 Cookie 身份。
	w3cAssertProblem(t, noHeader, w3cOpCreate, http.StatusBadRequest, string(problem.InvalidArgument))
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_sessions"); got != 0 {
		t.Fatalf("缺 Header 的请求落库了 %d 个会话（Cookie 回落缺陷）", got)
	}

	withHeader := env.do(http.MethodPost, "/api/plugin/sync-sessions", body, map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Token":            "device-token-cookie",
		"Cookie":                    "jufe_sid=an-existing-session",
	})
	if withHeader.Status != http.StatusCreated {
		t.Fatalf("合法 Header+Cookie status = %d；body=%s", withHeader.Status, withHeader.Body)
	}
	if got := env.count("SELECT count(*) FROM oj.plugin_sync_sessions WHERE user_id = $1",
		uuid.MustParse(env.userID)); got != 1 {
		t.Fatalf("会话 user_id 归属错误：count = %d，want 1（token 用户）", got)
	}
}
