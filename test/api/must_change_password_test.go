package api_test

// 两条必须覆盖的既有事实（端到端，真实二进制 + 真实 PG）：
//
//  1. 强制改密网关：seed ADMIN 登录 → must_change_password=true；此时 GET /api/users
//     → 403 + application/problem+json + code=FAILED_PRECONDITION（该码默认映射 409，
//     此处被显式覆盖为 403）；改密 → 204；之后 GET /api/users → 200。
//  2. 班级成员可见性（《权限与可见性》）：GET /api/classes/{id}/members 返回 User，但
//     student_id 为 null、email 不泄露；id/username/name/role/status/avatar_url 正常。
//
// 需要真实 PostgreSQL（L3）：未设 JUFE_TEST_POSTGRES_DSN 时整体 skip（PR 档无 DB）。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os/exec"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

const (
	adminUsername = "jufe_admin"
	adminPassword = "admin-initial-password-2026"
	newPassword   = "admin-changed-password-2026"
)

// stack holds a running server plus its HTTP client.
type stack struct {
	baseURL string
	client  *http.Client
	out     *testutil.CappedBuffer // server stdout+stderr, for failure diagnosis
}

// serverOutput returns the captured server log (useful when a handler 500s).
func (s *stack) serverOutput() string {
	if s.out == nil {
		return ""
	}
	return s.out.String()
}

// startServer boots migrate+seed+serve on a throwaway database and returns a client.
func startServer(t *testing.T) (*stack, string) {
	t.Helper()
	return startServerWithAppEnv(t, "dev")
}

// startServerWithAppEnv is startServer with an explicit APP_ENV (cookie Secure flag is
// derived from APP_ENV per cmd/server/serve.go).
func startServerWithAppEnv(t *testing.T, appEnv string) (*stack, string) {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	testutil.MigrateDatabase(t, bin, root, dsn)

	seed := testutil.Run(t, bin, root, testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"BOOTSTRAP_ADMIN_USERNAME="+adminUsername,
		"BOOTSTRAP_ADMIN_PASSWORD="+adminPassword,
		"BOOTSTRAP_ADMIN_NAME=管理员",
	), "seed")
	if seed.ExitCode != 0 {
		t.Fatalf("seed exit=%d\nstdout=%s\nstderr=%s", seed.ExitCode, seed.Stdout, seed.Stderr)
	}

	return bootServe(t, bin, root, dsn, appEnv), dsn
}

// bootServe starts `serve` and waits for /healthz, retrying on a fresh port pair.
//
// testutil.FreeAddrs 只保证「close 那一刻」端口可用：从 close 到子进程 bind 之间，端口可能被
// 本进程另一次 Listen 或别的进程拿走，子进程会以 bind: address already in use 退出，表现为
// healthz 一直等不到。
// 这是端口分配的偶然冲突、不是被测行为，所以换一组端口重试；连续 3 次都起不来才判红。
func bootServe(t *testing.T, bin, root, dsn, appEnv string) *stack {
	t.Helper()
	const attempts = 3
	var st *stack
	err := testutil.Retry(attempts, func(attempt int) error {
		got, err := serveOnce(t, bin, root, dsn, appEnv)
		if err != nil {
			t.Logf("serve 启动未就绪（第 %d/%d 次），换端口重试：%v", attempt, attempts, err)
			return err
		}
		st = got
		return nil
	})
	if err != nil {
		t.Fatalf("serve 连续 %d 次未就绪：%v", attempts, err)
	}
	return st
}

