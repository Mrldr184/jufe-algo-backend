package http_test

// OJI 公共插件接口的 HTTP 组装夹具：生成契约严格层 + 真实 ojihttp.PluginSyncHandler，
// 错误编码使用生产同款 httpapi.RequestErrorEncoder/ErrorEncoder。

import (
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
	"jufe-algo/test/testutil"
)

const (
	opCreateSession = "postPluginSyncSession"
	opSubmitPage    = "postPluginSyncSessionPage"
	opGetSession    = "getPluginSyncSession"
)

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
	server := httptest.NewServer(publicapi.HandlerWithOptions(strict, publicapi.StdHTTPServerOptions{
		ErrorHandlerFunc: httpapi.RequestErrorEncoder(),
	}))
	t.Cleanup(server.Close)
	return server
}

type httpResult = testutil.Response

func request(t *testing.T, server *httptest.Server, method, path string, body any, headers map[string]string) httpResult {
	t.Helper()
	return testutil.DoJSON(t, server.Client(), method, server.URL+path, body, func(req *http.Request) {
		for key, value := range headers {
			req.Header.Set(key, value)
		}
	})
}

func assertProblem(t *testing.T, result httpResult, operationID string, wantStatus int, wantCode string) {
	t.Helper()
	if result.Status != wantStatus {
		t.Fatalf("%s status = %d, want %d; body=%s", operationID, result.Status, wantStatus, result.Body)
	}
	contractkit.AssertProblem(t, loadContract(t), operationID, result.Status, result.Header, result.Body, wantCode)
}

func assertJSONContract(t *testing.T, result httpResult, operationID string) {
	t.Helper()
	contractkit.AssertResponse(t, loadContract(t), operationID, result.Status, result.Header, result.Body)
}

func decodeObject(t *testing.T, result httpResult) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(result.Body, &object); err != nil {
		t.Fatalf("decode body: %v (%s)", err, result.Body)
	}
	return object
}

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
