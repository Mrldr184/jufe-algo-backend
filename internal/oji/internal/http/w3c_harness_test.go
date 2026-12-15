package http_test

// W3 独立测试（第二段）· OJI 公共插件接口的 HTTP 组装夹具。
//
// 这里只组装“生成契约严格层 + OJI 真实 Handler”，不复制 cmd/server 的完整组合根：
//   · 公共接口的 3 个 sync-session operation 走真实 ojihttp.PluginSyncHandler；
//   · 其余 8 个公共 operation（IAM 6 + claim/token 2）在本夹具里是显式 stub，
//     被调用即失败——本目录的用例只打 /api/plugin/sync-sessions*。
//   · 错误编码使用生产同款 httpapi.RequestErrorEncoder/ErrorEncoder，problem+json
//     与 code 词表因此与线上一致。
//
// 协议版本闸门 pluginProtocolGate 在 cmd/server（package main，不可 import，且
// W4 期间 cmd/server 编不过）；本夹具不含闸门，HTTP 级 426 列入未覆盖项，
// 闸门依赖的纯谓词由 TestW3CProtocolVersionGatePredicate 锁定。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/oji/app"
	ojidomain "jufe-algo/internal/oji/internal/domain"
	ojihttp "jufe-algo/internal/oji/internal/http"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/test/contractkit"
)

const (
	opCreateSession = "postPluginSyncSession"
	opSubmitPage    = "postPluginSyncSessionPage"
	opGetSession    = "getPluginSyncSession"
)

// contractDocument 只加载一次 OpenAPI（root.yaml 合并 public/private/components）。
var (
	contractOnce sync.Once
	contractDoc  *openapi3.T
	contractErr  error
)

func loadContract(t *testing.T) *openapi3.T {
	t.Helper()
	contractOnce.Do(func() { contractDoc, contractErr = contractkit.LoadSpec() })
	if contractErr != nil {
		t.Fatalf("加载 OpenAPI 契约失败: %v", contractErr)
	}
	return contractDoc
}

// fakeSyncUseCase 是 app 层用例的替身：记录 Handler 传入的凭证/参数，返回预设结果。
type fakeSyncUseCase struct {
	mu sync.Mutex

	createCalls []app.CreatePluginSyncSessionInput
	submitCalls []app.SubmitPluginSyncPageInput
	statusCalls []fakeStatusCall

	createGrant  app.PluginSyncSessionGrant
	createErr    error
	submitResult app.PluginSyncPageResult
	submitErr    error
	statusResult app.PluginSyncStatus
	statusErr    error
}

type fakeStatusCall struct{ SessionID, Token string }

func (f *fakeSyncUseCase) Create(_ context.Context, in app.CreatePluginSyncSessionInput) (app.PluginSyncSessionGrant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls = append(f.createCalls, in)
	return f.createGrant, f.createErr
}

func (f *fakeSyncUseCase) SubmitPage(_ context.Context, in app.SubmitPluginSyncPageInput) (app.PluginSyncPageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.submitCalls = append(f.submitCalls, in)
	return f.submitResult, f.submitErr
}

func (f *fakeSyncUseCase) GetStatus(_ context.Context, sessionID, token string) (app.PluginSyncStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCalls = append(f.statusCalls, fakeStatusCall{SessionID: sessionID, Token: token})
	return f.statusResult, f.statusErr
}

// testPublicSurface 实现 StrictServerInterface：5 个插件 operation 由真实 handler 提供，
// 其余 8 个公共 operation 在夹具里一律失败（本目录不会调用它们）。
type testPublicSurface struct {
	*ojihttp.PluginSyncHandler
}

func (testPublicSurface) PostPluginClaim(context.Context, publicapi.PostPluginClaimRequestObject) (publicapi.PostPluginClaimResponseObject, error) {
	return nil, errors.New("test harness: postPluginClaim 不在本组用例范围")
}

func (testPublicSurface) PostPluginToken(context.Context, publicapi.PostPluginTokenRequestObject) (publicapi.PostPluginTokenResponseObject, error) {
	return nil, errors.New("test harness: postPluginToken 不在本组用例范围")
}

func (testPublicSurface) PostAuthClaimRegistration(context.Context, publicapi.PostAuthClaimRegistrationRequestObject) (publicapi.PostAuthClaimRegistrationResponseObject, error) {
	return nil, errors.New("test harness: postAuthClaimRegistration 不在本组用例范围")
}

func (testPublicSurface) PatchAuthPassword(context.Context, publicapi.PatchAuthPasswordRequestObject) (publicapi.PatchAuthPasswordResponseObject, error) {
	return nil, errors.New("test harness: patchAuthPassword 不在本组用例范围")
}

func (testPublicSurface) DeleteAuthSession(context.Context, publicapi.DeleteAuthSessionRequestObject) (publicapi.DeleteAuthSessionResponseObject, error) {
	return nil, errors.New("test harness: deleteAuthSession 不在本组用例范围")
}

