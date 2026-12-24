package http_test

// W3 独立测试（第二段）· 插件同步公开接口的 HTTP 契约（public.yaml 的 3 个
// sync-session operation；《数据从哪里来》）。PR 档：fake 用例 + 生成严格层，无 DSN。
//
// 这些用例锁定“线上会看到的 HTTP 事实”：状态码、Location、Header->用例参数、
// problem+json 封闭码词表；状态机本身由 test/oji 的 integration 用例覆盖。
//
// 边界说明（见交付的 defect 清单）：
//   · 契约把 X-Plugin-Token / X-Plugin-Session-Token 声明为 required，生成层在进入
//     OJI 前就会拒绝“缺失/空值”，因此 《数据从哪里来》 的 401 fail-closed 只能由
//     “非空但无效”的凭据触发；缺失/空值走 400 INVALID_ARGUMENT。
//   · cmd/server 当前用 publicapi.Handler()（未传 StdHTTPServerOptions），Header 绑定
//     错误会输出 text/plain；本夹具按契约安装 httpapi.RequestErrorEncoder，锁定
//     problem+json 边界，组合根修复后行为一致。

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

const (
	w3cSessionID   = "01a254d2-e24a-7ab7-8694-6ba00f83b95e"
	w3cDeviceToken = "device-token-0001"
)

func w3cCreateBody() map[string]any {
	return map[string]any{
		"platform": "LUOGU", "request_id": "request-0001", "per_page": 20, "remote_count": 3,
	}
}

func w3cSyncHeaders(token string) map[string]string {
	return map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Token":            token,
	}
}

// TestW3CCreateSessionHTTP201AndReplay200（public.yaml postPluginSyncSession）
//
// 新建必须 201 + Location: /api/plugin/sync-sessions/{id}；同 request_id 重放必须
// 200 且不重复建会话。把 Created 分支写反、丢 Location、或把重放也回 201 都会红。
func TestW3CCreateSessionHTTP201AndReplay200(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)

	newResult := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		w3cSyncHeaders("device-token-plain"))
	if newResult.Status != http.StatusCreated {
		t.Fatalf("新建 status = %d，want 201；body=%s", newResult.Status, newResult.Body)
	}
	assertJSONContract(t, newResult, opCreateSession)
	if location := newResult.Header.Get("Location"); location != "/api/plugin/sync-sessions/"+w3cSessionID {
		t.Fatalf("Location = %q，want /api/plugin/sync-sessions/%s", location, w3cSessionID)
	}
	body := decodeObject(t, newResult)
	if body["session_id"] != w3cSessionID || body["session_token"] != w3cDeviceToken {
		t.Fatalf("body = %v，want session_id/token 回显", body)
	}
	if delay, ok := body["page_delay_seconds"].(float64); !ok || delay < 1 {
		t.Fatalf("page_delay_seconds = %v，want >=1（旧脚本据此节流，《数据从哪里来》）", body["page_delay_seconds"])
	}
	limits, ok := body["limits"].(map[string]any)
	if !ok || limits["per_page"] != float64(20) || limits["max_pages"] != float64(500) || limits["max_records"] != float64(10000) {
		t.Fatalf("limits = %v，want LUOGU 20/500/10000（《数据从哪里来》）", body["limits"])
	}
	if len(fake.createCalls) != 1 {
		t.Fatalf("Create 调用次数 = %d，want 1", len(fake.createCalls))
	}
	if call := fake.createCalls[0]; call.Token != "device-token-plain" || call.Platform != "LUOGU" ||
		call.RequestID != "request-0001" || call.PerPage != 20 || call.RemoteCount != 3 {
		t.Fatalf("Create 入参 = %+v，want Header/body 原样映射", call)
	}

	// 同 request_id 重放：200，无 Location，token 轮换。
	fake.createGrant = sessionGrant(false, w3cSessionID, "rotated-token-0002")
	replay := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		w3cSyncHeaders("device-token-plain"))
	if replay.Status != http.StatusOK {
		t.Fatalf("重放 status = %d，want 200；body=%s", replay.Status, replay.Body)
	}
	assertJSONContract(t, replay, opCreateSession)
	if location := replay.Header.Get("Location"); location != "" {
		t.Fatalf("重放不应返回 Location，got %q", location)
	}
	if got := decodeObject(t, replay)["session_token"]; got != "rotated-token-0002" {
		t.Fatalf("重放 token = %v，want 轮换后的 rotated-token-0002", got)
	}
}

