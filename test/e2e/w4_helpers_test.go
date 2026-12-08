//go:build integration

package e2e_test

// W4-13 端到端验收（切片 C3）：两条业务链路在**真实 HTTP 栈**上跑通。
//
// 栈形态（与 test/server、test/api 同一套办法，不是自造的假中间件）：
//   · 真 PostgreSQL：testutil.NewTestDatabase 建一次性 algo_test_* 库，测试结束即 DROP；
//   · 真迁移 + 真组合根：testutil.Binary 构建 cmd/server，MigrateDatabase 跑 migrate 子命令，
//     然后以 serve 子进程起服务（真 scs 会话 / 真 session_version / 真 CSRF / 真 problem+json /
//     真 30r/s 限流），测试只通过 Cookie 会话 + X-CSRF-Token 访问 /api；
//   · 真判定：任务完成度由 TASK 的 Judge→OJD TaskJudgeSource 读 ojdata.solved_problems /
//     ojdata.submissions；本测试用 SQL 直接写这两张事实表（真实抓取链路不参与 W4，08 §2.11-2）；
//   · 真统计：团队统计 GET /api/teams/{id}/statistics 与排行榜 GET /api/rankings?scope=TEAM
//     都走 OJD 读模型，本测试断言两者同源一致（08 §1 team_stats / ranking 同一口径）。
//
// 链路①（08 §2.11 / §6-3）见 w4_task_chain_test.go；
// 链路②（08 §2.12 / §6-8）见 w4_team_chain_test.go；夹具与 SQL 事实见 w4_fixture_test.go。
//
// 运行（必须显式给 DSN；没有 DSN 时整包 skip，PR 档无数据库，04 §9）：
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -tags=integration ./test/e2e/ -run TestW4 -count=1 -v
//
// 环境纪律：DSN 必须指向一次性容器（15433），测试只建/删 algo_test_* 库（testutil 护栏）。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"jufe-algo/test/contractkit"
	"jufe-algo/test/testutil"
)

// ---------------------------------------------------------------------------
// 真栈：cmd/server serve 子进程 + 每用户 Cookie 会话客户端
// ---------------------------------------------------------------------------

type w4Stack struct {
	t       *testing.T
	baseURL string
	out     *lockedBuffer
}

// startW4Stack 以 serve 子进程起真实组合根（真 session/CSRF/problem 编码/限流）。
//
// 只传 DATABASE_URL 与监听地址；APP_ENV=dev + DATA_DIR=t.TempDir() 满足配置校验，
// LOG_LEVEL=warn 让失败时的输出更聚焦。启动就绪用 healthz 200 判定（H §8）。
func startW4Stack(t *testing.T, dsn string) *w4Stack {
	t.Helper()
	root := testutil.ModuleRoot(t)
	bin := testutil.Binary(t)
	httpAddr := freeW4Addr(t)
	metricsAddr := freeW4Addr(t)
	out := &lockedBuffer{}

	cmd := exec.Command(bin, "serve")
	cmd.Dir = root
	cmd.Env = testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"HTTP_ADDR="+httpAddr,
		"METRICS_ADDR="+metricsAddr,
		"APP_ENV=dev",
		"DATA_DIR="+t.TempDir(),
		"LOG_LEVEL=warn",
	)
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
		}
	})

	baseURL := "http://" + httpAddr
	if err := testutil.WaitForHTTP(baseURL+"/healthz", http.StatusOK, 30*time.Second); err != nil {
		t.Fatalf("serve 未在 30s 内就绪: %v\n--- serve 输出 ---\n%s", err, out.String())
	}
	return &w4Stack{t: t, baseURL: baseURL, out: out}
}

// freeW4Addr 预留一个空闲 loopback 端口（与 test/server 同法，不写死端口）。
func freeW4Addr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return addr
}

// w4Client 是一个用户的浏览器会话：独立 cookie jar + 自己的 CSRF token。
type w4Client struct {
	t       *testing.T
	baseURL string
	client  *http.Client
	label   string
}

func (s *w4Stack) newClient(label string) *w4Client {
	s.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatalf("cookie jar: %v", err)
	}
	return &w4Client{
		t: s.t, baseURL: s.baseURL, label: label,
		client: &http.Client{Jar: jar, Timeout: 20 * time.Second},
	}
}

