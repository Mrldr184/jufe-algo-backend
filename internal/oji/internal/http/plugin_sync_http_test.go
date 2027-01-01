package http_test

// 插件同步公开接口的 HTTP 契约（public.yaml 的 3 个 sync-session operation）：
// 状态码、Location、Header->用例参数、problem+json 封闭码词表。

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
	return map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": token}
}

func TestW3CCreateSessionHTTP201AndReplay200(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)
	newResult := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		w3cSyncHeaders("device-token-plain"))
	if newResult.Status != http.StatusCreated {
		t.Fatalf("新建 status = %d, want 201; body=%s", newResult.Status, newResult.Body)
	}
	assertJSONContract(t, newResult, opCreateSession)
	if location := newResult.Header.Get("Location"); location != "/api/plugin/sync-sessions/"+w3cSessionID {
		t.Fatalf("Location = %q, want /api/plugin/sync-sessions/%s", location, w3cSessionID)
	}
	body := decodeObject(t, newResult)
	if body["session_id"] != w3cSessionID || body["session_token"] != w3cDeviceToken {
		t.Fatalf("body = %v, want session_id/token echoed", body)
	}
	if delay, ok := body["page_delay_seconds"].(float64); !ok || delay < 1 {
		t.Fatalf("page_delay_seconds = %v, want >=1", body["page_delay_seconds"])
	}
	if limits, ok := body["limits"].(map[string]any); !ok || limits["per_page"] != float64(20) ||
		limits["max_pages"] != float64(500) || limits["max_records"] != float64(10000) {
		t.Fatalf("limits = %v, want LUOGU 20/500/10000", body["limits"])
	}
	if len(fake.createCalls) != 1 {
		t.Fatalf("Create 调用次数 = %d, want 1", len(fake.createCalls))
	}
	if call := fake.createCalls[0]; call.Token != "device-token-plain" || call.Platform != "LUOGU" ||
		call.RequestID != "request-0001" || call.PerPage != 20 || call.RemoteCount != 3 {
		t.Fatalf("Create 入参 = %+v, want Header/body mapped", call)
	}

	fake.createGrant = sessionGrant(false, w3cSessionID, "rotated-token-0002")
	replay := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
		w3cSyncHeaders("device-token-plain"))
	if replay.Status != http.StatusOK {
		t.Fatalf("重放 status = %d, want 200; body=%s", replay.Status, replay.Body)
	}
	assertJSONContract(t, replay, opCreateSession)
	if location := replay.Header.Get("Location"); location != "" {
		t.Fatalf("重放不应返回 Location, got %q", location)
	}
	if got := decodeObject(t, replay)["session_token"]; got != "rotated-token-0002" {
		t.Fatalf("重放 token = %v, want rotated-token-0002", got)
	}
}

func TestW3CReplayTerminalStatusAndEmptyTokenOnTheWire(t *testing.T) {
	for _, status := range []string{"DONE", "TERMINATED"} {
		t.Run(status, func(t *testing.T) {
			grant := sessionGrant(false, w3cSessionID, "")
			grant.Session.Status = status
			server := newHTTPHarness(t, &fakeSyncUseCase{createGrant: grant})
			result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
				w3cSyncHeaders("device-token-plain"))
			if result.Status != http.StatusOK {
				t.Fatalf("terminal replay status = %d, want 200; body=%s", result.Status, result.Body)
			}
			assertJSONContract(t, result, opCreateSession)
			body := decodeObject(t, result)
			if body["status"] != status || result.Header.Get("Location") != "" {
				t.Fatalf("terminal replay status/location = %v/%q, want %s/empty", body["status"], result.Header.Get("Location"), status)
			}
			if token, ok := body["session_token"].(string); !ok || token != "" {
				t.Fatalf("terminal replay session_token = %v, want empty string", body["session_token"])
			}
		})
	}
}

func TestW3CCreateSessionAcceptsAtCoderPlatform(t *testing.T) {
	fake := &fakeSyncUseCase{createGrant: sessionGrant(true, w3cSessionID, w3cDeviceToken)}
	server := newHTTPHarness(t, fake)
	body := map[string]any{"platform": "ATCODER", "request_id": "request-atcoder-0001", "per_page": 100, "remote_count": 3}
	result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", body, w3cSyncHeaders("device-token-plain"))
	if result.Status != http.StatusCreated {
		t.Fatalf("atcoder create status = %d, want 201; body=%s", result.Status, result.Body)
	}
	assertJSONContract(t, result, opCreateSession)
	if len(fake.createCalls) != 1 || fake.createCalls[0].Platform != "ATCODER" || fake.createCalls[0].PerPage != 100 {
		t.Fatalf("create input = %+v, want ATCODER/per_page=100", fake.createCalls)
	}
}

func TestW3CNoCookieFallback(t *testing.T) {
	fake := &fakeSyncUseCase{createErr: app.ErrPluginSyncAuthorizationInvalid}
	server := newHTTPHarness(t, fake)
	cookie := "jufe_sid=valid-looking-session"
	for _, headers := range []map[string]string{
		{"X-Plugin-Protocol-Version": "1", "Cookie": cookie},
		{"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": "", "Cookie": cookie},
	} {
		result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(), headers)
		assertProblem(t, result, opCreateSession, http.StatusBadRequest, string(problem.InvalidArgument))
		if len(fake.createCalls) != 0 {
			t.Fatalf("缺/空 Header 的请求进了业务层 %d 次", len(fake.createCalls))
		}
	}
	fake.createErr, fake.createGrant = nil, sessionGrant(true, w3cSessionID, w3cDeviceToken)
	withCookie := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(), map[string]string{
		"X-Plugin-Protocol-Version": "1", "X-Plugin-Token": "header-token-wins", "Cookie": "jufe_sid=other-user-session",
	})
	if withCookie.Status != http.StatusCreated || fake.createCalls[0].Token != "header-token-wins" {
		t.Fatalf("Header+Cookie status=%d token=%q, want 201/header-token-wins", withCookie.Status, fake.createCalls[0].Token)
	}
}

