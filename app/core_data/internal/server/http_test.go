package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/service"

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
	// 文化板块路由注册要求 Culture service 非 nil（其余服务允许 nil，由注册函数自行判空）；
	// 这里只验证路由表，不真正发请求，因此 DB 用零值即可。
	BindCoreServices(CoreServices{
		Culture: service.NewCultureService(&data.Data{}, nil),
		Export:  service.NewExportService(&data.Data{}, nil, nil, nil),
	})
	RegisterHTTP(srv)

	registered := make(map[string]bool)
	if err := srv.WalkRoute(func(info khttp.RouteInfo) error {
		registered[info.Method+" "+info.Path] = true
		return nil
	}); err != nil {
		t.Fatalf("walk route: %v", err)
	}
	for _, want := range []string{
		"GET /v1/core/contest/calendar",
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
		"GET /v1/core/spider/luogu/resolve-user",
		"GET /v1/core/operation-logs",
		"GET /v1/core/snapshot",
		// 历史做题记录导出（PR1 同步单人导出 + PR2 异步 ZIP/状态/列表/下载）
		"GET /v1/core/export/records",
		"POST /v1/core/export/job",
		"GET /v1/core/export/job",
		"GET /v1/core/export/job/file",
		"GET /v1/core/export/jobs",
		"POST /v1/core/snapshot",
		// 二期 B4 文化板块 18 条手写路由（全部登录态，不进白名单）
		"GET /v1/core/culture/list",
		"GET /v1/core/culture/article",
		"GET /v1/core/culture/favorites",
		"GET /v1/core/culture/my-articles",
		"GET /v1/core/culture/review/list",
		"GET /v1/core/culture/badge",
		"GET /v1/core/culture/honors",
		"POST /v1/core/culture/article/create",
		"POST /v1/core/culture/article/update",
		"POST /v1/core/culture/article/delete",
		"POST /v1/core/culture/article/review",
		"POST /v1/core/culture/article/like",
		"POST /v1/core/culture/article/favorite",
		"POST /v1/core/culture/honors/create",
		"POST /v1/core/culture/honors/update",
		"POST /v1/core/culture/honors/delete",
		"POST /v1/core/culture/asset/upload",
		"GET /v1/core/culture/asset",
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

// SEC-17：非 kratos 错误（可能夹带 DB/内部细节）不得把 err.Error() 回显到响应体。
func TestWriteHTTPJSONSanitizesNonKratosError(t *testing.T) {
	rec := httptest.NewRecorder()
	raw := fmt.Errorf("pq: password authentication failed for user %s", "jufe")
	writeHTTPJSON(rec, nil, raw)

	if rec.Code != 500 {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	message, _ := body["message"].(string)
	if message != genericInternalErrorMessage {
		t.Fatalf("message = %q, want %q", message, genericInternalErrorMessage)
	}
	if strings.Contains(message, "pq:") || strings.Contains(message, "password authentication") {
		t.Fatalf("响应体泄露内部错误原文: %q", message)
	}
	if code, _ := body["code"].(float64); int(code) != 500 {
		t.Fatalf("body code = %v, want 500", body["code"])
	}
}

// kratos 4xx 语义错误必须保持原 code 与已脱敏 message（不能被兜底改成 500/通用文案）。
func TestWriteHTTPJSONKeepsForbiddenSemanticError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeHTTPJSON(rec, nil, kerrors.Forbidden("权限错误", "无权查看该用户平台统计明细"))

	if rec.Code != 403 {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["message"] != "无权查看该用户平台统计明细" {
		t.Fatalf("message = %v, want 原语义文案", body["message"])
	}
}

// 无错误时直接写出业务数据，不受兜底逻辑影响。
func TestWriteHTTPJSONWritesDataWithoutError(t *testing.T) {
	rec := httptest.NewRecorder()
	writeHTTPJSON(rec, map[string]any{"ok": true}, nil)

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "\"ok\":true") {
		t.Fatalf("body = %s, want 业务数据", rec.Body.String())
	}
}