// login 走真实 POST /api/auth/session，返回 CSRF token（后续不安全方法必须携带）。
//
// 同时断言 must_change_password=false：夹具账号必须绕过强制改密网关，
// 否则后面所有私有请求都会是 403 FAILED_PRECONDITION（那会让测试掩盖真正的缺陷）。
func (c *w4Client) login(username, password string) string {
	c.t.Helper()
	status, _, payload := c.request(http.MethodPost, "/api/auth/session", map[string]string{
		"username": username, "password": password,
	}, "")
	if status != http.StatusOK {
		c.t.Fatalf("[%s] 登录 %s = %d, want 200; body=%s", c.label, username, status, payload)
	}
	var session struct {
		CSRFToken        string `json:"csrf_token"`
		MustChangePasswd bool   `json:"must_change_password"`
	}
	if err := json.Unmarshal(payload, &session); err != nil {
		c.t.Fatalf("[%s] decode login: %v (%s)", c.label, err, payload)
	}
	if session.CSRFToken == "" {
		c.t.Fatalf("[%s] 登录返回空 csrf_token（双提交 token 是 CSRF 防护的一半，00 §5.4）", c.label)
	}
	if session.MustChangePasswd {
		c.t.Fatalf("[%s] 夹具账号必须已设置 password_changed_at，否则私有接口会被强制改密网关 403", c.label)
	}
	return session.CSRFToken
}

// request 发一个 JSON 请求；csrf 非空时带 X-CSRF-Token（不安全方法的双提交）。
func (c *w4Client) request(method, path string, body any, csrf string) (int, http.Header, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			c.t.Fatalf("[%s] marshal %s %s: %v", c.label, method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.baseURL+path, reader)
	if err != nil {
		c.t.Fatalf("[%s] build %s %s: %v", c.label, method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatalf("[%s] %s %s: %v", c.label, method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatalf("[%s] read %s %s: %v", c.label, method, path, err)
	}
	return resp.StatusCode, resp.Header, payload
}

// lockedBuffer 收集 serve 输出用于失败诊断（读写都可能并发，必须加锁）。
type lockedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 64 << 10
	if len(b.buf) < limit {
		remaining := limit - len(b.buf)
		if len(p) > remaining {
			p = p[:remaining]
		}
		b.buf = append(b.buf, p...)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(append([]byte(nil), b.buf...))
}

// ---------------------------------------------------------------------------
// 断言与 HTTP 小工具
// ---------------------------------------------------------------------------

func requireW4Status(t *testing.T, status int, payload []byte, want int, what string) {
	t.Helper()
	if status != want {
		t.Fatalf("%s = %d, want %d; body=%s", what, status, want, payload)
	}
}

func requireW4Equal[T comparable](t *testing.T, got, want T, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func requireW4Percent(t *testing.T, got, want float64, what string) {
	t.Helper()
	if got < want-0.05 || got > want+0.05 {
		t.Fatalf("%s = %v, want %v (±0.05)", what, got, want)
	}
}

func decodeW4JSON[T any](t *testing.T, payload []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode JSON: %v; body=%s", err, payload)
	}
	return out
}

// w4MustStatus 发请求并要求 200，返回响应体。
func w4MustStatus(t *testing.T, client *w4Client, method, path string, body any, csrf string) []byte {
	t.Helper()
	status, _, payload := client.request(method, path, body, csrf)
	requireW4Status(t, status, payload, http.StatusOK, method+" "+path)
	return payload
}

// w4MustOK 发一个无 body 的请求，要求 200，并把响应头/响应体交给 schema 校验。
func w4MustOK(t *testing.T, client *w4Client, method, path string) (http.Header, []byte) {
	t.Helper()
	status, headers, payload := client.request(method, path, nil, "")
	requireW4Status(t, status, payload, http.StatusOK, method+" "+path)
	return headers, payload
}

// ---------------------------------------------------------------------------
// OpenAPI 运行期 schema 校验（W4-09 / P2-6）
//
// 契约测试（test/contract）只校验平台层响应；本层把**两条 e2e 链路的真实响应**
// 交给同一套 kin-openapi 基座（test/contractkit）：加载 api/openapi/root.yaml +
// 外部 $ref，按 operationId + 状态码找响应 schema，用 VisitJSON 校验（additionalProperties、
// required、enum、format 全生效）。失败信息带 method/path/operationId/违规路径 + 响应体。
// ---------------------------------------------------------------------------

var (
	w4SpecOnce sync.Once
	w4SpecDoc  *openapi3.T
	w4SpecErr  error
)

// w4OpenAPISpec 懒加载并缓存合并后的契约（多个用例共享，加载/校验只做一次）。
func w4OpenAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	w4SpecOnce.Do(func() {
		w4SpecDoc, w4SpecErr = contractkit.LoadSpec()
	})
	if w4SpecErr != nil {
		t.Fatalf("load OpenAPI spec (api/openapi/root.yaml): %v", w4SpecErr)
	}
	return w4SpecDoc
}

// assertW4Schema 校验一条真实响应符合 OpenAPI 契约（operationId + status 定位响应 schema）。
//
// 失败时打印 operationId/方法/路径/违规路径（contractkit 的错误已含）以及完整响应体，
// 便于定位是服务端多/少/错字段，还是 e2e 断言的假设有误。
func assertW4Schema(t *testing.T, operationID string, status int, header http.Header, body []byte) {
	t.Helper()
	if err := contractkit.CheckResponse(w4OpenAPISpec(t), operationID, status, header, body); err != nil {
		t.Fatalf("OpenAPI schema violation [%s]: %v\n--- response body ---\n%s", operationID, err, body)
	}
}

// w4RequireProblem 断言 problem+json 错误契约（状态码 + code + Content-Type，00 §5.1 #2）。
func w4RequireProblem(t *testing.T, client *w4Client, method, path string, body any, csrf string,
	wantStatus int, wantCode string) {
	t.Helper()
	status, headers, payload := client.request(method, path, body, csrf)
	if status != wantStatus {
		t.Fatalf("[%s] %s %s = %d, want %d; body=%s", client.label, method, path, status, wantStatus, payload)
	}
	if ct := headers.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("[%s] %s %s Content-Type = %q, want application/problem+json", client.label, method, path, ct)
	}
	var problem struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(payload, &problem); err != nil {
		t.Fatalf("[%s] decode problem: %v (%s)", client.label, err, payload)
	}
	if problem.Code != wantCode || problem.Status != wantStatus {
		t.Fatalf("[%s] %s %s problem = %s/%d, want %s/%d; body=%s",
			client.label, method, path, problem.Code, problem.Status, wantCode, wantStatus, payload)
	}
}

