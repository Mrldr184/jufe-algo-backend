//go:build integration

package e2e_test

// W3e-07 端到端验收（W3e 切片）：插件同步 → OJD 统计 → 排行榜，在**真实组合根**上跑通。
//
// 栈形态直接复用 W4 搭好的 e2e harness（w4_helpers_test.go / w4_fixture_test.go）：
//   - 真 PostgreSQL：testutil.NewTestDatabase 建一次性 algo_test_* 库，测试结束即 DROP；
//   - 真迁移 + 真组合根：cmd/server migrate 子命令 + serve 子进程（真 scs 会话 / CSRF /
//     problem+json / /api/plugin/* 协议版本闸门）；
//   - 管理员用**正式 seed 子命令**创建（serve 启动要求至少一个 ADMIN，《用户与登录》），
//     学生按 W4 fixture 的方式写 ACTIVE + password_changed_at（绕开强制改密网关）。
//
// 链路（《数据从哪里来》  ；《数据长什么样》；public.yaml 插件契约）：
//   学生登录 → POST /api/plugin-authorizations（PKCE S256，43 字符 verifier/challenge）
//   → POST /api/plugin/claims（公开，claim_code 换一次性 code）
//   → POST /api/plugin/tokens（code+verifier 换 90 天 device token）
//   → POST /api/plugin/sync-sessions（X-Plugin-Token，201+Location）
//   → 两页真实记录 + digest（I-166 字节布局）→ GET 会话状态 DONE / remote_end
//   → ojdata.submissions 精确行集（零合成、零汇总表；已解决题数由视图 v_solved_problems 现算）
//   → GET 个人统计 / 热力图 / 平台统计；GET /api/rankings（CAREER）看到该学生。
//
// 黄金值全部从本文件写入的 6 条记录推导：
//   · P1001 AC（1001）、P1002 AC（1005，前一条 WA）、P1003 AC（1006，前一条 TLE）；
//     另有 1002 WA、1003 TLE、1004（P1001 重复 AC）。
//   · 生涯（CAREER）三数：已解决题数 3 / AC 次数 4 / 提交次数 6；
//   · 本周（WEEK）三数：3 / 4 / 6（插件只写流水平台，力扣不参与窗口）；
//   · 平台统计：洛谷已绑定 → bound=true 且三数 3/4/6；其余平台未绑定 → null。
//   · 今日热力图：SUBMIT=6、AC=3（AC 模式是去重题数，不是 AC 提交次数）。
//
// 运行（必须显式给 DSN；没有 DSN 时整包 skip，PR 档无数据库，《测试怎么做》）：
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -tags=integration ./test/e2e/ -run TestW3 -count=1 -v

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/test/testutil"
)

const (
	// 一次性测试库夹具（Argon2id 与生产一致；gitleaks 行内豁免，均非真实凭据）。
	w3StudentUsername = "w3_plugin_student"
	w3StudentPassword = "w3-e2e-Passw0rd-2026" //gitleaks:allow 测试夹具
	w3AdminUsername   = "w3_admin"
	w3AdminPassword   = "w3-e2e-Admin-Passw0rd-2026" //gitleaks:allow 测试夹具

	w3ProtocolVersion = "1"
	w3PluginPlatform  = "LUOGU"
)

// ===========================================================================
// 链路本体
// ===========================================================================