// TestW3CReplayTerminalStatusAndEmptyTokenOnTheWire（public.yaml PluginSyncSession）
//
// 终态重放返回 200：status 映射真实终态（DONE/TERMINATED），session_token 为空串且不带
// Location；契约 schema 必须接受该响应（status 为必填枚举）。
func TestW3CReplayTerminalStatusAndEmptyTokenOnTheWire(t *testing.T) {
	for _, status := range []string{"DONE", "TERMINATED"} {
		t.Run(status, func(t *testing.T) {
			grant := sessionGrant(false, w3cSessionID, "")
			grant.Session.Status = status
			fake := &fakeSyncUseCase{createGrant: grant}
			server := newHTTPHarness(t, fake)
			result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
				w3cSyncHeaders("device-token-plain"))
			if result.Status != http.StatusOK {
				t.Fatalf("terminal replay status = %d，want 200；body=%s", result.Status, result.Body)
			}
			assertJSONContract(t, result, opCreateSession)
			body := decodeObject(t, result)
			if body["status"] != status {
				t.Fatalf("status = %v，want %s", body["status"], status)
			}
			if token, ok := body["session_token"].(string); !ok || token != "" {
				t.Fatalf("terminal replay session_token = %v，want empty string（不泄露有效 token）", body["session_token"])
			}
			if location := result.Header.Get("Location"); location != "" {
				t.Fatalf("terminal replay must not carry Location，got %q", location)
			}
		})
	}
}

// TestW3CCreateSessionAcceptsAtCoderPlatform covers 契约 PluginPlatform 增加 ATCODER 后
// 公开创建接口可提交 AtCoder（并原样传给用例）。
func TestW3CCreateSessionAcceptsAtCoderPlatform(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)
	body := map[string]any{"platform": "ATCODER", "request_id": "request-atcoder-0001", "per_page": 100, "remote_count": 3}
	result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", body, w3cSyncHeaders("device-token-plain"))
	if result.Status != http.StatusCreated {
		t.Fatalf("atcoder create status = %d，want 201；body=%s", result.Status, result.Body)
	}
	assertJSONContract(t, result, opCreateSession)
	if len(fake.createCalls) != 1 || fake.createCalls[0].Platform != "ATCODER" || fake.createCalls[0].PerPage != 100 {
		t.Fatalf("create input = %+v，want ATCODER/per_page=100", fake.createCalls)
	}
}

// TestW3CNoCookieFallback（《数据从哪里来》：/api/plugin/* 不读 Cookie）
//
// 带合法 Session Cookie、但不带插件 Header 时绝不能回落到 Cookie 身份：
//
//	· 缺 required Header → 生成层 400 INVALID_ARGUMENT，业务零调用；
//	· Header 存在但为空 → 生成层同样拒绝（required 绑定），业务零调用；
//	· 同时带 Cookie 与合法 Header → 只认 Header。
//
// 任何“Cookie 当插件凭据”的改动都会让缺 token 的请求变成 2xx，此例必红。
func TestW3CNoCookieFallback(t *testing.T) {
	fake := &fakeSyncUseCase{createErr: app.ErrPluginSyncAuthorizationInvalid}
	server := newHTTPHarness(t, fake)
	cookie := "jufe_sid=valid-looking-session"

	// 1) Cookie + 无 token Header：生成层按 required 拒绝，业务不执行。
	noHeader := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		map[string]string{"X-Plugin-Protocol-Version": "1", "Cookie": cookie})
	if noHeader.Status == http.StatusCreated || noHeader.Status == http.StatusOK {
		t.Fatalf("带 Cookie 无插件 Header 被接受（status=%d）；插件公开接口不得读 Cookie", noHeader.Status)
	}
	assertProblem(t, noHeader, opCreateSession, http.StatusBadRequest, string(problem.InvalidArgument))
	if len(fake.createCalls) != 0 {
		t.Fatalf("缺 Header 的请求进了业务层 %d 次", len(fake.createCalls))
	}

	// 2) 空 token Header 同样被 required 绑定拒绝。
	emptyHeader := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": "", "Cookie": cookie})
	assertProblem(t, emptyHeader, opCreateSession, http.StatusBadRequest, string(problem.InvalidArgument))
	if len(fake.createCalls) != 0 {
		t.Fatalf("空 Header 的请求进了业务层 %d 次", len(fake.createCalls))
	}

	// 3) Cookie 与合法 Header 同时存在：只认 Header。
	fake.createErr = nil
	fake.createGrant = sessionGrant(true, w3cSessionID, w3cDeviceToken)
	withCookie := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		map[string]string{
			"X-Plugin-Protocol-Version": "1",
			"X-Plugin-Token":            "header-token-wins",
			"Cookie":                    "jufe_sid=other-user-session",
		})
	if withCookie.Status != http.StatusCreated {
		t.Fatalf("合法 Header+Cookie status = %d，want 201；body=%s", withCookie.Status, withCookie.Body)
	}
	if got := fake.createCalls[0].Token; got != "header-token-wins" {
		t.Fatalf("业务取到的 token = %q，want Header 的 header-token-wins（不能读 Cookie）", got)
	}
}