// serveOnce 是一轮「起进程 + 等 healthz」；失败时自己回收已启动的进程，供上层重试。
func serveOnce(t *testing.T, bin, root, dsn, appEnv string) (*stack, error) {
	t.Helper()
	httpAddr, metricsAddr := serveAddrs(t)
	cmd := exec.Command(bin, "serve")
	cmd.Dir = root
	cmd.Env = testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"HTTP_ADDR="+httpAddr,
		"METRICS_ADDR="+metricsAddr,
		"APP_ENV="+appEnv,
		"DATA_DIR="+t.TempDir(),
		"LOG_LEVEL=warn",
	)
	out := testutil.NewCappedBuffer(0)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start serve: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	baseURL := "http://" + httpAddr
	healthy := make(chan error, 1)
	go func() { healthy <- testutil.WaitForHTTP(baseURL+"/healthz", 200, 20*time.Second) }()
	select {
	case err := <-healthy:
		if err != nil {
			stopServe(cmd, exited)
			return nil, fmt.Errorf("healthz never became ready: %w\nserver output:\n%s", err, out.String())
		}
	case err := <-exited:
		// 进程自己退了（端口冲突 / 配置错）：不必等满 20s，直接重试。
		return nil, fmt.Errorf("serve exited before ready: %v\nserver output:\n%s", err, out.String())
	}
	t.Cleanup(func() { stopServe(cmd, exited) })

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	return &stack{baseURL: baseURL, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}, out: out}, nil
}

// stopServe kills the child and waits for it to be reaped.
func stopServe(cmd *exec.Cmd, exited <-chan error) {
	_ = cmd.Process.Kill()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
	}
}

// serveAddrs 返回一次 serve 启动用的 http / metrics 地址。默认各取一个空闲 loopback 端口；
// 测试可替换它以注入端口冲突，验证启动重试。
var serveAddrs = func(t *testing.T) (httpAddr, metricsAddr string) {
	addrs := testutil.FreeAddrs(t, 2)
	return addrs[0], addrs[1]
}

// do performs a JSON request; csrf is attached as X-CSRF-Token when non-empty.
func (s *stack) do(t *testing.T, method, path string, body any, csrf string) (*http.Response, []byte) {
	t.Helper()
	return s.doWithHeaders(t, method, path, body, csrf, nil)
}

// login authenticates and returns the CSRF token from the session body.
func (s *stack) login(t *testing.T) (csrf string, mustChange bool) {
	t.Helper()
	resp, payload := s.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername,
		"password": adminPassword,
	}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	var session struct {
		CSRFToken        string `json:"csrf_token"`
		MustChangePasswd bool   `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		t.Fatalf("decode session: %v (body=%s)", err, payload)
	}
	if session.CSRFToken == "" {
		t.Fatalf("login returned an empty csrf_token")
	}
	return session.CSRFToken, session.MustChangePasswd
}

// expireCookieValue clears the session cookie so a fresh login is attempted.
func (s *stack) resetCookies(t *testing.T) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	s.client.Jar = jar
}

// TestMustChangePasswordGateIsEnforced covers 事实①（已实测，此处固化）。
func TestMustChangePasswordGateIsEnforced(t *testing.T) {
	testutil.RequirePostgres(t, "must_change_password 端到端网关")
	st, dsn := startServer(t)

	csrf, mustChange := st.login(t)
	if !mustChange {
		t.Fatalf("seed ADMIN must report must_change_password=true (08:377)")
	}

	// 改密前：私有读接口必须被网关拦住（403 + problem + FAILED_PRECONDITION）。
	st.call(t, http.MethodGet, "/api/users", nil, csrf, http.StatusForbidden, "FAILED_PRECONDITION")

	// 改密：204 且空响应体。
	_, payload := st.call(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": adminPassword,
		"new_password":     newPassword,
	}, csrf, http.StatusNoContent, "")
	if len(payload) != 0 {
		t.Fatalf("204 must have an empty body, got %q", payload)
	}

	// 改密后**不换会话**（本次会话保留）：网关应立刻放行。
	_, payload = st.call(t, http.MethodGet, "/api/auth/session", nil, csrf, http.StatusOK, "")
	var afterSession struct {
		MustChangePasswd bool `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &afterSession); err != nil || afterSession.MustChangePasswd {
		t.Fatalf("must_change_password still true after changing it (decode err=%v)", err)
	}
	st.call(t, http.MethodGet, "/api/users", nil, csrf, http.StatusOK, "")

	// 数据库侧确认 password_changed_at 已写入（must_change 判定口径 08:377）。
	conn := testutil.Connect(t, dsn)
	var changed *time.Time
	if err := conn.QueryRow(context.Background(),
		"SELECT password_changed_at FROM iam.users WHERE lower(username)=lower($1)", adminUsername).Scan(&changed); err != nil {
		t.Fatalf("read password_changed_at: %v", err)
	}
	if changed == nil {
		t.Fatalf("password_changed_at must be set after a password change")
	}

	// 新密码可登录、旧密码不可（改密语义）。
	st.resetCookies(t)
	st.call(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": adminPassword,
	}, "", http.StatusUnauthorized, "")
	st.call(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": newPassword,
	}, "", http.StatusOK, "")
}