func TestW3PluginChain(t *testing.T) {
	dsn, conn := newW4Database(t)

	// ---- 段 0：seed 管理员（正式子命令）+ 学生（W4 fixture 口径）---------------
	w3SeedAdmin(t, dsn)
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM iam.users
		WHERE username = $1 AND role = 'ADMIN' AND status = 'ACTIVE' AND deleted_at IS NULL`,
		w3AdminUsername), 1, "DB 事实：正式 seed 子命令创建了 1 个 ACTIVE ADMIN（serve 启动前置）")
	studentID := w3SeedStudent(t, conn)

	stack := startW4Stack(t, dsn)
	student := stack.newClient("w3-plugin-student")
	studentCSRF := student.login(w3StudentUsername, w3StudentPassword)

	// 数据新鲜度（《任务》）：全站从未成功同步时任务页 data_synced_at 必须为 null
	// （不能用「空字符串 / 1970」冒充有水位）。
	noSyncTasks := decodeW4JSON[tasksPageJSON](t, w4MustStatus(t, student, http.MethodGet, "/api/tasks", nil, ""))
	if noSyncTasks.DataSyncedAt != nil {
		t.Fatalf("从未成功同步时 data_synced_at 必须为 null，got=%v", noSyncTasks.DataSyncedAt)
	}

	// 6 条记录共用一个提交时刻：都落在「今天/本周」窗口内（见 w3SubmissionInstant 的边界处理）。
	now := time.Now()
	base := w3SubmissionInstant(now)
	weekStart := w4WeekStart(now)
	weekInWindow := !base.Before(weekStart) && base.Before(now)
	today := w3ShanghaiDate(now)

	// ---- 段 1：学生创建插件授权（Session+CSRF；PKCE S256，43 字符）-------------
	verifier, challenge := w3NewPKCE(t)
	status, headers, payload := student.request(http.MethodPost, "/api/plugin-authorizations",
		map[string]any{
			"platform":       w3PluginPlatform,
			"code_challenge": challenge,
			"client_kind":    "userscript",
			"client_version": "w3-e2e",
		}, studentCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/plugin-authorizations")
	grant := decodeW4JSON[w3PluginGrant](t, payload)
	if grant.ID == "" || grant.Platform != w3PluginPlatform {
		t.Fatalf("授权发放结果形态错误: %+v", grant)
	}
	requireW4Equal(t, headers.Get("Location"), "/api/plugin-authorizations/"+grant.ID,
		"201 Location 指向授权记录（private.yaml）")
	if !strings.Contains(grant.AuthorizationURL, "/plugin/authorize") ||
		!strings.Contains(grant.AuthorizationURL, grant.ID) {
		t.Fatalf("authorization_url = %q，want 授权页路径 /plugin/authorize 且带授权 id（《数据从哪里来》）",
			grant.AuthorizationURL)
	}
	if len(grant.ClaimCode) < 16 {
		t.Fatalf("claim_code = %q，长度不足（public ClaimRequest minLength=16）", grant.ClaimCode)
	}
	if grant.ClaimCodeExpiresAt.Before(now) || grant.ClaimCodeExpiresAt.After(now.Add(3*time.Minute)) {
		t.Fatalf("claim_code_expires_at = %v，want 约 2 分钟 TTL（《数据从哪里来》）", grant.ClaimCodeExpiresAt)
	}

	// 列表不含任何凭据（《数据从哪里来》：claim_code/token 只在各自响应出现一次）。
	listPayload := w4MustStatus(t, student, http.MethodGet, "/api/plugin-authorizations", nil, "")
	list := decodeW4JSON[w3AuthorizationList](t, listPayload)
	requireW4Equal(t, len(list.Items), 1, "GET /api/plugin-authorizations 行数")
	requireW4Equal(t, list.Items[0].Status, "PENDING", "刚创建的授权状态")
	requireW4Equal(t, list.Items[0].Scope, "oj.sync", "授权 scope 固定 oj.sync")
	w3RequireNoSecret(t, listPayload, "授权列表", grant.ClaimCode)

	// ---- 段 2：协议版本闸门（组合根 cmd/server 的 /api/plugin/* 精确路径）------
	//
	// 闸门在鉴权/业务之前（cmd/server/plugin_protocol_gate.go）：缺 Header → 426，
	// 低于最低版本 1 → 426。这里在 claim 上验证，不消耗 claim_code（闸门先拒绝）。
	bare := &http.Client{Timeout: 20 * time.Second}
	claimBody := map[string]any{"claim_code": grant.ClaimCode}
	status, hdrs, body := w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/claims", claimBody, nil)
	w3RequireProblem(t, status, hdrs, body, http.StatusUpgradeRequired, "UPGRADE_REQUIRED",
		"缺失 X-Plugin-Protocol-Version")
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/claims", claimBody,
		map[string]string{"X-Plugin-Protocol-Version": "0"})
	w3RequireProblem(t, status, hdrs, body, http.StatusUpgradeRequired, "UPGRADE_REQUIRED",
		"协议版本低于最低版本 1")

	// ---- 段 3：claim_code → 一次性 code（公开接口，不读 Cookie）---------------
	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/claims",
		claimBody, w3PluginHeaders(nil))
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/plugin/claims")
	claim := decodeW4JSON[w3PluginClaim](t, payload)
	if claim.PluginCode == "" || claim.PluginCode == grant.ClaimCode {
		t.Fatalf("plugin_code 必须非空且不等于 claim_code")
	}
	requireW4Equal(t, claim.ChallengeMethod, "S256", "challenge_method 固定 S256")
	if claim.ExpiresAt.Before(now) || claim.ExpiresAt.After(now.Add(3*time.Minute)) {
		t.Fatalf("plugin_code expires_at = %v，want 约 2 分钟 TTL（《数据从哪里来》）", claim.ExpiresAt)
	}

	// 一次性：同一 claim_code 再领取 → 409 ALREADY_EXISTS（《数据从哪里来》）。
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/claims",
		claimBody, w3PluginHeaders(nil))
	w3RequireProblem(t, status, hdrs, body, http.StatusConflict, "ALREADY_EXISTS", "claim_code 重复领取")

	// ---- 段 4：PKCE 交换 device token ---------------------------------------
	// 先用不匹配的 verifier 证明挑战校验生效且不消费 code，再用正确 verifier 换 token。
	_, wrongVerifier := w3NewPKCE(t)
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/tokens",
		map[string]any{"code": claim.PluginCode, "code_verifier": wrongVerifier}, w3PluginHeaders(nil))
	w3RequireProblem(t, status, hdrs, body, http.StatusUnprocessableEntity, "UNPROCESSABLE",
		"PKCE verifier 不匹配（code 不得被消费）")

	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/tokens",
		map[string]any{"code": claim.PluginCode, "code_verifier": verifier}, w3PluginHeaders(nil))
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/plugin/tokens")
	deviceToken := decodeW4JSON[w3PluginToken](t, payload)
	if deviceToken.Token == "" || deviceToken.Token == claim.PluginCode {
		t.Fatalf("device token 必须非空且不同于一次性 code")
	}
	requireW4Equal(t, deviceToken.Scope, "oj.sync", "token scope")
	if ttl := deviceToken.ExpiresAt.Sub(now); ttl < 89*24*time.Hour || ttl > 91*24*time.Hour {
		t.Fatalf("device token 有效期 = %v，want 90 天（《数据从哪里来》）", ttl)
	}

	// 换取后授权变 ACTIVE；列表仍不得回显 token 明文。
	listPayload = w4MustStatus(t, student, http.MethodGet, "/api/plugin-authorizations", nil, "")
	list = decodeW4JSON[w3AuthorizationList](t, listPayload)
	requireW4Equal(t, list.Items[0].Status, "ACTIVE", "token 交换后授权状态")
	w3RequireNoSecret(t, listPayload, "token 交换后的授权列表", deviceToken.Token)

	// ---- 段 5：同步会话鉴权负例（401）+ 新建 201+Location --------------------
	createBody := w3SyncCreateRequest{
		Platform: w3PluginPlatform, RequestID: "w3-e2e-request-0001",
		PerPage: 20, RemoteCount: 6,
	}
	// 缺 X-Plugin-Token 由生成层按契约 required 判 400（不是 401）：关键是不得回落 Cookie 身份。
	// 生成层 Header 绑定错误经组合根的 StdHTTPServerOptions.ErrorHandlerFunc 映射为 problem+json。
	status, hdrs, body = w3Do(t, student.client, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions", createBody, w3PluginHeaders(nil))
	w3RequireProblem(t, status, hdrs, body, http.StatusBadRequest, "INVALID_ARGUMENT",
		"只有 Session Cookie、没有 X-Plugin-Token（Cookie 不得作为插件凭据）")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM oj.plugin_sync_sessions WHERE user_id = $1::uuid`,
		studentID), 0, "缺 Header 的请求不得创建同步会话（Cookie 不是插件凭据）")
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/sync-sessions",
		createBody, w3PluginHeaders(map[string]string{"X-Plugin-Token": "w3-not-a-device-token"}))
	w3RequireProblem(t, status, hdrs, body, http.StatusUnauthorized, "UNAUTHENTICATED", "错误 device token")

	status, headers, payload = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/sync-sessions",
		createBody, w3PluginHeaders(map[string]string{"X-Plugin-Token": deviceToken.Token}))
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/plugin/sync-sessions")
	session := decodeW4JSON[w3SyncSession](t, payload)
	requireW4Equal(t, headers.Get("Location"), "/api/plugin/sync-sessions/"+session.SessionID,
		"201 Location 指向会话状态地址")
	requireW4Equal(t, session.ExpectedPage, 1, "新会话 expected_page")
	if session.PageDelaySeconds < 1 {
		t.Fatalf("page_delay_seconds = %d，want ≥1（《数据从哪里来》 旧脚本据此节流）", session.PageDelaySeconds)
	}
	if session.Limits.PerPage != 20 || session.Limits.MaxPages != 500 || session.Limits.MaxRecords != 10000 {
		t.Fatalf("洛谷会话上限 = %+v，want 20/500/10000（《数据从哪里来》）", session.Limits)
	}
	if ttl := session.ExpiresAt.Sub(now); ttl < 25*time.Minute || ttl > 35*time.Minute {
		t.Fatalf("会话有效期 = %v，want 30 分钟（《数据从哪里来》）", ttl)
	}

	// 同 request_id 重放 → 200、同一会话、会话 token 轮换（明文只发一次）。
	status, replayHeaders, payload := w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions", createBody, w3PluginHeaders(
			map[string]string{"X-Plugin-Token": deviceToken.Token}))
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/plugin/sync-sessions（重放）")
	replay := decodeW4JSON[w3SyncSession](t, payload)
	requireW4Equal(t, replay.SessionID, session.SessionID, "重放必须返回同一会话")
	if replay.SessionToken == session.SessionToken {
		t.Fatal("重放必须轮换 session token（明文只在本次响应）")
	}
	requireW4Equal(t, replayHeaders.Get("Location"), "", "200 重放不应带 Location")
	sessionToken := replay.SessionToken

	// 错误 session token 的分页请求 → 401（device token / session token 严格分离）。
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions/"+session.SessionID+"/pages",
		map[string]any{"page": 1, "records": []any{}, "digest": strings.Repeat("0", 64), "has_next": true},
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": "w3-not-a-session-token"}))
	w3RequireProblem(t, status, hdrs, body, http.StatusUnauthorized, "UNAUTHENTICATED", "错误 session token")

	// ---- 段 6：两页真实记录（AC/WA/TLE；digest 按 I-166 独立计算）-----------
	pageOne := []w3SyncRecord{
		{ExternalSubmitID: "w3-luogu-1001", ProblemKey: "P1001", ProblemName: "A+B Problem", Verdict: "AC", Language: "C++17", SubmittedAt: base},
		{ExternalSubmitID: "w3-luogu-1002", ProblemKey: "P1002", ProblemName: "WA 示例", Verdict: "WRONG_ANSWER", Language: "C++17", SubmittedAt: base},
		{ExternalSubmitID: "w3-luogu-1003", ProblemKey: "P1003", ProblemName: "TLE 示例", Verdict: "TIME_LIMIT_EXCEEDED", Language: "C++17", SubmittedAt: base},
		{ExternalSubmitID: "w3-luogu-1004", ProblemKey: "P1001", ProblemName: "A+B Problem", Verdict: "AC", Language: "C++17", SubmittedAt: base},
	}
	pageTwo := []w3SyncRecord{
		{ExternalSubmitID: "w3-luogu-1005", ProblemKey: "P1002", ProblemName: "WA 示例", Verdict: "AC", Language: "C++17", SubmittedAt: base},
		{ExternalSubmitID: "w3-luogu-1006", ProblemKey: "P1003", ProblemName: "TLE 示例", Verdict: "AC", Language: "C++17", SubmittedAt: base},
	}
	checkpointOne, checkpointTwo := "w3-checkpoint-1", "w3-checkpoint-2"

	firstPageBody := map[string]any{
		"page": 1, "records": pageOne, "digest": w3PageDigest(pageOne),
		"has_next": true, "checkpoint": checkpointOne,
	}
	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions/"+session.SessionID+"/pages", firstPageBody,
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	requireW4Status(t, status, payload, http.StatusOK, "POST pages（第 1 页）")
	firstReceipt := decodeW4JSON[w3PageReceipt](t, payload)
	requireW4Equal(t, firstReceipt.Page, 1, "回执 page")
	requireW4Equal(t, firstReceipt.Accepted, 4, "第 1 页落库 4 条真实记录")
	requireW4Equal(t, firstReceipt.Duplicated, false, "首报不是重复页")
	requireW4Equal(t, firstReceipt.Completed, false, "has_next=true 不完成")
	requireW4Equal(t, firstReceipt.NextExpectedPage, 2, "回执 next_expected_page")
	if firstReceipt.Checkpoint == nil || *firstReceipt.Checkpoint != checkpointOne {
		t.Fatalf("第 1 页回执 checkpoint = %v，want %q", firstReceipt.Checkpoint, checkpointOne)
	}
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid`,
		studentID), 4, "第 1 页后 submissions=4")

	// 重复提交同一页 → 幂等回执，不重复 ingest、行数不变（《数据从哪里来》）。
	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions/"+session.SessionID+"/pages", firstPageBody,
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	requireW4Status(t, status, payload, http.StatusOK, "POST pages（重复第 1 页）")
	duplicate := decodeW4JSON[w3PageReceipt](t, payload)
	requireW4Equal(t, duplicate.Duplicated, true, "重复页必须标记 duplicated")
	requireW4Equal(t, duplicate.Accepted, 0, "重复页 accepted=0")
	requireW4Equal(t, duplicate.NextExpectedPage, 2, "重复页不推进 expected_page")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid`,
		studentID), 4, "重复页后 submissions 仍为 4（幂等）")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM oj.plugin_sync_pages WHERE run_id = $1::uuid`,
		session.SessionID), 1, "重复页不写第二条回执")

	// digest 篡改 → 422，不写回执、不 ingest（服务端复核 I-166 摘要）。
	bogusDigestBody := map[string]any{
		"page": 2, "records": pageTwo, "digest": strings.Repeat("0", 64),
		"has_next": false, "checkpoint": checkpointTwo,
	}
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions/"+session.SessionID+"/pages", bogusDigestBody,
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	w3RequireProblem(t, status, hdrs, body, http.StatusUnprocessableEntity, "UNPROCESSABLE", "digest 不匹配")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid`,
		studentID), 4, "digest 失败页不得 ingest")

	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodPost,
		"/api/plugin/sync-sessions/"+session.SessionID+"/pages",
		map[string]any{
			"page": 2, "records": pageTwo, "digest": w3PageDigest(pageTwo),
			"has_next": false, "checkpoint": checkpointTwo,
		}, w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	requireW4Status(t, status, payload, http.StatusOK, "POST pages（第 2 页，remote_end）")
	secondReceipt := decodeW4JSON[w3PageReceipt](t, payload)
	requireW4Equal(t, secondReceipt.Accepted, 2, "第 2 页落库 2 条")
	requireW4Equal(t, secondReceipt.Completed, true, "has_next=false 即完成（remote_end）")
	requireW4Equal(t, secondReceipt.NextExpectedPage, 3, "完成页 next_expected_page")
	if secondReceipt.Checkpoint == nil || *secondReceipt.Checkpoint != checkpointTwo {
		t.Fatalf("第 2 页回执 checkpoint = %v，want %q", secondReceipt.Checkpoint, checkpointTwo)
	}

	// ---- 段 7：会话状态 DONE + 完成态幂等读取（《数据从哪里来》）--------------------
	status, _, payload = w3Do(t, bare, stack.baseURL, http.MethodGet,
		"/api/plugin/sync-sessions/"+session.SessionID, nil,
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/plugin/sync-sessions/{id}")
	syncStatus := decodeW4JSON[w3SyncStatus](t, payload)
	requireW4Equal(t, syncStatus.SessionID, session.SessionID, "status.session_id")
	requireW4Equal(t, syncStatus.Platform, w3PluginPlatform, "status.platform")
	requireW4Equal(t, syncStatus.Status, "DONE", "完成后会话状态 DONE")
	requireW4Equal(t, syncStatus.PagesReceived, 2, "status.pages_received（重复页不计）")
	requireW4Equal(t, syncStatus.RecordsReceived, 6, "status.records_received")
	requireW4Equal(t, syncStatus.ExpectedPage, 3, "status.expected_page")
	requireW4Equal(t, syncStatus.Completed, true, "status.completed")
	if syncStatus.Checkpoint == nil || *syncStatus.Checkpoint != checkpointTwo {
		t.Fatalf("status.checkpoint = %v，want %q", syncStatus.Checkpoint, checkpointTwo)
	}
	if syncStatus.LastError != nil {
		t.Fatalf("成功会话 last_error 必须为 null，got=%q", *syncStatus.LastError)
	}
	status, _, secondStatusPayload := w3Do(t, bare, stack.baseURL, http.MethodGet,
		"/api/plugin/sync-sessions/"+session.SessionID, nil,
		w3PluginHeaders(map[string]string{"X-Plugin-Session-Token": sessionToken}))
	requireW4Status(t, status, secondStatusPayload, http.StatusOK, "GET 会话状态（幂等重读）")
	if !bytes.Equal(payload, secondStatusPayload) {
		t.Fatalf("完成态 GET 必须幂等：first=%s second=%s", payload, secondStatusPayload)
	}

	// ---- 段 8：落库事实（只写两张事实表、零合成、零汇总行）-------------------
	w3AssertSubmissionFacts(t, conn, studentID, map[string]w3SubmissionFact{
		"w3-luogu-1001": {problemKey: "P1001", verdict: "AC", submittedAt: base},
		"w3-luogu-1002": {problemKey: "P1002", verdict: "WRONG_ANSWER", submittedAt: base},
		"w3-luogu-1003": {problemKey: "P1003", verdict: "TIME_LIMIT_EXCEEDED", submittedAt: base},
		"w3-luogu-1004": {problemKey: "P1001", verdict: "AC", submittedAt: base},
		"w3-luogu-1005": {problemKey: "P1002", verdict: "AC", submittedAt: base},
		"w3-luogu-1006": {problemKey: "P1003", verdict: "AC", submittedAt: base},
	})
	w3AssertSolvedFacts(t, conn, studentID, map[string]time.Time{
		"P1001": base, "P1002": base, "P1003": base,
	})
	// 《数据从哪里来》 红线：插件页只写 submissions 事实，绝不写平台快照（快照只由无流水平台的服务端
	// 抓取写入）；00005 后也没有任何汇总表可写。
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.platform_snapshots WHERE user_id = $1::uuid`,
		studentID), 0, "插件页不得写 ojdata.platform_snapshots（《数据从哪里来》）")
	runStatus, runReason, runFetched, runRemote := w3RunFact(t, conn, session.SessionID)
	requireW4Equal(t, runStatus, "SUCCEEDED", "同步运行终态")
	if runReason != "remote_end" {
		t.Fatalf("completion_reason = %q，want remote_end（has_next=false）", runReason)
	}
	requireW4Equal(t, runFetched, 6, "run.fetched_count")
	requireW4Equal(t, runRemote, 6, "run.remote_count")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM oj.plugin_sync_pages WHERE run_id = $1::uuid`,
		session.SessionID), 2, "DB 事实：两页回执")

	// 数据新鲜度（《任务》）：纯插件用户同步成功后，任务页 data_synced_at = 插件 run 的
	// finished_at（插件链路不写 sync_states，全局水位必须并入插件运行审计行）。
	runFinishedAt := w3RunFinishedAt(t, conn, session.SessionID)
	syncedTasks := decodeW4JSON[tasksPageJSON](t, w4MustStatus(t, student, http.MethodGet, "/api/tasks", nil, ""))
	if syncedTasks.DataSyncedAt == nil {
		t.Fatal("插件同步成功后 data_synced_at 不得为 null（纯插件用户也要有数据同步水位）")
	}
	if !syncedTasks.DataSyncedAt.Equal(runFinishedAt) {
		t.Fatalf("data_synced_at = %v，want 插件 run finished_at %v", *syncedTasks.DataSyncedAt, runFinishedAt)
	}

	// ---- 段 9：OJD 个人统计 / 热力图（《统计怎么算》）-----------------------
	statsPayload := w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics?period=WEEK", nil, "")
	stats := decodeW4JSON[w3UserStatistics](t, statsPayload)
	requireW4Equal(t, stats.UserID, studentID, "statistics.user_id")
	requireW4Equal(t, stats.Period, "WEEK", "statistics.period")
	requireW4Equal(t, stats.SolvedProblems, w3BoolInt(weekInWindow, 3), "solved_problems = 本周 distinct AC 题数（重复 AC 不重复计）")
	requireW4Equal(t, stats.ACSubmits, w3BoolInt(weekInWindow, 4), "ac_submits = 本周 AC 提交行数")
	requireW4Equal(t, stats.Submits, w3BoolInt(weekInWindow, 6), "submits = 本周提交行数")
	requireW4Equal(t, stats.ActiveDays, w3BoolInt(weekInWindow, 1), "active_days = 本周有提交的自然日数")
	// last_submit_at 在窗口为空时是 null（契约 [string,'null']），不能在周边界把 null 当时间解。
	if weekInWindow {
		if stats.LastSubmitAt == nil || !stats.LastSubmitAt.Equal(base) {
			t.Fatalf("statistics.last_submit_at = %v，want %v", stats.LastSubmitAt, base)
		}
	} else if stats.LastSubmitAt != nil {
		t.Fatalf("本周窗口为空时 last_submit_at 必须为 null，got=%v", *stats.LastSubmitAt)
	}
	if !stats.Availability.SubmitHistoryAvailable || !stats.Availability.ACDetailAvailable {
		t.Fatalf("statistics.availability = %+v，want 全流派可用", stats.Availability)
	}
	requireW4Equal(t, w3ContainsPlatform(stats.Availability.ExcludedPlatforms, "LEETCODE"), true,
		"availability.excluded_platforms 必须显式列出力扣（《统计怎么算》 力扣例外）")

	// CAREER 三数读视图（含力扣快照；本夹具只有洛谷事实 → 3/4/6）。
	careerStats := decodeW4JSON[w3UserStatistics](t, w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics?period=CAREER", nil, ""))
	requireW4Equal(t, careerStats.Period, "CAREER", "statistics.period（CAREER）")
	requireW4Equal(t, careerStats.SolvedProblems, 3, "CAREER solved_problems = distinct AC 题数（P1001/P1002/P1003）")
	requireW4Equal(t, careerStats.ACSubmits, 4, "CAREER ac_submits = AC 提交行数（1001/1004/1005/1006）")
	requireW4Equal(t, careerStats.Submits, 6, "CAREER submits = 全部提交行数")

	// 热力图 SUBMIT：今日 6 条提交；区间只查今天一天（Asia/Shanghai）。
	submitHeatmap := decodeW4JSON[w3Heatmap](t, w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics/heatmap?from="+today+"&to="+today+"&mode=SUBMIT", nil, ""))
	requireW4Equal(t, submitHeatmap.Mode, "SUBMIT", "heatmap.mode")
	requireW4Equal(t, len(submitHeatmap.Days), 1, "from=to=today 只有 1 个点")
	requireW4Equal(t, submitHeatmap.Days[0].Date, today, "heatmap 日期（Asia/Shanghai）")
	requireW4Equal(t, submitHeatmap.Days[0].Submits, 6, "今日提交数 = 6 条真实记录")
	if submitHeatmap.Days[0].AC != nil {
		t.Fatalf("SUBMIT 模式 ac 必须为 null，got=%d", *submitHeatmap.Days[0].AC)
	}
	requireW4Equal(t, submitHeatmap.Totals.Submits, 6, "heatmap.totals.submits")

	// 热力图 AC：去重题数 3（不是 AC 提交次数 4）；totals 同口径。
	acHeatmap := decodeW4JSON[w3Heatmap](t, w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics/heatmap?from="+today+"&to="+today+"&mode=AC", nil, ""))
	requireW4Equal(t, acHeatmap.Mode, "AC", "heatmap.mode（AC）")
	requireW4Equal(t, len(acHeatmap.Days), 1, "AC 热力图 1 个点")
	requireW4Equal(t, acHeatmap.Days[0].Date, today, "AC 热力图日期")
	if acHeatmap.Days[0].AC == nil || *acHeatmap.Days[0].AC != 3 {
		t.Fatalf("今日 AC 去重题数 = %v，want 3（不是 AC 提交 4 次）", acHeatmap.Days[0].AC)
	}
	requireW4Equal(t, acHeatmap.Days[0].Submits, 3, "AC 模式 day.submits 与去重 AC 同口径（golden 契约）")
	requireW4Equal(t, acHeatmap.Totals.Submits, 3, "AC 模式 totals.submits")
	if acHeatmap.Totals.AC == nil || *acHeatmap.Totals.AC != 3 {
		t.Fatalf("AC 模式 totals.ac = %v，want 3", acHeatmap.Totals.AC)
	}

	// 三数来源（《统计怎么算》 六平台来源矩阵）：授权-only 用户没有平台快照，洛谷三数只能来自
	// submissions 流水（视图现算），本夹具是 6 条流水 / 0 条快照。
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.submissions
		WHERE user_id = $1::uuid AND platform = 'LUOGU'`, studentID), 6, "洛谷提交流水行数")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM ojdata.platform_snapshots
		WHERE user_id = $1::uuid AND platform = 'LUOGU'`, studentID), 0, "洛谷平台快照行数（授权-only 无快照）")

	// 平台统计：bound 由绑定关系判定（不是「有没有汇总行」）。学生已通过插件授权绑定洛谷，
	// 故洛谷行必须 bound=true 且三数非空（3/4/6）；其余平台未绑定 → 三数为 null（不是 0）。
	platforms := decodeW4JSON[w3PlatformList](t, w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics/platforms", nil, ""))
	requireW4Equal(t, len(platforms.Items), 6, "平台统计必须覆盖 6 个平台")
	for _, row := range platforms.Items {
		if !row.Bound {
			if row.Solved != nil || row.ACSubmits != nil || row.Submits != nil {
				t.Fatalf("%s 未绑定却返回数值（必须 null，不是 0）: %+v", row.Platform, row)
			}
			if row.ObservedAt != nil {
				t.Fatalf("%s 未绑定却返回 observed_at（《统计怎么算》：只有快照平台有值）: %+v", row.Platform, row)
			}
			continue
		}
		if row.Solved == nil || row.ACSubmits == nil || row.Submits == nil {
			t.Fatalf("%s 已绑定但三数缺失（绑定无数据应为 0，不是 null）: %+v", row.Platform, row)
		}
		if !(*row.Solved <= *row.ACSubmits && *row.ACSubmits <= *row.Submits) {
			t.Fatalf("%s 三数倒挂：solved=%d ac_submits=%d submits=%d（《统计怎么算》 保序）",
				row.Platform, *row.Solved, *row.ACSubmits, *row.Submits)
		}
	}
	luogu := w3PlatformRow(t, platforms, "LUOGU")
	requireW4Equal(t, luogu.Bound, true, "已绑定插件平台的洛谷 bound=true（绑定关系判定）")
	if luogu.Solved == nil || *luogu.Solved != 3 || luogu.ACSubmits == nil || *luogu.ACSubmits != 4 ||
		luogu.Submits == nil || *luogu.Submits != 6 {
		t.Fatalf("洛谷三数 = solved:%v ac:%v submits:%v，want 3/4/6（读视图，不是提交页面汇总）",
			luogu.Solved, luogu.ACSubmits, luogu.Submits)
	}
	if luogu.ObservedAt != nil {
		t.Fatalf("洛谷没有平台快照，observed_at 必须为 null，got=%v", luogu.ObservedAt)
	}
	if luogu.SubmitHistoryAvailable == nil || !*luogu.SubmitHistoryAvailable ||
		luogu.DailyACAvailable == nil || !*luogu.DailyACAvailable {
		t.Fatalf("洛谷能力标记 = history:%v daily:%v，want true/true（完整流水平台）",
			luogu.SubmitHistoryAvailable, luogu.DailyACAvailable)
	}
	leetcode := w3PlatformRow(t, platforms, "LEETCODE")
	if leetcode.SubmitHistoryAvailable == nil || *leetcode.SubmitHistoryAvailable ||
		leetcode.DailyACAvailable == nil || *leetcode.DailyACAvailable {
		t.Fatalf("力扣能力标记 = history:%v daily:%v，want false/false（《统计怎么算》 力扣例外）",
			leetcode.SubmitHistoryAvailable, leetcode.DailyACAvailable)
	}

	// ---- 段 10：排行榜 CAREER 看到该学生（《统计怎么算》 ranking ）------------
	//
	// /api/rankings 读 60s 读模型快照；同步前 River 的 RunOnStart 任务可能已抓过快照。
	// 主动清掉 GLOBAL/CAREER 快照，让下一次 GET 走文档化的「缓存丢失 → 同步重建」路径
	// （ADR-012；与 W4 团队榜同法），避免把快照刷新时序误判成口径不一致。
	w4Exec(t, conn, `DELETE FROM ojdata.ranking_snapshots WHERE scope_type = 'GLOBAL' AND period = 'CAREER'`)
	rankingsPayload := w4MustStatus(t, student, http.MethodGet,
		"/api/rankings?scope=GLOBAL&period=CAREER&limit=100", nil, "")
	rankings := decodeW4JSON[rankingsPageJSON](t, rankingsPayload)
	requireW4Equal(t, rankings.Scope, "GLOBAL", "rankings.scope")
	requireW4Equal(t, rankings.Period, "CAREER", "rankings.period")
	studentRow := w3RankingRow(t, rankings.Items, studentID)
	requireW4Equal(t, studentRow.Username, w3StudentUsername, "排行榜行 username")
	requireW4Equal(t, studentRow.Role, "STUDENT", "排行榜行 role（非教师）")
	requireW4Equal(t, studentRow.Score, 3, "排行榜 CAREER score = 生涯已解决题数 3（P1001/P1002/P1003）")
	if studentRow.WeekScore == nil {
		t.Fatal("排行榜行必须返回 week_score（《统计怎么算》 week_ac）")
	}
	requireW4Equal(t, *studentRow.WeekScore, w3BoolInt(weekInWindow, 3), "排行榜 week_score = 本周 distinct AC")
	if studentRow.LastSubmitAt == nil || !studentRow.LastSubmitAt.Equal(base) {
		t.Fatalf("排行榜 last_submit_at = %v，want %v", studentRow.LastSubmitAt, base)
	}
	// 不和接口自证：排行榜分数必须等于视图 v_platform_totals 的生涯已解决题数。
	requireW4Equal(t, studentRow.Score, w4CareerSolvedFromDB(t, conn, studentID),
		"排行榜 score 必须与视图 solved 口径一致")

	// ---- 段 11：撤销授权 → 插件同步 fail-closed 401（《数据从哪里来》）--------------
	status, _, payload = student.request(http.MethodDelete,
		"/api/plugin-authorizations/"+grant.ID, nil, studentCSRF)
	requireW4Status(t, status, payload, http.StatusNoContent, "DELETE /api/plugin-authorizations/{id}")
	listPayload = w4MustStatus(t, student, http.MethodGet, "/api/plugin-authorizations", nil, "")
	list = decodeW4JSON[w3AuthorizationList](t, listPayload)
	requireW4Equal(t, list.Items[0].Status, "REVOKED", "撤销后授权状态")
	status, hdrs, body = w3Do(t, bare, stack.baseURL, http.MethodPost, "/api/plugin/sync-sessions",
		createBody, w3PluginHeaders(map[string]string{"X-Plugin-Token": deviceToken.Token}))
	w3RequireProblem(t, status, hdrs, body, http.StatusUnauthorized, "UNAUTHENTICATED",
		"撤销后的 device token 必须 fail-closed 401")

	// 撤销授权 = 绑定关系消失（《用户与登录》）：/statistics/platforms 的洛谷 bound 必须
	// 回落 false，三数回到 null（事实仍在，但平台不再「已绑定」）。
	revokedPlatforms := decodeW4JSON[w3PlatformList](t, w4MustStatus(t, student, http.MethodGet,
		"/api/users/"+studentID+"/statistics/platforms", nil, ""))
	revokedLuogu := w3PlatformRow(t, revokedPlatforms, "LUOGU")
	requireW4Equal(t, revokedLuogu.Bound, false, "撤销授权后洛谷 bound 必须回落 false")
	if revokedLuogu.Solved != nil || revokedLuogu.ACSubmits != nil || revokedLuogu.Submits != nil {
		t.Fatalf("撤销授权后洛谷三数必须回到 null，got solved=%v ac=%v submits=%v",
			revokedLuogu.Solved, revokedLuogu.ACSubmits, revokedLuogu.Submits)
	}
	if revokedLuogu.ObservedAt != nil {
		t.Fatalf("撤销授权后 observed_at 也必须为 null，got=%v", revokedLuogu.ObservedAt)
	}

	// ---- 段 12：绑定页水位 last_success_at（《任务》 legacy read API）------------
	//
	// 插件授权本身不是 oj.platform_accounts 行，所以授权-only 用户的旧绑定列表为空；
	// 插件渠道已不允许直接创建账号行（POST 返回 422）。历史账号行仍可由旧 GET 读取，
	// 其 last_success_at 必须并入「最近一次 SUCCEEDED 插件 run」。
	noAccounts := decodeW4JSON[w3OJAccountList](t, w4MustStatus(t, student, http.MethodGet, "/api/oj-accounts", nil, ""))
	requireW4Equal(t, len(noAccounts.Items), 0, "授权-only 用户的绑定列表为空（插件授权不是绑定行）")
	status, headers, payload = student.request(http.MethodPost, "/api/oj-accounts",
		map[string]any{"platform": "LUOGU", "username": "w3_luogu_manual"}, studentCSRF)
	w3RequireProblem(t, status, headers, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE",
		"POST /api/oj-accounts LUOGU（插件渠道只能走授权）")
	w4Exec(t, conn, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1::uuid, $2::uuid, 'LUOGU', 'w3_luogu_manual', 1, now())`,
		uuid.NewString(), studentID)
	w4Exec(t, conn, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1::uuid, 'LUOGU', 'PLUGIN', 'IDLE')`, studentID)
	luoguRow := w3OJAccountOf(t, decodeW4JSON[w3OJAccountList](t,
		w4MustStatus(t, student, http.MethodGet, "/api/oj-accounts", nil, "")), "LUOGU")
	if luoguRow.LastSuccessAt == nil || !luoguRow.LastSuccessAt.Equal(runFinishedAt) {
		t.Fatalf("历史洛谷账号 last_success_at = %v，want 插件 run finished_at %v（插件链路不写 sync_states）",
			luoguRow.LastSuccessAt, runFinishedAt)
	}
	w4Exec(t, conn, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1::uuid, $2::uuid, 'QOJ', 'w3_qoj_manual', 1, now())`,
		uuid.NewString(), studentID)
	w4Exec(t, conn, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1::uuid, 'QOJ', 'PLUGIN', 'IDLE')`, studentID)
	accounts := decodeW4JSON[w3OJAccountList](t, w4MustStatus(t, student, http.MethodGet, "/api/oj-accounts", nil, ""))
	qojRow := w3OJAccountOf(t, accounts, "QOJ")
	if qojRow.LastSuccessAt != nil {
		t.Fatalf("从未成功同步的 QOJ last_success_at 必须为 null，got=%v", qojRow.LastSuccessAt)
	}

	// 插件同步晚于服务端：把 sync_states.last_success_at 调到插件 run 之前，水位仍取插件时间。
	w4Exec(t, conn, `UPDATE oj.sync_states SET last_success_at = $3
		WHERE user_id = $1::uuid AND platform = $2`, studentID, "LUOGU", runFinishedAt.Add(-time.Hour))
	status, headers, payload = student.request(http.MethodGet, "/api/oj-accounts", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/oj-accounts（插件晚于服务端）")
	assertW4Schema(t, "getOJAccounts", status, headers, payload)
	accounts = decodeW4JSON[w3OJAccountList](t, payload)
	requireW4Equal(t, len(accounts.Items), 2, "历史账号行应有 2 个平台账号")
	luoguRow = w3OJAccountOf(t, accounts, "LUOGU")
	if luoguRow.LastSuccessAt == nil || !luoguRow.LastSuccessAt.Equal(runFinishedAt) {
		t.Fatalf("插件晚于服务端时 last_success_at = %v，want %v", luoguRow.LastSuccessAt, runFinishedAt)
	}
	qojRow = w3OJAccountOf(t, accounts, "QOJ")
	if qojRow.LastSuccessAt != nil {
		t.Fatalf("QOJ 从未成功同步，last_success_at 必须为 null，got=%v", qojRow.LastSuccessAt)
	}
	// 同步状态详情与列表同口径。
	syncHeaders, syncPayload := w4MustOK(t, student, http.MethodGet, "/api/oj-accounts/"+luoguRow.ID+"/sync-state")
	assertW4Schema(t, "getOJAccountSyncState", http.StatusOK, syncHeaders, syncPayload)
	syncState := decodeW4JSON[w3AccountSyncState](t, syncPayload)
	if syncState.LastSuccessAt == nil || !syncState.LastSuccessAt.Equal(runFinishedAt) {
		t.Fatalf("sync-state.last_success_at = %v，want %v（与绑定列表同口径）", syncState.LastSuccessAt, runFinishedAt)
	}

	// 服务端水位更晚时取服务端（max 语义的另一个方向）。
	serverLater := runFinishedAt.Add(time.Hour)
	w4Exec(t, conn, `UPDATE oj.sync_states SET last_success_at = $3
		WHERE user_id = $1::uuid AND platform = $2`, studentID, "LUOGU", serverLater)
	accounts = decodeW4JSON[w3OJAccountList](t, w4MustStatus(t, student, http.MethodGet, "/api/oj-accounts", nil, ""))
	luoguRow = w3OJAccountOf(t, accounts, "LUOGU")
	if luoguRow.LastSuccessAt == nil || !luoguRow.LastSuccessAt.Equal(serverLater) {
		t.Fatalf("服务端晚于插件时 last_success_at = %v，want %v", luoguRow.LastSuccessAt, serverLater)
	}
	// 未登录读私有统计 → 401（真会话中间件；《权限与可见性》 statistics.read 需登录）。
	anonymous := stack.newClient("anonymous")
	w4RequireProblem(t, anonymous, http.MethodGet,
		"/api/users/"+studentID+"/statistics", nil, "", http.StatusUnauthorized, "UNAUTHENTICATED")
}