// TestW3CPageAndStatusHeaderWiring（public.yaml postPluginSyncSessionPage / getPluginSyncSession）
//
// 页/状态的凭证只来自 X-Plugin-Session-Token，session id 来自路径；缺 Header 时
// 生成层 400（业务不执行），非空但无效的 token 交给业务 fail-closed 401。
func TestW3CPageAndStatusHeaderWiring(t *testing.T) {
	checkpoint := "cp-1"
	fake := &fakeSyncUseCase{submitResult: app.PluginSyncPageResult{
		Page: 1, Accepted: 2, NextExpectedPage: 2, Checkpoint: &checkpoint,
	}}
	server := newHTTPHarness(t, fake)
	body := map[string]any{
		"page": 1,
		"records": []map[string]any{
			{"external_submit_id": "1001", "problem_key": "P1001", "verdict": "AC",
				"submitted_at": "2026-12-08T10:00:00Z"},
			{"external_submit_id": "1002", "problem_key": "P1002", "verdict": "WA",
				"submitted_at": "2026-12-08T10:01:00Z"},
		},
		"digest": strings.Repeat("a", 64), "has_next": true, "checkpoint": checkpoint,
	}
	pagePath := "/api/plugin/sync-sessions/" + w3cSessionID + "/pages"
	headers := map[string]string{
		"X-Plugin-Protocol-Version": "1",
		"X-Plugin-Session-Token":    "session-token-0001",
	}

	pageResult := request(t, server, http.MethodPost, pagePath, body, headers)
	if pageResult.Status != http.StatusOK {
		t.Fatalf("页上报 status = %d，want 200；body=%s", pageResult.Status, pageResult.Body)
	}
	assertJSONContract(t, pageResult, opSubmitPage)
	pageBody := decodeObject(t, pageResult)
	if pageBody["duplicated"] != false || pageBody["accepted"] != float64(2) || pageBody["next_expected_page"] != float64(2) {
		t.Fatalf("页回执 = %v，want accepted=2 duplicated=false next=2", pageBody)
	}
	if len(fake.submitCalls) != 1 {
		t.Fatalf("SubmitPage 调用次数 = %d，want 1", len(fake.submitCalls))
	}
	call := fake.submitCalls[0]
	if call.SessionID != w3cSessionID || call.Token != "session-token-0001" || call.Page != 1 ||
		len(call.Records) != 2 || call.Digest != strings.Repeat("a", 64) || !call.HasNext ||
		call.Checkpoint == nil || *call.Checkpoint != checkpoint {
		t.Fatalf("SubmitPage 入参 = %+v，want 路径/Header/body 原样映射", call)
	}
	if call.Records[0].ExternalSubmitID != "1001" || call.Records[0].Verdict != "AC" ||
		!call.Records[0].SubmittedAt.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("record 映射 = %+v", call.Records[0])
	}

	// 缺 session token Header → 400，业务不执行。
	missing := request(t, server, http.MethodPost, pagePath, body,
		map[string]string{"X-Plugin-Protocol-Version": "1"})
	assertProblem(t, missing, opSubmitPage, http.StatusBadRequest, string(problem.InvalidArgument))
	if len(fake.submitCalls) != 1 {
		t.Fatalf("缺 session token Header 仍进了业务层")
	}

	// 非空但无效的 session token → 业务 401（fail-closed）。
	fake.submitErr = app.ErrPluginSyncSessionInvalid
	invalid := request(t, server, http.MethodPost, pagePath, body,
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Session-Token": "not-a-real-token"})
	assertProblem(t, invalid, opSubmitPage, http.StatusUnauthorized, string(problem.Unauthenticated))
	if got := fake.submitCalls[1].Token; got != "not-a-real-token" {
		t.Fatalf("无效 session token 映射 = %q", got)
	}

	// GET 状态：路径 id + Header token 映射，完成态可读。
	fake.statusResult = app.PluginSyncStatus{
		SessionID: w3cSessionID, Platform: "LUOGU", Status: "DONE",
		PagesReceived: 1, RecordsReceived: 2, ExpectedPage: 2, Completed: true,
		ExpiresAt: time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC),
	}
	statusResult := request(t, server, http.MethodGet, "/api/plugin/sync-sessions/"+w3cSessionID, nil, headers)
	if statusResult.Status != http.StatusOK {
		t.Fatalf("GET status = %d，want 200；body=%s", statusResult.Status, statusResult.Body)
	}
	assertJSONContract(t, statusResult, opGetSession)
	if got := decodeObject(t, statusResult); got["completed"] != true || got["status"] != "DONE" || got["pages_received"] != float64(1) {
		t.Fatalf("status body = %v，want DONE/completed/1", got)
	}
	if len(fake.statusCalls) != 1 || fake.statusCalls[0] != (fakeStatusCall{SessionID: w3cSessionID, Token: "session-token-0001"}) {
		t.Fatalf("GetStatus 入参 = %+v", fake.statusCalls)
	}
}

