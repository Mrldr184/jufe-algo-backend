package api_test

// 入口 IP 限流已删除（ADR-027 / Q-B7）：登录、认领、教师注册、插件 claim/token、
// 普通私有 API 反复请求都不再出现 429。业务配额（导出 10/h + 1 in-flight、广播 10/h）
// 的 429 仍在各自用例覆盖（test/w5/export_test.go 等）。

import (
	"fmt"
	"net/http"
	"testing"

	"jufe-algo/test/testutil"
)

func TestEntryEndpointsAreNotRateLimited(t *testing.T) {
	testutil.RequirePostgres(t, "入口限流已删除")
	st, _ := startServer(t)

	t.Run("login: 8 次失败后正确密码仍 200，不出现 429", func(t *testing.T) {
		for i := 0; i < 8; i++ {
			status, body := st.loginStatus(t, adminUsername, fmt.Sprintf("wrong-password-%d", i))
			if status != http.StatusUnauthorized {
				t.Fatalf("failed login %d = %d, want 401; body=%s", i+1, status, body)
			}
		}
		st.resetCookies(t)
		if status, body := st.loginStatus(t, adminUsername, adminPassword); status != http.StatusOK {
			t.Fatalf("login after 8 failures = %d, want 200 (失败不再计数/拦截); body=%s", status, body)
		}
	})

	t.Run("claim/teacher 反复提交不 429", func(t *testing.T) {
		for i := 0; i < 8; i++ {
			resp, _ := st.do(t, http.MethodPost, "/api/auth/claim-registrations", map[string]string{
				"student_no": "2202509999", "name": "限流探针", "username": fmt.Sprintf("probe_claim_%d", i),
				"password": "probe-password-2026",
			}, "")
			if resp.StatusCode == http.StatusTooManyRequests {
				t.Fatalf("claim attempt %d returned 429; entry rate limiting must be removed", i+1)
			}
			resp, _ = st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
				"invite_code": "x", "username": fmt.Sprintf("probe_teacher_%d", i),
				"name": "限流探针", "password": "probe-password-2026",
			}, "")
			if resp.StatusCode == http.StatusTooManyRequests {
				t.Fatalf("teacher registration attempt %d returned 429; entry rate limiting must be removed", i+1)
			}
		}
	})

	t.Run("plugin claims 20 连发不 429", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			resp, _ := st.do(t, http.MethodPost, "/api/plugin/claims", map[string]string{
				"claim_code": fmt.Sprintf("probe-claim-%d", i),
			}, "")
			if resp.StatusCode == http.StatusTooManyRequests {
				t.Fatalf("plugin claim %d returned 429; entry rate limiting must be removed", i+1)
			}
		}
	})

	t.Run("私有 API 100 连发不 429", func(t *testing.T) {
		st.resetCookies(t)
		csrf := st.unlockAdmin(t)
		for i := 0; i < 100; i++ {
			resp, body := st.do(t, http.MethodGet, "/api/users?limit=1", nil, csrf)
			if resp.StatusCode == http.StatusTooManyRequests {
				t.Fatalf("private request %d returned 429; entry rate limiting must be removed; body=%s", i+1, body)
			}
		}
	})
}