func w4ItemOfType(t *testing.T, task taskJSON, itemType string) taskItem {
	t.Helper()
	for _, item := range task.Items {
		if item.Type == itemType {
			return item
		}
	}
	t.Fatalf("任务缺少 %s 题项: %+v", itemType, task.Items)
	return taskItem{}
}

func w4FindTask(t *testing.T, tasks []taskJSON, taskID string) taskJSON {
	t.Helper()
	for _, task := range tasks {
		if task.ID == taskID {
			return task
		}
	}
	t.Fatalf("任务 %s 不在列表里: %+v", taskID, tasks)
	return taskJSON{}
}

func w4MemberRow(t *testing.T, progress progressJSON, userID string) progressMember {
	t.Helper()
	for _, member := range progress.Members {
		if member.UserID == userID {
			return member
		}
	}
	t.Fatalf("progress 缺少成员 %s: %+v", userID, progress.Members)
	return progressMember{}
}

func w4Cell(t *testing.T, member progressMember, itemID string) progressItem {
	t.Helper()
	for _, item := range member.Items {
		if item.ItemID == itemID {
			return item
		}
	}
	t.Fatalf("成员 %s 缺少题项 %s 的明细", member.UserID, itemID)
	return progressItem{}
}

func w4ItemStat(t *testing.T, statistics statisticsJSON, itemID string) itemStat {
	t.Helper()
	for _, item := range statistics.Items {
		if item.ItemID == itemID {
			return item
		}
	}
	t.Fatalf("statistics 缺少题项 %s: %+v", itemID, statistics.Items)
	return itemStat{}
}

func w4FindSummary(t *testing.T, rows []targetSummaryJSON, taskID string) targetSummaryJSON {
	t.Helper()
	for _, row := range rows {
		if row.TaskID == taskID {
			return row
		}
	}
	t.Fatalf("target-summary 缺少任务 %s: %+v", taskID, rows)
	return targetSummaryJSON{}
}

func w4IntPtr(value int) *int { return &value }

// payloadString 让失败信息更可读（不参与断言逻辑）。
func payloadString(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%+v", value)
	}
	return string(raw)
}
