package api_test

// G-03（P0）：限流四档（08 §2.1-5）。
//
// 真实二进制 + 真 PostgreSQL + 真中间件（cmd/server/ratelimit.go）：
//   · 认领/教师注册 5r/m（IP，burst 5）—— 同一 IP 共享一个桶；
//   · 普通私有 API 30r/s（IP，burst 60）—— 429 + Retry-After + RATE_LIMITED；
//   · 登录 5r/m 回归（已有 permissions_test.go，这里补跨桶隔离）；
//   · 插件 claim/token 5r/m（IP，burst 15）：应用层桶（W7-R21）；Nginx 30r/s 边缘模板
//     只是叠加的第二层，本文件同时断言两层都在。

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

// TestG03RegistrationRateLimit covers 认领/教师注册 5r/m per IP (burst 5).
func TestG03RegistrationRateLimit(t *testing.T) {
	testutil.RequirePostgres(t, "G-03 注册限流")
	st, _ := startServer(t)
	// 限流用例显式固定客户端 IP：所有请求共用同一个注册桶（真实语义：同一客户端）。
	st.pinClientIP("10.77.10.1")

	claimBody := map[string]any{
		"student_no": "2202506853", "name": "限流学生",
		"username": "w7_rate_claim", "password": "rate-limit-pass-2026",
	}
	statuses := make([]int, 0, 6)
	for i := 0; i < 6; i++ {
		resp, _ := st.do(t, http.MethodPost, "/api/auth/claim-registrations", claimBody, "")
		statuses = append(statuses, resp.StatusCode)
	}
	for i, status := range statuses[:5] {
		if status == http.StatusTooManyRequests {
			t.Fatalf("claim attempt %d = 429 inside burst 5; statuses=%v", i+1, statuses)
		}
	}
	if statuses[5] != http.StatusTooManyRequests {
		t.Fatalf("claim attempt 6 = %d, want 429 (认领 5r/m 未生效); statuses=%v", statuses[5], statuses)
	}

	// 429 语义：Retry-After + application/problem+json + code RATE_LIMITED (ADR-010)。
	resp, payload := st.do(t, http.MethodPost, "/api/auth/claim-registrations", claimBody, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("repeat claim = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("429 missing Retry-After (ADR-010)")
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("429 Content-Type = %q, want application/problem+json", ct)
	}
	problemBody := decodeProblem(t, payload)
	if problemBody["code"] != "RATE_LIMITED" || problemBody["status"] != float64(http.StatusTooManyRequests) {
		t.Errorf("429 code/status = %v/%v, want RATE_LIMITED/429", problemBody["code"], problemBody["status"])
	}

	// 教师注册与认领共享「注册 5r/m per IP」桶：上面的额度耗尽后同 IP 直接 429。
	resp, _ = st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]any{
		"invite_code": "x", "username": "w7_rate_teacher", "name": "限流教师", "password": "rate-limit-pass-2026",
	}, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("teacher registration after exhausting the shared IP bucket = %d, want 429 (08 §2.1-5 同档)", resp.StatusCode)
	}
}

// rateResult captures one concurrent private-API response.
type rateResult struct {
	status     int
	retryAfter string
	ctype      string
	code       string
}