func (testPublicSurface) GetAuthSession(context.Context, publicapi.GetAuthSessionRequestObject) (publicapi.GetAuthSessionResponseObject, error) {
	return nil, errors.New("test harness: getAuthSession 不在本组用例范围")
}

func (testPublicSurface) PostAuthSession(context.Context, publicapi.PostAuthSessionRequestObject) (publicapi.PostAuthSessionResponseObject, error) {
	return nil, errors.New("test harness: postAuthSession 不在本组用例范围")
}

func (testPublicSurface) PostAuthTeacherRegistration(context.Context, publicapi.PostAuthTeacherRegistrationRequestObject) (publicapi.PostAuthTeacherRegistrationResponseObject, error) {
	return nil, errors.New("test harness: postAuthTeacherRegistration 不在本组用例范围")
}

// newHTTPHarness 装配“生成严格层 + 真实 Handler + 生产错误编码器”。
func newHTTPHarness(t *testing.T, useCase ojihttp.PluginSyncUseCase) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := ojihttp.NewPluginSyncHandler(useCase)
	strict := publicapi.NewStrictHandlerWithOptions(
		testPublicSurface{PluginSyncHandler: handler}, nil,
		publicapi.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
			ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
		},
	)
	// 用 HandlerWithOptions 安装生产同款请求错误编码器。注意：cmd/server 当前用
	// publicapi.Handler(strict)（StdHTTPServerOptions 为空），Header/路径参数绑定失败
	// 会落到生成器默认的 text/plain 400；那是组合根缺陷（见交付的 defect 清单），
	// 本夹具按契约（problem+json）锁定边界，修复后即改为同一行为。
	server := httptest.NewServer(publicapi.HandlerWithOptions(strict, publicapi.StdHTTPServerOptions{
		ErrorHandlerFunc: httpapi.RequestErrorEncoder(),
	}))
	t.Cleanup(server.Close)
	return server
}

// httpResult 是一次真实 HTTP 往返的结果。
type httpResult struct {
	Status int
	Header http.Header
	Body   []byte
}

// request 发一次请求；headers 里的空字符串会被真实发送（用于“Header 存在但为空”）。
func request(t *testing.T, server *httptest.Server, method, path string, body any, headers map[string]string) httpResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, server.URL+path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return httpResult{Status: resp.StatusCode, Header: resp.Header, Body: raw}
}

// assertProblem 断言 problem+json 的形状（契约 kit）与业务码。
func assertProblem(t *testing.T, result httpResult, operationID string, wantStatus int, wantCode string) {
	t.Helper()
	if result.Status != wantStatus {
		t.Fatalf("%s status = %d，want %d；body=%s", operationID, result.Status, wantStatus, result.Body)
	}
	contractkit.AssertProblem(t, loadContract(t), operationID, result.Status, result.Header, result.Body, wantCode)
}

// assertJSONContract 断言成功响应体符合契约 schema。
func assertJSONContract(t *testing.T, result httpResult, operationID string) {
	t.Helper()
	contractkit.AssertResponse(t, loadContract(t), operationID, result.Status, result.Header, result.Body)
}

// decodeObject 把响应体解成 map，供字段级断言。
func decodeObject(t *testing.T, result httpResult) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(result.Body, &object); err != nil {
		t.Fatalf("decode body: %v (%s)", err, result.Body)
	}
	return object
}

// sessionGrant 造一个契约合法的 session grant。
func sessionGrant(created bool, sessionID, token string) app.PluginSyncSessionGrant {
	return app.PluginSyncSessionGrant{
		Session: app.PluginSyncSession{
			ID: sessionID, Platform: "LUOGU", Status: "ACTIVE", ExpectedPage: 1,
			ExpiresAt: time.Date(2026, 12, 9, 12, 30, 0, 0, time.UTC),
		},
		Token: token, Created: created,
		Limits:           limitsForLuogu(),
		PageDelaySeconds: 1,
	}
}

func limitsForLuogu() ojidomain.SyncLimits {
	return ojidomain.SyncLimits{PerPage: 20, MaxPages: 500, MaxRecords: 10000}
}

// wantDomainCodeLeak 给出公开响应的封闭码词表（契约 ErrorCode），域内 SYNC_* 码
// 不允许出现在 Problem.code 里（《数据从哪里来》；W3d 错误码收敛）。
func wantDomainCodeLeak(t *testing.T, result httpResult) {
	t.Helper()
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(result.Body, &payload); err != nil {
		t.Fatalf("decode problem: %v (%s)", err, result.Body)
	}
	if len(payload.Code) >= 5 && payload.Code[:5] == "SYNC_" {
		t.Fatalf("响应泄露域内码 %q；公开接口只能回契约 ErrorCode 词表", payload.Code)
	}
}
