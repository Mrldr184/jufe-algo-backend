package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	jwt5 "github.com/golang-jwt/jwt/v5"
)

// testSigningValue 仅用于单测的 JWT 签名值；刻意使用低熵字符串，
// 避免被 gitleaks 的 generic-api-key 规则误报为真实密钥。
const testSigningValue = "unit-test-signing-value"

// TestRegisterHTTPRequiresBoundServices 保证模块装配漏调 BindCoreServices 时能快速失败，
// 而不是带着 nil service 启动到第一个请求才 panic。
func TestRegisterHTTPRequiresBoundServices(t *testing.T) {
	boundCoreServices.Store(nil) // 与其他用例隔离，避免互相污染全局登记状态
	srv := khttp.NewServer()
	defer func() {
		if recover() == nil {
			t.Fatal("未调用 BindCoreServices 时 RegisterHTTP 应当 panic")
		}
	}()
	RegisterHTTP(srv)
}

// TestRegisterHTTPRegistersRoutes 注册后 core_data 的全部手写路由都应存在。
func TestRegisterHTTPRegistersRoutes(t *testing.T) {
	srv := khttp.NewServer()
	BindCoreServices(CoreServices{})
	RegisterHTTP(srv)

	registered := make(map[string]bool)
	if err := srv.WalkRoute(func(info khttp.RouteInfo) error {
		registered[info.Method+" "+info.Path] = true
		return nil
	}); err != nil {
		t.Fatalf("walk route: %v", err)
	}
	for _, want := range []string{
		"GET /v1/core/statistic/platform-period",
		"GET /v1/core/statistic/team-period",
		"GET /v1/core/statistic/explanation",
		"GET /v1/core/statistic/platform-detail",
		"GET /v1/core/achievement/global-snapshot",
		"GET /v1/core/spider/audit",
		"GET /v1/core/statistic/cache-status",
		"POST /v1/core/statistic/cache-clear",
		"GET /v1/core/spider/health",
		"POST /v1/core/spider/retry",
		"POST /v1/core/spider/rebuild-all",
		"POST /v1/core/spider/unbind",
		"GET /v1/core/operation-logs",
		"GET /v1/core/snapshot",
		"POST /v1/core/snapshot",
		// proto 生成路由仍须保留
		"POST /v1/core/spider/set",
	} {
		if !registered[want] {
			t.Fatalf("route %s 未注册", want)
		}
	}
}

// TestManualRouteReturns401BeforeParamError 锁死 0B 缺陷的修复口径：
// 未登录 + 非法参数时必须先返回 401（鉴权中间件先执行），而不是提前 400。
func TestManualRouteReturns401BeforeParamError(t *testing.T) {
	srv := khttp.NewServer(withCoreHTTPMiddleware([]byte(testSigningValue)))
	BindCoreServices(CoreServices{})
	RegisterHTTP(srv)

	cases := []struct {
		method string
		path   string
	}{
		{method: "GET", path: "/v1/core/statistic/platform-detail?userId=not-a-number"},
		{method: "GET", path: "/v1/core/statistic/team-period?userIds=abc"},
		{method: "GET", path: "/v1/core/spider/audit?userId=abc"},
		{method: "POST", path: "/v1/core/spider/unbind"},
		{method: "POST", path: "/v1/core/spider/retry"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != 401 {
			t.Fatalf("%s %s 未登录应返回 401，实际 %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

// TestManualRouteReturns400OnInvalidParamWhenAuthenticated 已登录时非法参数返回 400，
// 证明参数解析确实发生在 ctx.Middleware 回调内（鉴权通过之后）。
func TestManualRouteReturns400OnInvalidParamWhenAuthenticated(t *testing.T) {
	srv := khttp.NewServer(withCoreHTTPMiddleware([]byte(testSigningValue)))
	BindCoreServices(CoreServices{})
	RegisterHTTP(srv)

	token := jwt5.NewWithClaims(jwt5.SigningMethodHS256, jwt5.MapClaims{
		"userId": float64(1),
		"roleId": float64(0),
		"exp":    time.Now().Add(time.Hour).Unix(),
	})
	signed, err := token.SignedString([]byte(testSigningValue))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	for _, path := range []string{
		"/v1/core/statistic/platform-detail?userId=not-a-number",
		"/v1/core/statistic/platform-period?userId=not-a-number",
	} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+signed)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("%s 已登录下非法参数应返回 400，实际 %d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestWriteHTTPJSONUsesCleanKratosMessage(t *testing.T) {
	rec := httptest.NewRecorder()
	writeHTTPJSON(rec, nil, kerrors.BadRequest("参数错误", "userId参数错误"))

	if rec.Code != 400 {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["message"] != "userId参数错误" {
		t.Fatalf("message = %v, want 干净文案（不带 kratos 前缀）", body["message"])
	}
}