// TestG03PrivateAPIRateLimit covers 普通私有 API 30r/s per IP, burst 60.
func TestG03PrivateAPIRateLimit(t *testing.T) {
	testutil.RequirePostgres(t, "G-03 普通 API 限流")
	st, _ := startServer(t)
	// 限流用例显式固定客户端 IP（burst 必须落在同一个 30r/s 桶里）。
	st.pinClientIP("10.77.10.2")
	// 带真实会话打私有树：be-sec 的私有路由默认登录门在限流层之外，匿名请求会在
	// 进入限流桶之前被 401 拦下；用已登录（仍是强制改密锁定态）的会话才能证明
	// 30r/s 桶本身生效（锁定态的 403 也经过限流层）。
	if _, mustChange := st.login(t); !mustChange {
		t.Fatal("seed ADMIN should still be in must_change_password state for this fixture")
	}

	const attempts = 200
	results := make([]rateResult, attempts)
	var wg sync.WaitGroup
	client := st.client
	client.Timeout = 15 * time.Second
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodGet, st.baseURL+"/api/users", nil)
			if err != nil {
				return
			}
			st.injectClientIP(req)
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			var problemBody struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(body, &problemBody)
			results[index] = rateResult{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After"),
				ctype: resp.Header.Get("Content-Type"), code: problemBody.Code}
		}(i)
	}
	wg.Wait()

	limited, unauthenticated := 0, 0
	for _, r := range results {
		switch r.status {
		case http.StatusTooManyRequests:
			limited++
			if r.retryAfter == "" {
				t.Error("429 missing Retry-After")
			}
			if r.ctype != "application/problem+json" {
				t.Errorf("429 Content-Type = %q, want application/problem+json", r.ctype)
			}
			if r.code != "RATE_LIMITED" {
				t.Errorf("429 code = %q, want RATE_LIMITED", r.code)
			}
		case http.StatusForbidden:
			unauthenticated++ // 强制改密锁定态的 403（限流层已计数）
		}
	}
	if limited == 0 {
		t.Fatalf("200 concurrent private requests produced 0 x 429 (普通 API 30r/s burst 60 未生效); statuses=%v", ratesSummary(results))
	}
	if unauthenticated == 0 {
		t.Fatalf("burst 内请求也全部被限流（burst 60 未生效）; statuses=%v", ratesSummary(results))
	}

	// 登录桶独立：私有 API 桶耗尽后，一次正确登录仍应 200（不是 429）。
	st.resetCookies(t)
	if status, body := st.loginStatus(t, adminUsername, adminPassword); status != http.StatusOK {
		t.Fatalf("login after exhausting the private-API bucket = %d, want 200 (桶相互独立); body=%s", status, body)
	}
}

// TestG03LoginLimitRegression re-pins 登录 5r/m + 跨桶隔离 (08 §2.1-5)。
func TestG03LoginLimitRegression(t *testing.T) {
	testutil.RequirePostgres(t, "G-03 登录限流回归")
	st, _ := startServer(t)
	// 登录 5r/m 是 IP+账号维度：固定 IP 才能打满同一个桶。
	st.pinClientIP("10.77.10.3")

	for i := 0; i < 5; i++ {
		status, _ := st.loginStatus(t, adminUsername, "wrong-password-"+itoa(i))
		if status != http.StatusUnauthorized {
			t.Fatalf("wrong login %d = %d, want 401 inside burst", i+1, status)
		}
	}
	resp, payload := st.do(t, http.MethodPost, "/api/auth/session", map[string]string{
		"username": adminUsername, "password": adminPassword,
	}, "")
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("6th login (correct password) = %d, want 429 (失败也计数); body=%s", resp.StatusCode, payload)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("login 429 missing Retry-After")
	}
	problemBody := decodeProblem(t, payload)
	if problemBody["code"] != "RATE_LIMITED" {
		t.Errorf("login 429 code = %v, want RATE_LIMITED", problemBody["code"])
	}

	// 登录桶耗尽不影响私有 API 桶（匿名 GET 仍是 401，不是 429）。
	status, body := st.requestWithCookieBody(t, nil, http.MethodGet, "/api/users")
	if status != http.StatusUnauthorized {
		t.Errorf("anonymous GET /api/users while login bucket is exhausted = %d, want 401 (桶独立); body=%s", status, body)
	}
}