func TestW3CPageAndStatusHeaderWiring(t *testing.T) {
	checkpoint := "cp-1"
	fake := &fakeSyncUseCase{submitResult: app.PluginSyncPageResult{
		Page: 1, Accepted: 2, NextExpectedPage: 2, Checkpoint: &checkpoint,
	}}
	server := newHTTPHarness(t, fake)
	body := map[string]any{
		"page": 1,
		"records": []map[string]any{
			{"external_submit_id": "1001", "problem_key": "P1001", "verdict": "AC", "submitted_at": "2026-12-08T10:00:00Z"},
			{"external_submit_id": "1002", "problem_key": "P1002", "verdict": "WA", "submitted_at": "2026-12-08T10:01:00Z"},
		},
		"digest": strings.Repeat("a", 64), "has_next": true, "checkpoint": checkpoint,
	}
	pagePath := "/api/plugin/sync-sessions/" + w3cSessionID + "/pages"
	headers := map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Session-Token": "session-token-0001"}
	pageResult := request(t, server, http.MethodPost, pagePath, body, headers)
	if pageResult.Status != http.StatusOK {
		t.Fatalf("页上报 status = %d, want 200; body=%s", pageResult.Status, pageResult.Body)
	}
	assertJSONContract(t, pageResult, opSubmitPage)
	if pageBody := decodeObject(t, pageResult); pageBody["duplicated"] != false ||
		pageBody["accepted"] != float64(2) || pageBody["next_expected_page"] != float64(2) {
		t.Fatalf("页回执 = %v, want accepted=2 duplicated=false next=2", pageBody)
	}
	if len(fake.submitCalls) != 1 {
		t.Fatalf("SubmitPage 调用次数 = %d, want 1", len(fake.submitCalls))
	}
	call := fake.submitCalls[0]
	if call.SessionID != w3cSessionID || call.Token != "session-token-0001" || call.Page != 1 ||
		len(call.Records) != 2 || call.Digest != strings.Repeat("a", 64) || !call.HasNext ||
		call.Checkpoint == nil || *call.Checkpoint != checkpoint ||
		call.Records[0].ExternalSubmitID != "1001" || call.Records[0].Verdict != "AC" ||
		!call.Records[0].SubmittedAt.Equal(time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("SubmitPage 入参 = %+v, want path/Header/body mapped", call)
	}

	missing := request(t, server, http.MethodPost, pagePath, body, map[string]string{"X-Plugin-Protocol-Version": "1"})
	assertProblem(t, missing, opSubmitPage, http.StatusBadRequest, string(problem.InvalidArgument))
	if len(fake.submitCalls) != 1 {
		t.Fatal("缺 session token Header 仍进了业务层")
	}
	fake.submitErr = app.ErrPluginSyncSessionInvalid
	invalid := request(t, server, http.MethodPost, pagePath, body,
		map[string]string{"X-Plugin-Protocol-Version": "1", "X-Plugin-Session-Token": "not-a-real-token"})
	assertProblem(t, invalid, opSubmitPage, http.StatusUnauthorized, string(problem.Unauthenticated))
	if got := fake.submitCalls[1].Token; got != "not-a-real-token" {
		t.Fatalf("无效 session token 映射 = %q", got)
	}

	fake.statusResult = app.PluginSyncStatus{
		SessionID: w3cSessionID, Platform: "LUOGU", Status: "DONE",
		PagesReceived: 1, RecordsReceived: 2, ExpectedPage: 2, Completed: true,
		ExpiresAt: time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC),
	}
	statusResult := request(t, server, http.MethodGet, "/api/plugin/sync-sessions/"+w3cSessionID, nil, headers)
	if statusResult.Status != http.StatusOK {
		t.Fatalf("GET status = %d, want 200; body=%s", statusResult.Status, statusResult.Body)
	}
	assertJSONContract(t, statusResult, opGetSession)
	if got := decodeObject(t, statusResult); got["completed"] != true || got["status"] != "DONE" || got["pages_received"] != float64(1) {
		t.Fatalf("status body = %v, want DONE/completed/1", got)
	}
	if len(fake.statusCalls) != 1 || fake.statusCalls[0] != (fakeStatusCall{SessionID: w3cSessionID, Token: "session-token-0001"}) {
		t.Fatalf("GetStatus 入参 = %+v", fake.statusCalls)
	}
}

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
		t.Run(tc.name, func(t *testing.T) {
			server := newHTTPHarness(t, &fakeSyncUseCase{createErr: tc.err})
			result := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(),
				w3cSyncHeaders("device-token-plain"))
			assertProblem(t, result, opCreateSession, tc.status, string(tc.wantCode))
			wantDomainCodeLeak(t, result)
		})
	}
}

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
	legacy := request(t, server, http.MethodPost, "/api/plugin/sync-sessions", w3cCreateBody(), w3cSyncHeaders("device-token-plain"))
	if legacy.Status != http.StatusCreated || len(fake.createCalls) != 2 ||
		fake.createCalls[0].Account != "123456" || fake.createCalls[1].Account != "" {
		t.Fatalf("legacy status=%d calls=%+v, want 201 and account 123456/empty", legacy.Status, fake.createCalls)
	}
}