// ===========================================================================
// 夹具：seed 管理员（正式子命令）与学生（W4 fixture 口径）
// ===========================================================================

// w3SeedAdmin 通过正式 seed 子命令创建初始 ADMIN：serve 启动只校验管理员存在
// （requireAdmin），绝不自己建账号（《用户与登录》）。这条路径同时证明 seed 子命令可用。
func w3SeedAdmin(t *testing.T, dsn string) {
	t.Helper()
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	result := testutil.Run(t, bin, root, testutil.EnvWith(
		"DATABASE_URL="+dsn,
		"APP_ENV=dev",
		"BOOTSTRAP_ADMIN_USERNAME="+w3AdminUsername,
		"BOOTSTRAP_ADMIN_PASSWORD="+w3AdminPassword,
		"BOOTSTRAP_ADMIN_NAME=W3 管理员",
	), "seed")
	if result.ExitCode != 0 {
		t.Fatalf("seed 子命令失败（serve 需要至少一个 ADMIN）: exit=%d\nstdout=%s\nstderr=%s",
			result.ExitCode, result.Stdout, result.Stderr)
	}
}

// w3SeedStudent 写入一个 ACTIVE 非教师学生；password_changed_at 非空以绕开强制改密网关
// （password_changed_at IS NULL 的账号访问私有接口会 403 FAILED_PRECONDITION）。
func w3SeedStudent(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	hash, err := iamapp.Argon2idHasher{}.Hash(w3StudentPassword)
	if err != nil {
		t.Fatalf("hash fixture password: %v", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid v7: %v", err)
	}
	w4Exec(t, conn, `
		INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at)
		VALUES ($1::uuid, $2, $3, 'STUDENT', 'ACTIVE', $4, now())`,
		id.String(), w3StudentUsername, "W3 插件链学生", hash)
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM iam.users
		WHERE id = $1::uuid AND role = 'STUDENT' AND status = 'ACTIVE' AND is_test = false`,
		id.String()), 1, "DB 事实：学生 ACTIVE、非教师、非测试号（排行榜资格，《统计怎么算》）")
	return id.String()
}

// ===========================================================================
// 插件请求形状（public.yaml / private.yaml）
// ===========================================================================

type w3PluginGrant struct {
	ID                 string    `json:"id"`
	Platform           string    `json:"platform"`
	AuthorizationURL   string    `json:"authorization_url"`
	ClaimCode          string    `json:"claim_code"`
	ClaimCodeExpiresAt time.Time `json:"claim_code_expires_at"`
}

type w3AuthorizationList struct {
	Items []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Scope  string `json:"scope"`
	} `json:"items"`
}

type w3PluginClaim struct {
	PluginCode      string    `json:"plugin_code"`
	ChallengeMethod string    `json:"challenge_method"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type w3PluginToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Scope     string    `json:"scope"`
}

type w3SyncCreateRequest struct {
	Platform    string `json:"platform"`
	RequestID   string `json:"request_id"`
	PerPage     int    `json:"per_page"`
	RemoteCount int    `json:"remote_count"`
}

type w3SyncLimits struct {
	MaxPages   int `json:"max_pages"`
	MaxRecords int `json:"max_records"`
	PerPage    int `json:"per_page"`
}

type w3SyncSession struct {
	SessionID        string       `json:"session_id"`
	SessionToken     string       `json:"session_token"`
	ExpectedPage     int          `json:"expected_page"`
	PageDelaySeconds int          `json:"page_delay_seconds"`
	ExpiresAt        time.Time    `json:"expires_at"`
	Limits           w3SyncLimits `json:"limits"`
}

type w3SyncRecord struct {
	ExternalSubmitID string    `json:"external_submit_id"`
	ProblemKey       string    `json:"problem_key"`
	ProblemName      string    `json:"problem_name,omitempty"`
	Verdict          string    `json:"verdict"`
	Language         string    `json:"language,omitempty"`
	SubmittedAt      time.Time `json:"submitted_at"`
}

type w3PageReceipt struct {
	Page             int     `json:"page"`
	Accepted         int     `json:"accepted"`
	Duplicated       bool    `json:"duplicated"`
	Completed        bool    `json:"completed"`
	NextExpectedPage int     `json:"next_expected_page"`
	Checkpoint       *string `json:"checkpoint"`
}

type w3SyncStatus struct {
	SessionID       string    `json:"session_id"`
	Platform        string    `json:"platform"`
	Status          string    `json:"status"`
	PagesReceived   int       `json:"pages_received"`
	RecordsReceived int       `json:"records_received"`
	ExpectedPage    int       `json:"expected_page"`
	Completed       bool      `json:"completed"`
	Checkpoint      *string   `json:"checkpoint"`
	ExpiresAt       time.Time `json:"expires_at"`
	LastError       *string   `json:"last_error"`
}

// ===========================================================================
// OJD 响应形状（private.yaml）
// ===========================================================================

type w3StatisticsAvailability struct {
	SubmitHistoryAvailable bool     `json:"submit_history_available"`
	ACDetailAvailable      bool     `json:"ac_detail_available"`
	ExcludedPlatforms      []string `json:"excluded_platforms"`
}

type w3UserStatistics struct {
	UserID         string                   `json:"user_id"`
	Period         string                   `json:"period"`
	SolvedProblems int                      `json:"solved_problems"`
	ACSubmits      int                      `json:"ac_submits"`
	Submits        int                      `json:"submits"`
	ActiveDays     int                      `json:"active_days"`
	LastSubmitAt   *time.Time               `json:"last_submit_at"`
	Availability   w3StatisticsAvailability `json:"availability"`
}

type w3HeatmapDay struct {
	Date    string `json:"date"`
	Submits int    `json:"submits"`
	AC      *int   `json:"ac"`
}

type w3Heatmap struct {
	Mode   string         `json:"mode"`
	Days   []w3HeatmapDay `json:"days"`
	Totals struct {
		Submits int  `json:"submits"`
		AC      *int `json:"ac"`
	} `json:"totals"`
}

type w3PlatformStat struct {
	Platform               string     `json:"platform"`
	Bound                  bool       `json:"bound"`
	Solved                 *int       `json:"solved"`
	ACSubmits              *int       `json:"ac_submits"`
	Submits                *int       `json:"submits"`
	SubmitHistoryAvailable *bool      `json:"submit_history_available"`
	DailyACAvailable       *bool      `json:"daily_ac_available"`
	ObservedAt             *time.Time `json:"observed_at"`
}

type w3PlatformList struct {
	Items []w3PlatformStat `json:"items"`
}

// w3OJAccount 是绑定页 OJAccount 的断言子集（private.yaml#OJAccount）。
type w3OJAccount struct {
	ID            string     `json:"id"`
	Platform      string     `json:"platform"`
	Username      string     `json:"username"`
	LastSuccessAt *time.Time `json:"last_success_at"`
}

type w3OJAccountList struct {
	Items []w3OJAccount `json:"items"`
}

// w3AccountSyncState 是同步状态详情的断言子集（private.yaml#SyncState）。
type w3AccountSyncState struct {
	AccountID     string     `json:"account_id"`
	Platform      string     `json:"platform"`
	LastSuccessAt *time.Time `json:"last_success_at"`
}

// ===========================================================================
// HTTP / PKCE / digest 小工具
// ===========================================================================

// w3Do 发一个可自定 Header 的 JSON 请求（插件公开接口不读 Cookie，凭据只走 Header/body）。
func w3Do(t *testing.T, client *http.Client, baseURL, method, path string,
	body any, headers map[string]string) (int, http.Header, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s: %v", method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, baseURL+path, reader)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp.StatusCode, resp.Header, payload
}

// w3PluginHeaders 返回带协议版本的最小插件 Header 集。
func w3PluginHeaders(extra map[string]string) map[string]string {
	headers := map[string]string{"X-Plugin-Protocol-Version": w3ProtocolVersion}
	for key, value := range extra {
		headers[key] = value
	}
	return headers
}

// w3RequireProblem 断言 problem+json（状态码 + code），与 W4 的断言函数同形。
func w3RequireProblem(t *testing.T, status int, headers http.Header, payload []byte,
	wantStatus int, wantCode, what string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("%s = %d, want %d；body=%s", what, status, wantStatus, payload)
	}
	if ct := headers.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json", what, ct)
	}
	var violation struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(payload, &violation); err != nil {
		t.Fatalf("%s decode problem: %v (%s)", what, err, payload)
	}
	if violation.Code != wantCode || violation.Status != wantStatus {
		t.Fatalf("%s problem = %s/%d, want %s/%d；body=%s",
			what, violation.Code, violation.Status, wantCode, wantStatus, payload)
	}
}

