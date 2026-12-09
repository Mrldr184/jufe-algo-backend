package api_test

// A 组补强 + H 组权限矩阵（task-37 第三批）。
//
// 覆盖：
//   A-01 登录失败统一 401（不区分"用户不存在/密码错"，08:105）
//   A-06 登录限流 5r/m（IP+账号组合 key，08:105）——task-43 接线中；未接完则如实记缺口
//   H-01 权限矩阵最小集：匿名 401 / 学生访问 staff 接口 403 / 管理员 200
//
// 复用 must_change_password_test.go 里的 startServer/login 脚手架。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/test/testutil"
)

// computeArgonHash hashes a password exactly like production (ADR-017 parameters),
// so the fixture student can log in through the real login path.
func computeArgonHash(t *testing.T, password string) string {
	t.Helper()
	hasher := iamapp.Argon2idHasher{}
	hash, err := hasher.Hash(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	return hash
}

// loginStatus performs a login and returns the status code (no assertions).
func (s *stack) loginStatus(t *testing.T, username, password string) (int, []byte) {
	t.Helper()
	resp, payload := s.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": username, "password": password,
	}, "")
	return resp.StatusCode, payload
}

// TestA01LoginFailuresAreUniform401 covers 08:105: unknown user and wrong password
// must be indistinguishable（同一 401 + 同一 code，不泄露账号是否存在）。
func TestA01LoginFailuresAreUniform401(t *testing.T) {
	testutil.RequirePostgres(t, "登录失败一致性")
	st, _ := startServer(t)

	wrongPassword, body1 := st.loginStatus(t, adminUsername, "definitely-wrong-password")
	unknownUser, body2 := st.loginStatus(t, "no_such_user_at_all", "definitely-wrong-password")

	if wrongPassword != http.StatusUnauthorized || unknownUser != http.StatusUnauthorized {
		t.Fatalf("status = %d/%d, want 401/401", wrongPassword, unknownUser)
	}
	var p1, p2 struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body1, &p1); err != nil {
		t.Fatalf("decode problem 1: %v (%s)", err, body1)
	}
	if err := json.Unmarshal(body2, &p2); err != nil {
		t.Fatalf("decode problem 2: %v (%s)", err, body2)
	}
	// 代码相同，且不出现「用户不存在」这类可枚举文案。
	if p1.Code != "UNAUTHENTICATED" || p2.Code != "UNAUTHENTICATED" {
		t.Fatalf("codes = %q/%q, want UNAUTHENTICATED (不区分原因)", p1.Code, p2.Code)
	}
	// F13：登录失败保留统一原文案；未登录 GET 的 detail 修复不得误伤 POST。
	if p1.Detail != "用户名或密码错误。" || p2.Detail != "用户名或密码错误。" {
		t.Fatalf("login failure details = %q/%q, want 用户名或密码错误。", p1.Detail, p2.Detail)
	}
	for _, body := range [][]byte{body1, body2} {
		text := string(body)
		for _, leak := range []string{"不存在", "未知用户", "no such user"} {
			if containsFold(text, leak) {
				t.Fatalf("login failure leaks account existence (%q): %s", leak, text)
			}
		}
	}
}

func containsFold(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) && stringsContainsFold(haystack, needle)
}

