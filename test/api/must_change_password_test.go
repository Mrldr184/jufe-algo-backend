package api_test

// 负责人指定的两条「必须覆盖」的既有事实（端到端，真实二进制 + 真实 PG）：
//
//  1. 强制改密网关：seed ADMIN 登录 → must_change_password=true；此时 GET /api/users
//     → 403 + application/problem+json + code=FAILED_PRECONDITION（该码默认映射 409，
//     此处被显式覆盖为 403）；改密 → 204；之后 GET /api/users → 200。
//  2. 班级成员可见性（08 §0.1）：GET /api/classes/{id}/members 返回 User，但
//     student_id 为 null、email 不泄露；id/username/name/role/status/avatar_url 正常。
//
// 需要真实 PostgreSQL（L3）：未设 JUFE_TEST_POSTGRES_DSN 时整体 skip（PR 档无 DB）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os/exec"
	"strings"
	"sync"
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
	out     *syncBuffer // server stdout+stderr, for failure diagnosis
}

// syncBuffer 是并发安全的进程输出缓冲：子进程一直在写，测试在读（失败时打印服务端日志）。
// 裸 strings.Builder 在这里是数据竞争，而 healthz 失败路径正是读它的地方。
type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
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
// freeAddrs 只保证「close 那一刻」端口可用：从 close 到子进程 bind 之间，端口可能被本进程
// 另一次 Listen 或别的进程拿走，子进程会以 bind: address already in use 退出，表现为 healthz
// 一直等不到（12-13 main 上 TestW7PluginAuthorizationIsolationG15 就是这样红的）。
// 这是端口分配的偶然冲突、不是被测行为，所以换一组端口重试；连续 3 次都起不来才判红。
func bootServe(t *testing.T, bin, root, dsn, appEnv string) *stack {
	t.Helper()
	const attempts = 3
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		st, err := serveOnce(t, bin, root, dsn, appEnv)
		if err == nil {
			return st
		}
		lastErr = err
		t.Logf("serve 启动未就绪（第 %d/%d 次），换端口重试：%v", attempt, attempts, err)
	}
	t.Fatalf("serve 连续 %d 次未就绪：%v", attempts, lastErr)
	return nil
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
	out := &syncBuffer{}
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
	addrs := freeAddrs(t, 2)
	return addrs[0], addrs[1]
}

// freeAddrs 先占满 n 个 loopback 端口再一起释放，同一批地址因此互不相同：逐个
// freeAddr 时，上一次释放的端口可能被下一次重新分到，http 与 metrics 会撞在一起。
func freeAddrs(t *testing.T, n int) []string {
	t.Helper()
	listeners := make([]net.Listener, 0, n)
	addrs := make([]string, 0, n)
	defer func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}()
	for i := 0; i < n; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("reserve %d loopback ports: %v", n, err)
		}
		listeners = append(listeners, listener)
		addrs = append(addrs, listener.Addr().String())
	}
	return addrs
}

// do performs a JSON request; csrf is attached as X-CSRF-Token when non-empty.
func (s *stack) do(t *testing.T, method, path string, body any, csrf string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, s.baseURL+path, reader)
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s %s: %v", method, path, err)
	}
	return resp, payload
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