// w3RequireNoSecret 断言凭据明文没有出现在响应里（《数据从哪里来》：凭据只发一次）。
func w3RequireNoSecret(t *testing.T, payload []byte, what, secret string) {
	t.Helper()
	if secret != "" && bytes.Contains(payload, []byte(secret)) {
		t.Fatalf("%s 回显了凭据明文（《数据从哪里来》）: %s", what, payload)
	}
	for _, key := range []string{`"claim_code"`, `"token"`, `"token_hash"`, `"code_hash"`} {
		if bytes.Contains(payload, []byte(key)) {
			t.Fatalf("%s 返回了凭据字段 %s（契约不含任何凭据）: %s", what, key, payload)
		}
	}
}

// w3NewPKCE 生成 43 字符 base64url verifier 与 S256 challenge（RFC 7636 / public.yaml）。
func w3NewPKCE(t *testing.T) (verifier, challenge string) {
	t.Helper()
	buf := make([]byte, 32)
	if _, err := crand.Read(buf); err != nil {
		t.Fatalf("crypto/rand: %v", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf) // 32 字节 → 43 字符
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	if len(verifier) != 43 || len(challenge) != 43 {
		t.Fatalf("PKCE 长度 = verifier:%d challenge:%d，want 43/43", len(verifier), len(challenge))
	}
	return verifier, challenge
}

// w3PageDigest 按 I-166 字节布局**独立**计算页摘要（不复用生产函数）：
// 每条记录四字段用 0x1f 连接、记录之间用 0x1e、末尾不加、时间取 Unix 毫秒十进制，
// 最后 sha256 的 64 位小写 hex。
func w3PageDigest(records []w3SyncRecord) string {
	frames := make([]string, 0, len(records))
	for _, record := range records {
		frames = append(frames, strings.Join([]string{
			record.ExternalSubmitID,
			record.ProblemKey,
			record.Verdict,
			strconv.FormatInt(record.SubmittedAt.UnixMilli(), 10),
		}, string(rune(0x1f))))
	}
	sum := sha256.Sum256([]byte(strings.Join(frames, string(rune(0x1e)))))
	return hex.EncodeToString(sum[:])
}

// w3SubmissionInstant 取一个“刚才且在 Asia/Shanghai 今天内”的提交时刻（截断到秒）：
// 日常是 now-1min；跨过午夜时抬到今天 00:00:01，避免今日热力图假红。
func w3SubmissionInstant(now time.Time) time.Time {
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	local := now.In(shanghai)
	dayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, shanghai)
	instant := now.Add(-time.Minute).UTC().Truncate(time.Second)
	if !instant.After(dayStart.UTC()) {
		instant = dayStart.Add(time.Second).UTC()
	}
	return instant
}