// TestW3CErrorVocabularyOnTheWire（《数据从哪里来》；W3d 错误码收敛）
//
// 域内 409/422 类错误经公开接口必须收敛为契约码 FAILED_PRECONDITION/UNPROCESSABLE，
// 不得把 SYNC_* 暴露给生成客户端；401/404/500 仍走共享编码器。
func TestW3CErrorVocabularyOnTheWire(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		status   int
		wantCode problem.Code
	}{
		{"busy", app.ErrPluginSyncSessionBusy, http.StatusConflict, problem.FailedPrecondition},
		{"restart exceeded", app.ErrPluginSyncRestartExceeded, http.StatusConflict, problem.FailedPrecondition},
		{"state conflict", app.ErrPluginSyncStateConflict, http.StatusConflict, problem.FailedPrecondition},
		{"limit exceeded", app.ErrPluginSyncLimitExceeded, http.StatusUnprocessableEntity, problem.Unprocessable},
		{"page order", app.ErrPluginSyncPageOrder, http.StatusUnprocessableEntity, problem.Unprocessable},
		{"page invalid", app.ErrPluginSyncPageInvalid, http.StatusUnprocessableEntity, problem.Unprocessable},
		{"digest mismatch", app.ErrPluginSyncDigestMismatch, http.StatusUnprocessableEntity, problem.Unprocessable},
		{"account conflict", app.ErrPluginSyncAccountConflict, http.StatusUnprocessableEntity, problem.Unprocessable},
		{"auth invalid", app.ErrPluginSyncAuthorizationInvalid, http.StatusUnauthorized, problem.Unauthenticated},
		{"session not found", app.ErrPluginSyncSessionNotFound, http.StatusNotFound, problem.NotFound},
		{"unknown failure", errors.New("db down"), http.StatusInternalServerError, problem.Internal},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeSyncUseCase{createErr: tc.err}
			server := newHTTPHarness(t, fake)
			result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
				w3cSyncHeaders("device-token-plain"))
			assertProblem(t, result, opCreateSession, tc.status, string(tc.wantCode))
			wantDomainCodeLeak(t, result)
		})
	}
}

// TestW3CCreateSessionPassesOptionalAccount：body 里的可选 account 原样进用例，
// 旧插件不带该字段时仍是空串（不新增必填项、不改变响应形状）。
func TestW3CCreateSessionPassesOptionalAccount(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)
	body := w3cCreateBody()
	body["account"] = "123456"
	result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", body, w3cSyncHeaders("device-token-plain"))
	if result.Status != http.StatusCreated {
		t.Fatalf("account create status = %d, want 201; body=%s", result.Status, result.Body)
	}
	assertJSONContract(t, result, opCreateSession)
	if len(fake.createCalls) != 1 || fake.createCalls[0].Account != "123456" {
		t.Fatalf("Create 入参 account = %+v, want 123456", fake.createCalls)
	}
	legacy := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		w3cSyncHeaders("device-token-plain"))
	if legacy.Status != http.StatusCreated {
		t.Fatalf("legacy create status = %d, want 201; body=%s", legacy.Status, legacy.Body)
	}
	if len(fake.createCalls) != 2 || fake.createCalls[1].Account != "" {
		t.Fatalf("legacy Create 入参 account = %+v, want empty", fake.createCalls)
	}
}
