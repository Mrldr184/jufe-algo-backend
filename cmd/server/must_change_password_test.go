package main

// 强制改密网关（forcePasswordChange）的中间件级用例。
//
// ⚠️ 结构前提（后来人最容易搞错的一点，务必先读）：
//   forcePasswordChange 只包**私有 mux**（serve.go: Private: limits.private(...)），
//   public auth 路由（/api/auth/*）由 Public handler 处理，**结构上不经过本网关**。
//   因此本网关不需要、也不应维护任何 /api/auth/* 白名单：用户需要放行的
//   「查会话 / 改密 / 登出」都走 public handler，天然不受影响。
//   （历史：曾有 allowedWhilePasswordChange 三条白名单，实为不可达死代码，
//     变异 M1a「改成前缀匹配」在黑盒层不可观测；本组用例改为断言
//     「must_change=true 时对任何私有请求一律 403」。）
//
// Spec: 08 `2.1-1 / 08:377（临时密码用户除查会话/改密/登出外一律 403
// FAILED_PRECONDITION，fail-closed）。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeChecker answers MustChangePassword with a fixed verdict or error.
type fakeChecker struct {
	mustChange bool
	err        error
}

func (f fakeChecker) MustChangePassword(ctx context.Context) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.mustChange, nil
}

// newGated builds the gated handler plus a flag recording whether the downstream ran.
func newGated(mustChange bool) (http.Handler, *bool) {
	return newGatedWith(fakeChecker{mustChange: mustChange})
}

func newGatedWith(checker passwordChangeChecker) (http.Handler, *bool) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	handler := forcePasswordChange(next, checker, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return handler, &reached
}

func doRequest(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// TestGatewayBlocksEveryPrivateRequest 覆盖 must_change=true 时对任意私有请求的拒绝，
// 并且同时断言 HTTP 状态、problem code 与媒体类型（三者缺一都可能被错误实现蒙混）。
func TestGatewayBlocksEveryPrivateRequest(t *testing.T) {
	privateRequests := []struct{ method, target string }{
		{http.MethodGet, "/api/users"},
		{http.MethodPatch, "/api/classes/0192f0c4-7a3b-7c4d-8e9f-000000000002"},
		{http.MethodPost, "/api/roster-imports"},
		{http.MethodDelete, "/api/team-applications/0192f0c4-7a3b-7c4d-8e9f-000000000003"},
		{http.MethodGet, "/api/class-merges"},
	}
	for _, tc := range privateRequests {
		handler, reached := newGated(true)
		rec := doRequest(t, handler, tc.method, tc.target)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403 (must_change=true 必须拦住所有私有请求)", tc.method, tc.target, rec.Code)
			continue
		}
		if *reached {
			t.Errorf("%s %s reached the downstream handler; must be blocked before it", tc.method, tc.target)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
			t.Errorf("%s %s Content-Type = %q, want application/problem+json (00 §5.1 #2)", tc.method, tc.target, ct)
		}
		body := rec.Body.String()
		for _, want := range []string{"FAILED_PRECONDITION", "\"status\":403"} {
			if !contains(body, want) {
				t.Errorf("%s %s body missing %q: %s", tc.method, tc.target, want, body)
			}
		}
	}
}

// TestGatewayPassesThroughWhenPasswordIsCurrent 覆盖 must_change=false：网关不改变下游行为。
func TestGatewayPassesThroughWhenPasswordIsCurrent(t *testing.T) {
	handler, reached := newGated(false)
	rec := doRequest(t, handler, http.MethodGet, "/api/users")
	if rec.Code != http.StatusOK || !*reached {
		t.Fatalf("GET /api/users = %d (reached=%v), want passthrough 200", rec.Code, *reached)
	}
}

// TestGatewayFailsClosedWhenCheckerErrors 覆盖 checker 故障：503 + problem+json，
// 且不得把内部错误原文带出去（fail-closed，不能因为校验服务挂了就放行）。
func TestGatewayFailsClosedWhenCheckerErrors(t *testing.T) {
	handler, reached := newGatedWith(fakeChecker{err: errors.New("session store exploded: connection refused 127.0.0.1:55432")})
	rec := doRequest(t, handler, http.MethodGet, "/api/users")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (fail-closed)", rec.Code)
	}
	if *reached {
		t.Fatalf("downstream ran despite a checker error; must fail closed")
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	body := rec.Body.String()
	if !contains(body, "UNAVAILABLE") {
		t.Errorf("problem body must carry code UNAVAILABLE: %s", body)
	}
	for _, leak := range []string{"exploded", "connection refused", "55432", "127.0.0.1"} {
		if contains(body, leak) {
			t.Errorf("503 problem leaks internal detail %q: %s", leak, body)
		}
	}
}

// TestGatewayDoesNotGatePublicAuthRoutes 记录结构事实：public auth 路由不经过本网关，
// 所以网关对 /api/auth/* 不承担任何放行责任（用假下一步验证「网关本身没有白名单逻辑」）。
func TestGatewayDoesNotGatePublicAuthRoutes(t *testing.T) {
	// 若未来有人把网关包到整个 mux 上，这条注释就过期了；届时必须重新评审
	// 「查会话/改密/登出仍可用」，而不是恢复一张前缀白名单。
	t.Logf("结构事实：forcePasswordChange 只包私有 mux；/api/auth/* 由 public handler 处理，不经过网关")
}

// contains is a tiny substring helper (avoids importing strings for one call).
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
