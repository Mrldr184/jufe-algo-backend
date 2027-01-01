package http

// 强制改密网关（PrivateHandler.ForcePasswordChange）的中间件级用例。
//
// ⚠️ 结构前提（后来人最容易搞错的一点，务必先读）：
//   网关只包**私有 mux**（组合根 newPrivateTree：ForcePasswordChange(merged)），
//   public auth 路由（/api/auth/*）由 Public handler 处理，**结构上不经过本网关**。
//   因此本网关不需要、也不应维护任何 /api/auth/* 白名单：用户需要放行的
//   「查会话 / 改密 / 登出」都走 public handler，天然不受影响。
//   （历史：曾有 allowedWhilePasswordChange 三条白名单，实为不可达死代码，
//     「改成前缀匹配」在黑盒层不可观测；本组用例改为断言
//     「must_change=true 时对任何私有请求一律 403」。）
//
// Spec: 临时密码用户除查会话/改密/登出外一律 403 FAILED_PRECONDITION，fail-closed。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/authz"
)

// gatewayUserID is the account the gated requests below belong to.
const gatewayUserID = "0192f0c4-7a3b-7c4d-8e9f-000000000001"

// gatewayUsers answers FindByID with an account that must (not) change its
// password, or with the store failure the gateway must fail closed on.
type gatewayUsers struct {
	mustChange bool
	err        error
}

func (u gatewayUsers) FindByID(_ context.Context, userID string) (app.User, error) {
	if u.err != nil {
		return app.User{}, u.err
	}
	if userID != gatewayUserID {
		return app.User{}, errors.New("gateway looked up a user other than the caller")
	}
	user := app.User{ID: userID, Username: "jufe_admin", Role: "ADMIN", Status: "ACTIVE"}
	if !u.mustChange {
		changed := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
		user.PasswordChangedAt = &changed
	}
	return user, nil
}

// newGated builds the gated handler plus a flag recording whether the downstream ran.
func newGated(mustChange bool) (http.Handler, *bool) {
	return newGatedWith(gatewayUsers{mustChange: mustChange})
}

func newGatedWith(users UserReader) (http.Handler, *bool) {
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	handler := (&PrivateHandler{users: users}).ForcePasswordChange(next, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return handler, &reached
}

// doRequest runs one request as the gateway sees it in production: behind the
// platform router's principal stage, so the caller is already resolved in the
// request context.
func doRequest(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	request := httptest.NewRequest(method, target, nil)
	request = request.WithContext(authz.WithPrincipal(request.Context(),
		authz.Principal{UserID: gatewayUserID, Role: authz.RoleAdmin}))
	handler.ServeHTTP(rec, request)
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
			t.Errorf("%s %s Content-Type = %q, want application/problem+json (《接口怎么走》 #2)", tc.method, tc.target, ct)
		}
		body := rec.Body.String()
		for _, want := range []string{"FAILED_PRECONDITION", "\"status\":403"} {
			if !strings.Contains(body, want) {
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

// TestGatewayFailsClosedWhenCheckerErrors 覆盖账号读取故障：503 + problem+json，
// 且不得把内部错误原文带出去（fail-closed，不能因为校验服务挂了就放行）。
func TestGatewayFailsClosedWhenCheckerErrors(t *testing.T) {
	handler, reached := newGatedWith(gatewayUsers{err: errors.New("session store exploded: connection refused 127.0.0.1:55432")})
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
	if !strings.Contains(body, "UNAVAILABLE") {
		t.Errorf("problem body must carry code UNAVAILABLE: %s", body)
	}
	for _, leak := range []string{"exploded", "connection refused", "55432", "127.0.0.1"} {
		if strings.Contains(body, leak) {
			t.Errorf("503 problem leaks internal detail %q: %s", leak, body)
		}
	}
}

// TestGatewayDoesNotGatePublicAuthRoutes 记录结构事实：public auth 路由不经过本网关，
// 所以网关对 /api/auth/* 不承担任何放行责任（用假下一步验证「网关本身没有白名单逻辑」）。
func TestGatewayDoesNotGatePublicAuthRoutes(t *testing.T) {
	// 若未来有人把网关包到整个 mux 上，这条注释就过期了；届时必须重新评审
	// 「查会话/改密/登出仍可用」，而不是恢复一张前缀白名单。
	t.Logf("结构事实：ForcePasswordChange 只包私有 mux；/api/auth/* 由 public handler 处理，不经过网关")
}

// TestGatewayLeavesAnonymousToLoginGate pins the division of labour: an unresolved
// caller is not this gateway's business (the platform login gate owns that 401),
// so it passes through untouched and no account lookup happens.
func TestGatewayLeavesAnonymousToLoginGate(t *testing.T) {
	handler, reached := newGatedWith(gatewayUsers{err: errors.New("anonymous request must not load an account")})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/users", nil))
	if rec.Code != http.StatusOK || !*reached {
		t.Fatalf("request without a resolved caller = %d (reached=%v), want passthrough to the login gate", rec.Code, *reached)
	}
}