// TestG03ClientIPIdentityIsolation 锁住测试基建的客户端身份语义（W7-02 合跑稳定）：
//
//	· 默认每请求唯一 X-Forwarded-For → 互不共享 30r/s 桶（150 并发 0×429）；
//	· pinClientIP 固定同一 IP → 真正共享一个桶（150 并发必然出现 429）。
//
// 该用例是「权限矩阵不再因共享 IP 被误限」的确定性回归证据；合跑时它自己也走独立 IP。
func TestG03ClientIPIdentityIsolation(t *testing.T) {
	testutil.RequirePostgres(t, "G-03 客户端 IP 身份隔离")
	st, _ := startServer(t)
	// 私有树需要会话（锁定态 403 也经过限流层，非 429 即可）。
	if _, mustChange := st.login(t); !mustChange {
		t.Fatal("seed ADMIN should still be in must_change_password state for this fixture")
	}
	st.client.Timeout = 15 * time.Second

	burst := func(attempts int) []rateResult {
		t.Helper()
		results := make([]rateResult, attempts)
		var wg sync.WaitGroup
		for i := 0; i < attempts; i++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				req, err := http.NewRequest(http.MethodGet, st.baseURL+"/api/users", nil)
				if err != nil {
					return
				}
				st.injectClientIP(req)
				resp, err := st.client.Do(req)
				if err != nil {
					return
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				var problemBody struct {
					Code string `json:"code"`
				}
				_ = json.Unmarshal(body, &problemBody)
				results[index] = rateResult{status: resp.StatusCode, retryAfter: resp.Header.Get("Retry-After"),
					ctype: resp.Header.Get("Content-Type"), code: problemBody.Code}
			}(i)
		}
		wg.Wait()
		return results
	}

	const attempts = 150
	unique := burst(attempts)
	for _, result := range unique {
		if result.status == http.StatusTooManyRequests {
			t.Fatalf("唯一 X-Forwarded-For 的独立客户端被误限：150 并发出现 429（%v），"+
				"每个请求必须落在自己的桶里", result)
		}
	}

	st.pinClientIP("10.77.99.9")
	shared := burst(attempts)
	limited := 0
	for _, result := range shared {
		if result.status == http.StatusTooManyRequests {
			limited++
			if result.retryAfter == "" || result.ctype != "application/problem+json" || result.code != "RATE_LIMITED" {
				t.Errorf("429 语义不完整：Retry-After=%q Content-Type=%q code=%q", result.retryAfter, result.ctype, result.code)
			}
		}
	}
	if limited == 0 {
		t.Fatalf("固定同一 IP 的 150 并发 0×429：pinClientIP 没有把客户端并入同一个桶；statuses=%v",
			ratesSummary(shared))
	}
}