func w3ShanghaiDate(at time.Time) string {
	return at.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02")
}

func w3BoolInt(condition bool, value int) int {
	if condition {
		return value
	}
	return 0
}

func w3ContainsPlatform(platforms []string, want string) bool {
	for _, platform := range platforms {
		if platform == want {
			return true
		}
	}
	return false
}

func w3PlatformRow(t *testing.T, list w3PlatformList, platform string) w3PlatformStat {
	t.Helper()
	for _, row := range list.Items {
		if row.Platform == platform {
			return row
		}
	}
	t.Fatalf("平台统计缺少 %s: %+v", platform, list.Items)
	return w3PlatformStat{}
}

// w3OJAccountOf 取绑定列表里的指定平台行。
func w3OJAccountOf(t *testing.T, list w3OJAccountList, platform string) w3OJAccount {
	t.Helper()
	for _, item := range list.Items {
		if item.Platform == platform {
			return item
		}
	}
	t.Fatalf("绑定列表缺少 %s: %+v", platform, list.Items)
	return w3OJAccount{}
}

func w3RankingRow(t *testing.T, rows []rankingRowJSON, userID string) rankingRowJSON {
	t.Helper()
	for _, row := range rows {
		if row.UserID == userID {
			return row
		}
	}
	t.Fatalf("排行榜缺少用户 %s: %+v", userID, rows)
	return rankingRowJSON{}
}