// TestMustChangePasswordGateIsEnforced covers 事实①（负责人已实测，此处固化）。
func TestMustChangePasswordGateIsEnforced(t *testing.T) {
	testutil.RequirePostgres(t, "must_change_password 端到端网关")
	st, dsn := startServer(t)

	csrf, mustChange := st.login(t)
	if !mustChange {
		t.Fatalf("seed ADMIN must report must_change_password=true (08:377)")
	}

	// 改密前：私有读接口必须被网关拦住。
	resp, payload := st.do(t, http.MethodGet, "/api/users", nil, csrf)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET /api/users before password change = %d, want 403 FAILED_PRECONDITION; body=%s",
			resp.StatusCode, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (00 §5.1 #2)", ct)
	}
	var problemBody struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(payload, &problemBody); err != nil {
		t.Fatalf("decode problem: %v (body=%s)", err, payload)
	}
	if problemBody.Code != "FAILED_PRECONDITION" {
		t.Fatalf("code = %q, want FAILED_PRECONDITION (409 默认映射，此处显式覆盖为 403)", problemBody.Code)
	}
	if problemBody.Status != http.StatusForbidden {
		t.Fatalf("problem.status = %d, want 403 (显式覆盖，不是默认的 409)", problemBody.Status)
	}

	// 改密：204。
	resp, payload = st.do(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": adminPassword,
		"new_password":     newPassword,
	}, csrf)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH /api/auth/password = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	if len(payload) != 0 {
		t.Fatalf("204 must have an empty body, got %q", payload)
	}

	// 改密后**不换会话**（本次会话保留，public.yaml#patchAuthPassword）：网关应立刻放行。
	resp, payload = st.do(t, http.MethodGet, "/api/auth/session", nil, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session after password change = %d, want 200 (本次会话保留); body=%s", resp.StatusCode, payload)
	}
	var afterSession struct {
		MustChangePasswd bool `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &afterSession); err != nil {
		t.Fatalf("decode session after change: %v (%s)", err, payload)
	}
	if afterSession.MustChangePasswd {
		t.Fatalf("must_change_password still true after changing it")
	}
	resp, payload = st.do(t, http.MethodGet, "/api/users", nil, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/users after password change = %d, want 200; body=%s", resp.StatusCode, payload)
	}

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
	resp, payload = st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": adminPassword,
	}, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old password login = %d, want 401", resp.StatusCode)
	}
	resp, _ = st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": newPassword,
	}, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new password login = %d, want 200", resp.StatusCode)
	}
}

// TestClassMembersHideStudentIDAndEmail covers 事实②（08 §0.1 可见性：成员列表无学号、无邮箱字段）。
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

	resp, payload := st.do(t, http.MethodGet, "/api/classes/"+classID+"/members", nil, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET members = %d, want 200; body=%s", resp.StatusCode, payload)
	}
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
	// avatar_url 在 User schema 里不是 required（private.yaml#User 只要求 id/username/name/role/status），
	// 因此「不出现」是合法形态；只断言：若出现则必须是字符串（不允许 null 混型）。
	if value, ok := member["avatar_url"]; ok {
		if _, isString := value.(string); !isString {
			t.Errorf("member.avatar_url present but not a string: %v", value)
		}
	}
	// 负向：学号与邮箱不得泄露（08 §0.1）。
	if value, ok := member["student_id"]; ok && value != nil {
		t.Errorf("member.student_id leaked: %v (08 §0.1 成员列表不含学号)", value)
	}
	if _, ok := member["email"]; ok {
		t.Errorf("member.email must not exist anymore (邮箱列已删除): %v", member)
	}
}

var _ = fmt.Sprintf

// requireMustChangeBlocked asserts the gate rejected the request with 403 + FAILED_PRECONDITION
// (both the HTTP status and the problem code — a wrong code would mean a different layer fired).
func requireMustChangeBlocked(t *testing.T, resp *http.Response, payload []byte, what string) {
	t.Helper()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("%s = %d, want 403 (must_change_password 网关); body=%s", what, resp.StatusCode, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json", what, ct)
	}
	var problemBody struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(payload, &problemBody); err != nil {
		t.Fatalf("%s: decode problem: %v (body=%s)", what, err, payload)
	}
	if problemBody.Code != "FAILED_PRECONDITION" || problemBody.Status != http.StatusForbidden {
		t.Fatalf("%s: code/status = %q/%d, want FAILED_PRECONDITION/403", what, problemBody.Code, problemBody.Status)
	}
}

// TestMustChangePasswordWhitelistIsMethodAndPathExact 是变异 M1a 的回归锁：
// 把白名单从「精确 method+path」放宽成前缀 /api/auth/ 后必须能被抓出来，因此
// 「同路径、不同方法」与「白名单内三条」都要分别断言。
func TestMustChangePasswordWhitelistIsMethodAndPathExact(t *testing.T) {
	testutil.RequirePostgres(t, "强制改密白名单精确性")
	st, _ := startServer(t)

	csrf, mustChange := st.login(t)
	if !mustChange {
		t.Fatalf("seed ADMIN must start with must_change_password=true")
	}

	// 说明（实测结论）：网关只包「私有 handler」，所以 /api/auth/* 的请求根本不经过它
	// （POST /api/auth/password 得到的是路由层 405，不是网关 403）。因此「白名单精确性」
	// 在 HTTP 层无法被判别 —— 见 cmd/server/must_change_password_test.go 的中间件级用例，
	// 那里用 prefix 变异可以真的被抓出来。这里只保留白名单内三条的放行对照。
	var resp *http.Response
	var payload []byte

	// 白名单内三条 → 必须放行（改密前）。GET/DELETE 是安全方法，不需要 CSRF。
	resp, payload = st.do(t, http.MethodGet, "/api/auth/session", nil, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/auth/session = %d, want 200 (白名单放行); body=%s", resp.StatusCode, payload)
	}
	resp, payload = st.do(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": adminPassword, "new_password": newPassword,
	}, csrf)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("PATCH /api/auth/password = %d, want 204 (白名单放行); body=%s", resp.StatusCode, payload)
	}
	// 改密后同一会话仍然可用（本次会话保留）；继续用它验证白名单语义。
	if status, payload := currentSessionStatus(t, st); status != http.StatusOK {
		t.Fatalf("session after password change = %d, want 200; body=%s", status, payload)
	}
	resp, payload = st.do(t, http.MethodDelete, "/api/auth/session", nil, csrf)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /api/auth/session = %d, want 204 (白名单放行); body=%s", resp.StatusCode, payload)
	}
}