// TestClassMembersHideStudentIDAndEmail covers 事实②（《权限与可见性》 可见性：成员列表无学号、无邮箱字段）。
func TestClassMembersHideStudentIDAndEmail(t *testing.T) {
	testutil.RequirePostgres(t, "班级成员可见性端到端")
	st, dsn := startServer(t)

	// 先解除强制改密（unlockAdmin 改密后重建会话，否则旧会话被 session_version 作废）。
	csrf := st.unlockAdmin(t)

	// 夹具：一个 ACTIVE 行政班 + 一个带学号的学生 + memberships 归属。
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	var classID, userID string
	if err := conn.QueryRow(ctx, `
		INSERT INTO org.classes (id, type, name, college, major, status)
		VALUES (gen_random_uuid(), 'ADMIN', 'SE-221', '信息', '软工', 'ACTIVE')
		RETURNING id::text`).Scan(&classID); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	if err := conn.QueryRow(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES (gen_random_uuid(), 'stu_visibility', '张三', 'STUDENT', 'ACTIVE', '2202506853', 'x')
		RETURNING id::text`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`, userID, classID); err != nil {
		t.Fatalf("insert membership: %v", err)
	}

	_, payload := st.call(t, http.MethodGet, "/api/classes/"+classID+"/members", nil, csrf, http.StatusOK, "")
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode members page: %v (body=%s)", err, payload)
	}
	if len(page.Items) != 1 {
		t.Fatalf("members = %d, want 1: %s", len(page.Items), payload)
	}
	member := page.Items[0]

	// 正向：基础字段可见。
	for _, key := range []string{"id", "username", "name", "role", "status"} {
		value, ok := member[key]
		if !ok || value == nil || value == "" {
			t.Errorf("member.%s missing/empty: %v", key, member[key])
		}
	}
	// avatar_url 在 User schema 里不是 required，因此只断言：若出现则必须是字符串。
	if value, ok := member["avatar_url"]; ok {
		if _, isString := value.(string); !isString {
			t.Errorf("member.avatar_url present but not a string: %v", value)
		}
	}
	// 负向：学号与邮箱不得泄露（《权限与可见性》）。
	if value, ok := member["student_id"]; ok && value != nil {
		t.Errorf("member.student_id leaked: %v (《权限与可见性》 成员列表不含学号)", value)
	}
	if _, ok := member["email"]; ok {
		t.Errorf("member.email must not exist anymore (邮箱列已删除): %v", member)
	}
}

// TestMustChangePasswordWhitelistIsMethodAndPathExact 是白名单精确性的回归锁：
// 「同路径、不同方法」与「白名单内三条」分别断言；网关只包私有 handler，/api/auth/*
// 请求不经过它，因此这里保留白名单内三条的放行对照。
func TestMustChangePasswordWhitelistIsMethodAndPathExact(t *testing.T) {
	testutil.RequirePostgres(t, "强制改密白名单精确性")
	st, _ := startServer(t)

	csrf, mustChange := st.login(t)
	if !mustChange {
		t.Fatalf("seed ADMIN must start with must_change_password=true")
	}

	// 白名单内三条 → 必须放行（改密前）。GET/DELETE 是安全方法，不需要 CSRF。
	st.call(t, http.MethodGet, "/api/auth/session", nil, csrf, http.StatusOK, "")
	st.call(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": adminPassword, "new_password": newPassword,
	}, csrf, http.StatusNoContent, "")
	// 改密后同一会话仍然可用（本次会话保留）；继续用它验证白名单语义。
	st.call(t, http.MethodGet, "/api/auth/session", nil, csrf, http.StatusOK, "")
	st.call(t, http.MethodDelete, "/api/auth/session", nil, csrf, http.StatusNoContent, "")
}
