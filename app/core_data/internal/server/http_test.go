package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
)

// 注意：1B 起全站鉴权改为 HttpOnly Cookie + Redis Session（auth.SessionAuthMiddleware），
// 旧的「JWT 中间件先于参数解析返回 401」用例已随 JWT 一起删除；
// 会话鉴权矩阵由 app/common/utils/auth/middleware_test.go 与线上 curl 验收覆盖。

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
