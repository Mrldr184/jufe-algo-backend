package main

import (
	"context"
	nethttp "net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	authutil "cwxu-algo/app/common/utils/auth"
)

// TestAuthWhiteListOperations 验证全站鉴权白名单恰好 9 项：
// 4 个公开登录/注册接口 + 插件 Token + claim-code 兜底 + B3 三个同步接口（不允许多放也不允许少放）。
func TestAuthWhiteListOperations(t *testing.T) {
	ops := authWhiteListOperations()
	if len(ops) != 9 {
		t.Fatalf("白名单条目数 = %d, want 9（4 公开登录/注册 + Token + claim-code + B3 三个同步接口）", len(ops))
	}
	want := []string{
		authutil.OperationLogin,
		authutil.OperationRegister,
		authutil.OperationClaimRegister,
		authutil.OperationLogout,
		authutil.OperationPluginToken,
		authutil.OperationPluginClaimCode,
		authutil.OperationClientSyncStart,
		authutil.OperationClientSyncStatus,
		authutil.OperationClientSyncPage,
	}
	matcher := authWhiteListMatcher()
	for _, op := range want {
		if _, ok := ops[op]; !ok {
			t.Errorf("白名单缺少 operation %q", op)
		}
		// MatchFunc 语义：返回 true 表示“需要鉴权”；白名单项必须返回 false（跳过鉴权）。
		if matcher(context.Background(), op) {
			t.Errorf("白名单 operation %q 仍然要求鉴权", op)
		}
	}
	for _, op := range []string{authutil.OperationMe, "/api.user.v1.Team/Detail", "/api.core.v1.Spider/ClientSyncUnknown"} {
		if !matcher(context.Background(), op) {
			t.Errorf("非白名单 operation %q 被错误放行", op)
		}
	}
}

// TestCSRFBypassPatterns 验证 3 条插件接口的 CSRF 精确豁免：
// 必须写后端真实 /v1/... 路径（不是 /api/），且用真实请求验证“token 放行、revoke 仍拦截”。
func TestCSRFBypassPatterns(t *testing.T) {
	want := []string{
		"POST /v1/user/plugin/luogu/token",
		"POST /v1/core/spider/luogu-sync/start",
		"POST /v1/core/spider/luogu-sync/page",
	}
	got := csrfBypassPatterns()
	if !slices.Equal(got, want) {
		t.Fatalf("CSRF 豁免 pattern = %v, want %v", got, want)
	}
	prot := nethttp.NewCrossOriginProtection()
	for _, pattern := range got {
		if strings.HasPrefix(pattern, "/api/") || !strings.HasPrefix(pattern, "POST /v1/") {
			t.Errorf("pattern %q 必须是后端真实 POST /v1/... 路径", pattern)
		}
		// pattern 语法非法会 panic（AddInsecureBypassPattern 的契约）。
		prot.AddInsecureBypassPattern(pattern)
	}
	handler := prot.Handler(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		w.WriteHeader(nethttp.StatusOK)
	}))
	serve := func(path string) int {
		req := httptest.NewRequest(nethttp.MethodPost, "http://47.98.117.254"+path, nil)
		req.Header.Set("Origin", "https://www.luogu.com.cn")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := serve("/v1/user/plugin/luogu/token"); code != nethttp.StatusOK {
		t.Fatalf("token 端点没有 CSRF 精确豁免，HTTP %d", code)
	}
	if code := serve("/v1/user/plugin/luogu/revoke"); code != nethttp.StatusForbidden {
		t.Fatalf("未豁免的 revoke 端点应被 CSRF 拦截（403），实际 HTTP %d", code)
	}
}