// TestG03PluginClaimTokenRateLimit covers 插件 claim/token 5r/m per IP + burst 15
// (08 §2.1-5 / I-132, W7-R21)：应用层桶，Nginx 30r/s 只是叠加的第二层。
func TestG03PluginClaimTokenRateLimit(t *testing.T) {
	testutil.RequirePostgres(t, "G-03 插件 claim/token 限流")
	st, _ := startServer(t)
	st.pinClientIP("10.77.20.1") // 插件桶按 IP 建桶：固定同一客户端才能打满

	claimBody := map[string]any{"claim_code": "w7-rate-limit-claim"}

	// burst 15：前 15 次进入业务层（4xx 也算，限流在鉴权/业务之前），第 16 次 429。
	for attempt := 1; attempt <= 15; attempt++ {
		resp, payload := st.pluginPost(t, "/api/plugin/claims", claimBody)
		if resp.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("plugin claims 第 %d 次 = 429，burst 15 未生效; body=%s", attempt, payload)
		}
	}
	resp, payload := st.pluginPost(t, "/api/plugin/claims", claimBody)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("plugin claims 第 16 次 = %d，want 429（应用层 5r/m burst 15 未生效）; body=%s",
			resp.StatusCode, payload)
	}
	requireRateLimited(t, resp, payload, "plugin claims 第 16 次")

	// claims 与 tokens 同属「插件凭据交换」一档：同一 IP 共享一个桶。
	resp, _ = st.pluginPost(t, "/api/plugin/tokens", map[string]any{
		"code": "w7-rate-limit-code", "verifier": strings.Repeat("a", 43)})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("plugin tokens 在 claims 打满同 IP 桶后 = %d，want 429（08 §2.1-5 同档）", resp.StatusCode)
	}

	// 换客户端 IP 立即恢复：按 IP 建桶，不是全局熔断。
	st.pinClientIP("10.77.20.2")
	if resp, payload := st.pluginPost(t, "/api/plugin/claims", claimBody); resp.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("换一个 X-Forwarded-For 后仍是 429（桶没有按 IP 隔离）; body=%s", payload)
	}

	// 与登录桶互不影响（同 IP 两个方向都验证）。
	st.pinClientIP("10.77.20.1")
	if status, body := st.loginStatus(t, adminUsername, adminPassword); status != http.StatusOK {
		t.Fatalf("插件桶打满后同 IP 登录 = %d，want 200（桶相互独立）; body=%s", status, body)
	}
	// 登录成功会种下会话 Cookie；后续 POST 没有 X-CSRF-Token 会被 CSRF 双提交拦成 403，
	// 那不是本用例要验证的登录桶。先清 Cookie 再打登录桶。
	st.resetCookies(t)
	st.pinClientIP("10.77.20.3")
	for i := 0; i < 5; i++ {
		if status, _ := st.loginStatus(t, adminUsername, "wrong-plugin-"+itoa(i)); status != http.StatusUnauthorized {
			t.Fatalf("wrong login %d = %d, want 401 inside burst", i+1, status)
		}
	}
	if status, _ := st.loginStatus(t, adminUsername, adminPassword); status != http.StatusTooManyRequests {
		t.Fatalf("6th login = %d, want 429（登录桶打满）", status)
	}
	if resp, payload := st.pluginPost(t, "/api/plugin/claims", claimBody); resp.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("登录桶打满后同 IP 的插件请求 = 429（桶相互独立被破坏）; body=%s", payload)
	}

	// 静态配置证据（不是运行验证）：Nginx 边缘模板同样保留 plugin 5r/m + burst 15，
	// 应用层桶是叠加而不是替代（08 §2.1-5 边缘 + 应用两层）。
	raw, err := readRepoFile(t, "deploy/nginx/algo-locations.conf.tpl")
	if err != nil {
		t.Fatalf("read nginx template: %v", err)
	}
	for _, want := range []string{"zone=algo_plugin burst=15", "zone=algo_api burst=60", "zone=algo_login burst=5"} {
		if !strings.Contains(raw, want) {
			t.Errorf("nginx template missing %q (static evidence only)", want)
		}
	}
}

// pluginPost posts a plugin-credential request with the protocol header the public
// tree requires (the version gate sits INSIDE limits.auth, so a request counts even
// when the gate would reject it — verified implicitly by the burst loop above).
func (s *stack) pluginPost(t *testing.T, path string, body map[string]any) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.baseURL+path, jsonBody(t, body))
	if err != nil {
		t.Fatalf("build plugin request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Plugin-Protocol-Version", "1")
	s.injectClientIP(req)
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read POST %s: %v", path, err)
	}
	return resp, payload
}

// requireRateLimited asserts the 429 contract: Retry-After + problem+json + RATE_LIMITED (ADR-010).
func requireRateLimited(t *testing.T, resp *http.Response, payload []byte, what string) {
	t.Helper()
	if resp.Header.Get("Retry-After") == "" {
		t.Errorf("%s 429 missing Retry-After (ADR-010)", what)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("%s 429 Content-Type = %q, want application/problem+json", what, ct)
	}
	problemBody := decodeProblem(t, payload)
	if problemBody["code"] != "RATE_LIMITED" || problemBody["status"] != float64(http.StatusTooManyRequests) {
		t.Errorf("%s 429 code/status = %v/%v, want RATE_LIMITED/429", what, problemBody["code"], problemBody["status"])
	}
}

// decodeProblem decodes a problem+json body into a generic map.
func decodeProblem(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode problem: %v (%s)", err, payload)
	}
	return body
}

// readRepoFile reads a repository-relative file for static evidence.
func readRepoFile(t *testing.T, rel string) (string, error) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(t), filepath.FromSlash(rel)))
	return string(raw), err
}

// ratesSummary summarises concurrent results for failure messages.
func ratesSummary(results []rateResult) []int {
	counts := map[int]int{}
	for _, r := range results {
		counts[r.status]++
	}
	out := make([]int, 0, len(counts))
	for status, count := range counts {
		for i := 0; i < count; i++ {
			out = append(out, status)
		}
	}
	return out
}