// ===========================================================================
// DB 事实断言
// ===========================================================================

type w3SubmissionFact struct {
	problemKey  string
	verdict     string
	submittedAt time.Time
}

// w3AssertSubmissionFacts 断言该用户恰好只有期望的提交行（外部 id 集合完全相等），
// 任何合成行、重复行或缺行都会红。
func w3AssertSubmissionFacts(t *testing.T, conn *pgx.Conn, userID string,
	want map[string]w3SubmissionFact) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := conn.Query(ctx, `
		SELECT external_submit_id, problem_key, verdict, submitted_at
		FROM ojdata.submissions WHERE user_id = $1::uuid`, userID)
	if err != nil {
		t.Fatalf("query submissions: %v", err)
	}
	defer rows.Close()
	got := map[string]w3SubmissionFact{}
	for rows.Next() {
		var externalID string
		var fact w3SubmissionFact
		if err := rows.Scan(&externalID, &fact.problemKey, &fact.verdict, &fact.submittedAt); err != nil {
			t.Fatalf("scan submission: %v", err)
		}
		if _, exists := got[externalID]; exists {
			t.Fatalf("submissions 出现重复 external_submit_id=%s", externalID)
		}
		got[externalID] = fact
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate submissions: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("submissions 行数 = %d，want %d（插件页只写真实上报行，零合成）: %+v", len(got), len(want), got)
	}
	for externalID, wantFact := range want {
		gotFact, ok := got[externalID]
		if !ok {
			t.Fatalf("submissions 缺少 %s: %+v", externalID, got)
		}
		if gotFact.problemKey != wantFact.problemKey || gotFact.verdict != wantFact.verdict {
			t.Fatalf("submissions %s = %+v，want %+v", externalID, gotFact, wantFact)
		}
		if !gotFact.submittedAt.Equal(wantFact.submittedAt) {
			t.Fatalf("submissions %s submitted_at = %v，want %v", externalID, gotFact.submittedAt, wantFact.submittedAt)
		}
	}
}

