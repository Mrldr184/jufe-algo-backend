package main

// 强制改密网关（forcePasswordChange）的中间件级用例 —— 变异 M1a 的回归锁。
//
// 为什么必须在包内测：网关只包「私有 handler」，/api/auth/* 的请求根本到不了它，
// 所以纯 HTTP 黑盒用例无法区分「精确 method+path」与「前缀 /api/auth/」两种白名单；
// 把白名单改宽成前缀后黑盒仍然全绿（验证方变异自检 M1a 抓到的洞）。
// 本文件只调用 forcePasswordChange 这一个函数，断言的是它对请求的处理结果，
// 不触碰数据库、不复制实现细节。
//
// Spec: 08 `2.1-1/08:377（临时密码用户只允许 查会话 / 改密 / 登出），
// Lead 裁决：白名单 = PATCH /api/auth/password、GET/DELETE /api/auth/session 的精确匹配。

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeChecker answers MustChangePassword with a fixed verdict.
type fakeChecker struct{ mustChange bool }

func (f fakeChecker) MustChangePassword(ctx context.Context) (bool, error) {
	return f.mustChange, nil
}

// newGated returns the gated handler plus a record of whether the downstream handler ran.
func newGated(mustChange bool) (http.Handler, *bool) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	handler := forcePasswordChange(next, fakeChecker{mustChange: mustChange}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return handler, &reached
}

func doRequest(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// TestGatewayAllowsExactlyTheThreeWhitelistedCalls 覆盖白名单内三条精确匹配。
func TestGatewayAllowsExactlyTheThreeWhitelistedCalls(t *testing.T) {
	cases := []struct{ method, target string }{
		{http.MethodGet, "/api/auth/session"},
		{http.MethodDelete, "/api/auth/session"},
		{http.MethodPatch, "/api/auth/password"},
	}
	for _, tc := range cases {
		handler, reached := newGated(true)
		rec := doRequest(t, handler, tc.method, tc.target)
		if rec.Code != http.StatusOK || !*reached {
			t.Errorf("%s %s = %d (reached=%v), want 200 and reached (白名单必须放行)", tc.method, tc.target, rec.Code, *reached)
		}
	}
}

// TestGatewayBlocksMethodAndPathVariants 是 M1a 的核心断言：同路径不同方法、以及
// 仅前缀相同的路径，都必须被拦（403 + FAILED_PRECONDITION），不得放行。
func TestGatewayBlocksMethodAndPathVariants(t *testing.T) {
	blocked := []struct{ method, target string }{
		// 同路径、不同方法（白名单是精确 method+path）。
		{http.MethodPost, "/api/auth/password"},
		{http.MethodPost, "/api/auth/session"},
		{http.MethodPut, "/api/auth/session"},
		// 仅前缀相同（前缀白名单会误放行的那种）。
		{http.MethodGet, "/api/auth/session/extra"},
		{http.MethodDelete, "/api/auth/sessions"},
		// 普通私有接口。
		{http.MethodGet, "/api/users"},
	}
	for _, tc := range blocked {
		handler, reached := newGated(true)
		rec := doRequest(t, handler, tc.method, tc.target)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403 (prefix 白名单会放行，这正是 M1a)", tc.method, tc.target, rec.Code)
			continue
		}
		if *reached {
			t.Errorf("%s %s reached the downstream handler; must be blocked before it", tc.method, tc.target)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Errorf("%s %s Content-Type = %q, want application/problem+json", tc.method, tc.target, ct)
		}
		body := rec.Body.String()
		for _, want := range []string{"FAILED_PRECONDITION", "\"status\":403"} {
			if !contains(body, want) {
				t.Errorf("%s %s body missing %q: %s", tc.method, tc.target, want, body)
			}
		}
	}
}

// TestGatewayPassesThroughWhenPasswordIsCurrent 覆盖无强制改密时的透传。
func TestGatewayPassesThroughWhenPasswordIsCurrent(t *testing.T) {
	handler, reached := newGated(false)
	rec := doRequest(t, handler, http.MethodGet, "/api/users")
	if rec.Code != http.StatusOK || !*reached {
		t.Fatalf("GET /api/users = %d (reached=%v), want passthrough 200", rec.Code, *reached)
	}
}

// contains is a tiny substring helper (avoids importing strings just for one call).
func contains(haystack, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