func stringsContainsFold(haystack, needle string) bool {
	h := []rune(haystack)
	n := []rune(needle)
	for i := 0; i+len(n) <= len(h); i++ {
		match := true
		for j := range n {
			if lowerRune(h[i+j]) != lowerRune(n[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func lowerRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	return r
}

// TestA06LoginRateLimited covers 08:105 "登录 5r/m（IP+账号，burst 5）".
// task-43 wires the limiter; if it is not wired yet the test reports the gap and
// fails loudly instead of silently passing (Lead: 未接完就记缺口).
func TestA06LoginRateLimited(t *testing.T) {
	testutil.RequirePostgres(t, "登录限流")
	st, _ := startServer(t)
	st.pinClientIP("10.77.11.1") // 登录 5r/m 是 IP+账号桶：显式固定客户端 IP

	// burst=5：前 5 次应是 401，第 6 次应 429。
	statuses := make([]int, 0, 6)
	for i := 0; i < 6; i++ {
		status, _ := st.loginStatus(t, adminUsername, "wrong-password-"+time.Now().Format("150405.000"))
		statuses = append(statuses, status)
	}
	for i, status := range statuses[:5] {
		if status != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401 (burst 内)", i+1, status)
		}
	}
	if statuses[5] != http.StatusTooManyRequests {
		t.Fatalf("attempt 6 status = %d, want 429 (登录 5r/m 未被限流，属 task-43 缺口) — statuses=%v", statuses[5], statuses)
	}
}

// TestH01PermissionMatrix covers 08 `0.1 最小矩阵：匿名 401、非 staff 403、staff 200。
func TestH01PermissionMatrix(t *testing.T) {
	testutil.RequirePostgres(t, "权限矩阵")
	st, dsn := startServer(t)

	// 匿名：私有接口必须 401（problem+json）。
	resp, payload := st.do(t, http.MethodGet, "/api/users", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /api/users = %d, want 401; body=%s", resp.StatusCode, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}

	// 管理员解除强制改密后（unlockAdmin 会在改密后重建会话）应 200。
	csrf := st.unlockAdmin(t)
	if r, p := st.do(t, http.MethodGet, "/api/users", nil, csrf); r.StatusCode != http.StatusOK {
		t.Fatalf("admin GET /api/users = %d, want 200; body=%s", r.StatusCode, p)
	}

	// 学生：先造一个已认领学生（直接 SQL，避免依赖 ORG 路由），登录后访问 staff 接口 → 403。
	conn := testutil.Connect(t, dsn)
	studentHash := computeArgonHash(t, "student-password-2026")
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES (gen_random_uuid(), 'student_perm', '学生甲', 'STUDENT', 'ACTIVE', '2202508888', $1)`, studentHash); err != nil {
		t.Fatalf("insert student: %v", err)
	}
	st.resetCookies(t)
	if status, body := st.loginStatus(t, "student_perm", "student-password-2026"); status != http.StatusOK {
		t.Fatalf("student login = %d: %s", status, body)
	}
	// 学生无强制改密标记，直接用会话访问 staff 接口。
	if r, p := st.do(t, http.MethodGet, "/api/users", nil, ""); r.StatusCode != http.StatusForbidden {
		t.Fatalf("student GET /api/users = %d, want 403; body=%s", r.StatusCode, p)
	}
}

// TestA06RateLimitCountsFailuresAndSetsRetryAfter 覆盖 08:105 的三条语义：
//
//	· 失败也计数（连续错密码后，即使第 6 次密码正确也必须 429 —— 防口令枚举的关键）
//	· 429 必须带 Retry-After 与 problem+json + code RATE_LIMITED（ADR-010）
func TestA06RateLimitCountsFailuresAndSetsRetryAfter(t *testing.T) {
	testutil.RequirePostgres(t, "登录限流计数语义")
	st, _ := startServer(t)
	st.pinClientIP("10.77.11.2")

	// burst=5：5 次错密码都应是 401（不是 429）。
	for i := 0; i < 5; i++ {
		status, body := st.loginStatus(t, adminUsername, "wrong-password-attempt-"+itoa(i))
		if status != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401 (burst 内); body=%s", i+1, status, body)
		}
	}

	// 第 6 次用**正确**密码：失败已计数，必须仍然 429。
	status, body := st.loginStatus(t, adminUsername, adminPassword)
	if status != http.StatusTooManyRequests {
		t.Fatalf("6th attempt with the CORRECT password = %d, want 429 (失败必须计数); body=%s", status, body)
	}

	// Retry-After + problem+json + code（ADR-010：客户端只依赖 Retry-After）。
	resp, payload := st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": adminPassword,
	}, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("repeat attempt = %d, want 429", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	retryAfter := resp.Header.Get("Retry-After")
	if retryAfter == "" {
		t.Fatalf("Retry-After header missing on 429 (ADR-010)")
	}
	var problemBody struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(payload, &problemBody); err != nil {
		t.Fatalf("decode 429 problem: %v (%s)", err, payload)
	}
	if problemBody.Code != "RATE_LIMITED" || problemBody.Status != http.StatusTooManyRequests {
		t.Fatalf("code/status = %q/%d, want RATE_LIMITED/429", problemBody.Code, problemBody.Status)
	}
}

// TestA06RateLimitKeyIsAccountScoped 覆盖 08:105「IP+账号」：同 IP 下另一个账号
// 不共享额度（否则一个用户被爆破会锁死全站登录）。
func TestA06RateLimitKeyIsAccountScoped(t *testing.T) {
	testutil.RequirePostgres(t, "限流 key 维度")
	st, _ := startServer(t)
	st.pinClientIP("10.77.11.3") // 同 IP 下比较两个账号

	// 打满 admin 账号额度。
	for i := 0; i < 6; i++ {
		st.loginStatus(t, adminUsername, "exhaust-"+itoa(i))
	}
	if status, _ := st.loginStatus(t, adminUsername, adminPassword); status != http.StatusTooManyRequests {
		t.Fatalf("admin should be rate limited, got %d", status)
	}
	// 另一个账号（同 IP）不应被牵连。
	status, body := st.loginStatus(t, "another_account", "whatever-password")
	if status == http.StatusTooManyRequests {
		t.Fatalf("a different account must not share the limiter bucket (08:105 IP+账号); body=%s", body)
	}
}

// itoa avoids importing strconv for a single call.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var digits []byte
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	return string(digits)
}