// w3AssertSolvedFacts 断言视图 v_solved_problems 恰好是期望的 (problem_key → first_ac_at) 集合。
// 派生表已删除（00005），已解决题明细只能来自 AC 流水。
func w3AssertSolvedFacts(t *testing.T, conn *pgx.Conn, userID string, want map[string]time.Time) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := conn.Query(ctx, `
		SELECT problem_key, first_ac_at FROM ojdata.v_solved_problems WHERE user_id = $1::uuid`, userID)
	if err != nil {
		t.Fatalf("query v_solved_problems: %v", err)
	}
	defer rows.Close()
	got := map[string]time.Time{}
	for rows.Next() {
		var key string
		var firstAC time.Time
		if err := rows.Scan(&key, &firstAC); err != nil {
			t.Fatalf("scan solved_problem: %v", err)
		}
		got[key] = firstAC
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate solved_problems: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("solved_problems 行数 = %d，want %d: %+v", len(got), len(want), got)
	}
	for key, wantAt := range want {
		gotAt, ok := got[key]
		if !ok {
			t.Fatalf("solved_problems 缺少 %s: %+v", key, got)
		}
		if !gotAt.Equal(wantAt) {
			t.Fatalf("solved_problems %s first_ac_at = %v，want %v", key, gotAt, wantAt)
		}
	}
}

// w3RunFinishedAt 读取插件同步运行行的 finished_at（数据新鲜度水位的来源事实）。
func w3RunFinishedAt(t *testing.T, conn *pgx.Conn, runID string) time.Time {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var finished time.Time
	if err := conn.QueryRow(ctx, `
		SELECT finished_at FROM oj.plugin_sync_runs WHERE id = $1::uuid`, runID).Scan(&finished); err != nil {
		t.Fatalf("query plugin_sync_runs.finished_at: %v", err)
	}
	return finished.UTC()
}

// w3RunFact 读取一次插件同步运行行的终态/计数（《数据长什么样》 plugin_sync_runs）。
func w3RunFact(t *testing.T, conn *pgx.Conn, runID string) (status, reason string, fetched, remote int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var completionReason *string
	if err := conn.QueryRow(ctx, `
		SELECT status, completion_reason, fetched_count, remote_count
		FROM oj.plugin_sync_runs WHERE id = $1::uuid`, runID).
		Scan(&status, &completionReason, &fetched, &remote); err != nil {
		t.Fatalf("query plugin_sync_runs: %v", err)
	}
	if completionReason != nil {
		reason = *completionReason
	}
	return status, reason, fetched, remote
}
