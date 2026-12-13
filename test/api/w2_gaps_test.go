package api_test

// task-48：补齐验证方列出的 P1 缺口（A-02 / B-01 / C-01 / C-02 / D-05 / D-07 的 HTTP 面）。
//
// 全部打真实二进制 + 真实 PostgreSQL（L3）；未设 JUFE_TEST_POSTGRES_DSN 时 skip。
// 复用 must_change_password_test.go 里的 startServer / login / do 脚手架。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/alexedwards/argon2id"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/test/testutil"
)

// adminToken returns a CSRF token for a usable ADMIN session (delegates to unlockAdmin).
func adminToken(t *testing.T, st *stack) string {
	t.Helper()
	return st.unlockAdmin(t)
}

// insertRosterStudent seeds one org.students row (fixture for claim registration).
//
// The claim path reads org.students directly now; the class row is created first because
// students requires at least one class (07 §3.3).
func insertRosterStudent(t *testing.T, dsn, studentID, name, className string) {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.classes (id, type, name, college, major, status)
		SELECT gen_random_uuid(), 'ADMIN', $1, '信息', '计科', 'ACTIVE'
		WHERE NOT EXISTS (SELECT 1 FROM org.classes WHERE type='ADMIN' AND lower(name)=lower($1) AND status='ACTIVE')`, className); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	var classID string
	if err := conn.QueryRow(ctx, `
		SELECT id::text FROM org.classes
		WHERE type='ADMIN' AND lower(name)=lower($1) AND status='ACTIVE'
		LIMIT 1`, className).Scan(&classID); err != nil {
		t.Fatalf("load class: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.students (student_id, name, college, major, admin_class_id)
		VALUES ($1, $2, '信息', '计科', $3)
		ON CONFLICT (student_id) DO UPDATE
		SET name = EXCLUDED.name, admin_class_id = EXCLUDED.admin_class_id`, studentID, name, classID); err != nil {
		t.Fatalf("insert roster student: %v", err)
	}
}

// insertTeacherInvite seeds ops.system_configs with the salted hash contract
// ({"salt": hex, "hash": sha256(saltBytes||code)}).
func insertTeacherInvite(t *testing.T, dsn, code string) {
	t.Helper()
	saltHex := "00112233445566778899aabbccddeeff"
	hash, err := iamapp.HashInviteCode(saltHex, code)
	if err != nil {
		t.Fatalf("hash invite code: %v", err)
	}
	payload, err := json.Marshal(map[string]string{"salt": saltHex, "hash": hash})
	if err != nil {
		t.Fatalf("marshal invite config: %v", err)
	}
	conn := testutil.Connect(t, dsn)
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO ops.system_configs (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		iamapp.TeacherInviteConfigKey, payload); err != nil {
		t.Fatalf("insert invite config: %v", err)
	}
}

// countAuditRows counts audit rows for one action.
func countAuditRows(t *testing.T, dsn, action string) int {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var n int
	if err := conn.QueryRow(context.Background(),
		"SELECT count(*) FROM ops.operation_logs WHERE action = $1", action).Scan(&n); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return n
}

// apiAuditRow is one ops.operation_logs row asserted by W2 D-07.
type apiAuditRow struct {
	ActorID   *string
	ActorName string
	ActorRole *string
	RequestID *string
	Detail    string
}

// auditRowsFor loads every row of one action in insertion order.
func auditRowsFor(t *testing.T, dsn, action string) []apiAuditRow {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	rows, err := conn.Query(context.Background(), `
		SELECT actor_id::text, actor_name, actor_role, request_id, detail::text
		FROM ops.operation_logs WHERE action = $1 ORDER BY created_at, id`, action)
	if err != nil {
		t.Fatalf("query audit %s: %v", action, err)
	}
	defer rows.Close()
	var out []apiAuditRow
	for rows.Next() {
		var row apiAuditRow
		if err := rows.Scan(&row.ActorID, &row.ActorName, &row.ActorRole, &row.RequestID, &row.Detail); err != nil {
			t.Fatalf("scan audit %s: %v", action, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit %s: %v", action, err)
	}
	return out
}

// requireAPIAudit asserts the attribution columns are real and the detail has no
// student-id key or exact PII value (08 §2.15-9). A bare 10-digit regex is not
// used: it misreads UUID chunks (the W5-07 ORG flaky).
func requireAPIAudit(t *testing.T, row apiAuditRow, action, actorName, actorRole string, forbiddenValues ...string) {
	t.Helper()
	if row.ActorID == nil || *row.ActorID == "" {
		t.Fatalf("%s actor_id = %v, want a real user id", action, row.ActorID)
	}
	if row.ActorName != actorName {
		t.Fatalf("%s actor_name = %q, want %q", action, row.ActorName, actorName)
	}
	if row.ActorRole == nil || *row.ActorRole != actorRole {
		t.Fatalf("%s actor_role = %v, want %s", action, row.ActorRole, actorRole)
	}
	if row.RequestID == nil || *row.RequestID == "" {
		t.Fatalf("%s request_id = %v, want a request trace id", action, row.RequestID)
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("%s detail is not a JSON object: %v (%s)", action, err, row.Detail)
	}
	for key := range detail {
		normalized := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		switch normalized {
		case "studentid", "email", "token", "password", "contentmd", "rejectreason":
			t.Fatalf("%s detail carries a sensitive key %q: %s", action, key, row.Detail)
		}
	}
	for _, value := range append(forbiddenValues, "审计学生", "管理员") {
		if strings.Contains(row.Detail, value) {
			t.Fatalf("%s detail contains the exact value %q: %s", action, value, row.Detail)
		}
	}
}

// TestA02AnonymousSessionIs401Problem covers A-02：未登录 GET /api/auth/session 直接 HTTP 断言。
func TestA02AnonymousSessionIs401Problem(t *testing.T) {
	testutil.RequirePostgres(t, "未登录会话 401")
	st, _ := startServer(t)

	resp, payload := st.do(t, http.MethodGet, "/api/auth/session", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /api/auth/session = %d, want 401; body=%s", resp.StatusCode, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (00 `5.1 #2)", ct)
	}
	var body struct {
		Code    string `json:"code"`
		Status  int    `json:"status"`
		Detail  string `json:"detail"`
		TraceID string `json:"trace_id"`
		Type    string `json:"type"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("decode problem: %v (%s)", err, payload)
	}
	if body.Code != "UNAUTHENTICATED" || body.Status != http.StatusUnauthorized {
		t.Fatalf("code/status = %q/%d, want UNAUTHENTICATED/401", body.Code, body.Status)
	}
	// F13 契约：未登录会话的 detail 必须是 errors.yaml Unauthenticated 的示例文案，
	// 不能复用登录失败的「用户名或密码错误。」（后者只属于 POST）。
	if body.Detail != "请先登录。" {
		t.Fatalf("detail = %q, want 请先登录。 (F13: errors.yaml Unauthenticated example)", body.Detail)
	}
	if body.TraceID == "" || body.Type == "" {
		t.Fatalf("problem must carry type+trace_id: %s", payload)
	}
	// 未登录不得下发会话 Cookie。
	if cookie := resp.Header.Get("Set-Cookie"); strings.Contains(cookie, "jufe_sid=") {
		t.Fatalf("401 must not set a session cookie, got %q", cookie)
	}
}

// TestB01Claim201WithoutLocation covers B-01：认领成功 201 + 摘要 + **无 Location**（00 `5.1 例外）。
func TestB01Claim201WithoutLocation(t *testing.T) {
	testutil.RequirePostgres(t, "认领 201 契约")
	st, dsn := startServer(t)
	insertRosterStudent(t, dsn, "2202506861", "张三", "计算机2301")

	resp, payload := st.do(t, http.MethodPost, "/api/auth/claim-registrations", map[string]string{
		"student_id": "2202506861", "name": "张三", "username": "claim_b01", "password": "claim-password-2026",
	}, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("claim = %d, want 201; body=%s\nserver log:\n%s", resp.StatusCode, payload, st.serverOutput())
	}
	if location := resp.Header.Get("Location"); location != "" {
		t.Fatalf("anonymous creation must NOT return Location (00 `5.1 例外), got %q", location)
	}
	var summary struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Role     string `json:"role"`
	}
	if err := json.Unmarshal(payload, &summary); err != nil {
		t.Fatalf("decode summary: %v (%s)", err, payload)
	}
	if summary.ID == "" || summary.Username != "claim_b01" || summary.Role != "STUDENT" {
		t.Fatalf("summary = %+v, want id + username + role=STUDENT", summary)
	}
	// 不允许把密码/哈希回显。
	if strings.Contains(string(payload), "claim-password-2026") || strings.Contains(string(payload), "argon2") {
		t.Fatalf("summary leaks credentials: %s", payload)
	}
	// 新账号可登录（不返回会话，前端随后登录 —— 08 `2.2 #3）。
	if status, body := st.loginStatus(t, "claim_b01", "claim-password-2026"); status != http.StatusOK {
		t.Fatalf("claimed student login = %d: %s", status, body)
	}
	// 重复认领 → 409。用**干净 jar**：首次请求后服务端可能已下发会话 Cookie，
	// 带 Cookie 的公开 POST 会被 CSRF 拦成 403（那是会话层的拒绝，不是重复判定）。
	prevJar := st.newJar(t)
	resp2, body2 := st.do(t, http.MethodPost, "/api/auth/claim-registrations", map[string]string{
		"student_id": "2202506861", "name": "张三", "username": "claim_b01b", "password": "claim-password-2026",
	}, "")
	st.useJar(prevJar)
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate claim = %d, want 409; body=%s", resp2.StatusCode, body2)
	}
}

// TestC01TeacherInviteCode covers C-01：正确码 201（无 Location）、错码 422、未配置邀请码 403。
func TestC01TeacherInviteCode(t *testing.T) {
	testutil.RequirePostgres(t, "教师邀请码")
	st, dsn := startServer(t)

	// 未配置邀请码：契约要求与「错码」不可区分 —— 同为 422 + 同 code + 同文案。
	unsetResp, unsetBody := st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": "any-code-12345", "username": "t_unset", "name": "教师甲", "password": "teacher-password-2026",
	}, "")
	if unsetResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("teacher registration without config = %d, want 422 (与错码不可区分); body=%s",
			unsetResp.StatusCode, unsetBody)
	}

	const invite = "teacher-invite-code-2026"
	insertTeacherInvite(t, dsn, invite)

	resp, payload := st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": invite, "username": "teacher_ok", "name": "教师乙", "password": "teacher-password-2026",
	}, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("teacher registration = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	if location := resp.Header.Get("Location"); location != "" {
		t.Fatalf("teacher registration must NOT return Location (00 `5.1 例外), got %q", location)
	}
	var summary struct {
		Role string `json:"role"`
	}
	_ = json.Unmarshal(payload, &summary)
	if summary.Role != "TEACHER" {
		t.Fatalf("role = %q, want TEACHER", summary.Role)
	}

	// 错码 → 422（08 `2.3：校验失败统一 422）。
	if resp, body := st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": "wrong-invite-code", "username": "teacher_bad", "name": "教师丙", "password": "teacher-password-2026",
	}, ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("wrong invite code = %d, want 422; body=%s", resp.StatusCode, body)
	}
	// 重复用户名 → 409。
	if resp, body := st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": invite, "username": "teacher_ok", "name": "教师丁", "password": "teacher-password-2026",
	}, ""); resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate username = %d, want 409; body=%s", resp.StatusCode, body)
	}
}

// TestC02InviteCodeIsStoredAsHash covers C-02：库里只认哈希 —— 明文入库必须失败。
func TestC02InviteCodeIsStoredAsHash(t *testing.T) {
	testutil.RequirePostgres(t, "邀请码只认哈希")
	st, dsn := startServer(t)

	const code = "plaintext-code-2026"
	conn := testutil.Connect(t, dsn)
	// 故意把明文当 hash 存（模拟"实现拿明文直接比对"的错误存储形态）。
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO ops.system_configs (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		iamapp.TeacherInviteConfigKey, []byte(`{"salt":"00112233445566778899aabbccddeeff","hash":"`+code+`"}`)); err != nil {
		t.Fatalf("insert plaintext config: %v", err)
	}
	// 提交"明文码"必须失败：正确实现会先 sha256(salt||code) 再比对，明文永远对不上。
	if resp, body := st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": code, "username": "teacher_plain", "name": "教师戊", "password": "teacher-password-2026",
	}, ""); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("plaintext-stored code = %d, want 422 (实现必须比对哈希，不是明文); body=%s", resp.StatusCode, body)
	}
	// 更强的断言：账号确实没有被创建。
	var created int
	if err := conn.QueryRow(context.Background(),
		"SELECT count(*) FROM iam.users WHERE username='teacher_plain'").Scan(&created); err != nil {
		t.Fatalf("count teacher_plain: %v", err)
	}
	if created != 0 {
		t.Fatalf("plaintext-code attempt created an account (rows=%d)", created)
	}
}

// TestD05ResetPasswordLifecycle covers D-05：一次性临时密码 + must_change=true + 旧密码立即 401 + 旧会话失效。
func TestD05ResetPasswordLifecycle(t *testing.T) {
	testutil.RequirePostgres(t, "重置密码生命周期")
	st, dsn := startServer(t)
	csrf := adminToken(t, st) // 首轮即改密；之后 admin 口令是 newPassword，不能再用旧值登录

	// 造一个学生账号（直插哈希，避免依赖认领链路）。
	studentHash := computeArgonHash(t, "student-old-password-2026")
	conn := testutil.Connect(t, dsn)
	var studentID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash)
		VALUES (gen_random_uuid(), 'reset_target', '重置对象', 'STUDENT', 'ACTIVE', '2202506871', $1)
		RETURNING id::text`, studentHash).Scan(&studentID); err != nil {
		t.Fatalf("insert student: %v", err)
	}

	// 自查夹具 hash（排除"是我造的哈希有问题"这种假失败）。
	var storedHash string
	if err := conn.QueryRow(context.Background(),
		"SELECT password_hash FROM iam.users WHERE username='reset_target'").Scan(&storedHash); err != nil {
		t.Fatalf("read student hash: %v", err)
	}
	ok, err := argon2id.ComparePasswordAndHash("student-old-password-2026", storedHash)
	if err != nil || !ok {
		t.Fatalf("fixture hash does not verify (ok=%v err=%v): %s", ok, err, storedHash)
	}

	// 学生先建立一条旧会话（用独立 jar 采集，避免打断管理员会话）。
	adminJar := st.newJar(t)
	if status, body := st.loginStatus(t, "reset_target", "student-old-password-2026"); status != http.StatusOK {
		t.Fatalf("student login = %d: %s", status, body)
	}
	oldSessionCookie := st.sessionCookie(t)
	st.useJar(adminJar)

	// 管理员重置：admin 会话 + 首轮 adminToken 已拿到的 CSRF。
	resp, payload := st.do(t, http.MethodPost, "/api/users/"+studentID+"/password-resets", nil, csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset password = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	var resetBody struct {
		TemporaryPassword string `json:"temporary_password"`
	}
	if err := json.Unmarshal(payload, &resetBody); err != nil {
		t.Fatalf("decode reset response: %v (%s)", err, payload)
	}
	temp := resetBody.TemporaryPassword
	if len(temp) < 10 {
		t.Fatalf("temporary password = %q, want a real one-time password", temp)
	}

	// 旧密码立即 401（用无会话 jar：带 Cookie 的 POST 会被 CSRF 拦成 403）。
	prevJar := st.newJar(t)
	if status, body := st.loginStatus(t, "reset_target", "student-old-password-2026"); status != http.StatusUnauthorized {
		t.Fatalf("old password login = %d, want 401 after reset; body=%s", status, body)
	}
	st.useJar(prevJar)
	// 旧会话不可用：重置后该账号处于 must_change 状态，网关可能先以 403 拦下，
	// 因此这里先断言「绝不放行」，再在解除 must_change 后断言真正的 401（见下方）。
	if status := st.requestWithCookie(t, oldSessionCookie, http.MethodGet, "/api/users"); status == http.StatusOK {
		t.Fatalf("old session after reset still returned 200; it must not be usable")
	}
	// 临时密码可登录，且被标记为必须改密（同样用无会话 jar）。
	prevJar = st.newJar(t)
	status, body := st.loginStatus(t, "reset_target", temp)
	defer st.useJar(prevJar)
	if status != http.StatusOK {
		t.Fatalf("temporary password login = %d: %s", status, body)
	}
	var session struct {
		MustChange bool `json:"must_change_password"`
	}
	if err := json.Unmarshal(body, &session); err != nil {
		t.Fatalf("decode session: %v (%s)", err, body)
	}
	if !session.MustChange {
		t.Fatalf("temporary password must set must_change_password=true (08:377)")
	}

	// 解除 must_change（用临时密码改密），再重放旧 Cookie：此时网关不再拦，
	// 若旧会话仍能通过，说明 session_version 没有生效 —— 这才是真正的断言。
	var beforeChangeCount int
	if err := conn.QueryRow(context.Background(),
		"SELECT password_change_count FROM iam.users WHERE id = $1", studentID).Scan(&beforeChangeCount); err != nil {
		t.Fatalf("read password_change_count before change: %v", err)
	}
	tempCSRF := st.sessionCSRF(t)
	if resp, body := st.do(t, http.MethodPatch, "/api/auth/password", map[string]string{
		"current_password": temp, "new_password": "student-final-password-2026",
	}, tempCSRF); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("change password after reset = %d: %s", resp.StatusCode, body)
	}
	// 「本次会话保留」：改密 204 之后，**同一 Cookie**（不换 jar、不重新登录）
	// 必须还能读到自己的会话，且 must_change_password 已变 false。
	// 与下面「旧 Cookie → 401」合起来才构成 public.yaml#patchAuthPassword 的完整语义。
	if status, body := currentSessionStatus(t, st); status != http.StatusOK {
		t.Fatalf("current session after password change = %d, want 200 (本次会话保留); body=%s", status, body)
	} else {
		var afterChange struct {
			MustChangePasswd bool `json:"must_change_password"`
		}
		if err := json.Unmarshal([]byte(body), &afterChange); err != nil {
			t.Fatalf("decode session after change: %v (%s)", err, body)
		}
		if afterChange.MustChangePasswd {
			t.Fatalf("must_change_password still true on the current session after a successful change")
		}
	}
	// 改密成功必须递增 password_change_count（成就 #48 只认本人改密；重置不算）。
	var afterChangeCount int
	if err := conn.QueryRow(context.Background(),
		"SELECT password_change_count FROM iam.users WHERE id = $1", studentID).Scan(&afterChangeCount); err != nil {
		t.Fatalf("read password_change_count after change: %v", err)
	}
	if afterChangeCount != beforeChangeCount+1 {
		t.Fatalf("password_change_count after change = %d, want %d (before %d)",
			afterChangeCount, beforeChangeCount+1, beforeChangeCount)
	}

	if status, body := st.requestWithCookieBody(t, oldSessionCookie, http.MethodGet, "/api/users"); status != http.StatusUnauthorized {
		t.Fatalf("old session replay after must_change cleared = %d, want 401 (session_version 必须生效); body=%s", status, body)
	}
}

// TestD07AuditRowsCoverW2Writes covers D-07：写操作落 operation_logs，且 detail 不含密码明文。
func TestD07AuditRowsCoverW2Writes(t *testing.T) {
	testutil.RequirePostgres(t, "审计行为断言")
	st, dsn := startServer(t)
	adminToken(t, st)

	insertRosterStudent(t, dsn, "2202506881", "审计学生", "计算机2301")
	claimPassword := "claim-audit-password-2026"
	adminJar := st.newJar(t) // 认领是匿名公开接口：换成无会话 jar 以免 CSRF 拦截
	defer st.useJar(adminJar)
	if resp, body := st.do(t, http.MethodPost, "/api/auth/claim-registrations", map[string]string{
		"student_id": "2202506881", "name": "审计学生", "username": "audit_student", "password": claimPassword,
	}, ""); resp.StatusCode != http.StatusCreated {
		t.Fatalf("claim = %d: %s", resp.StatusCode, body)
	}
	// 认领只写一条审计（auth.claim-register，ORG 在事务提交后写）；IAM 侧不再
	// 双写 iam.student.register（06 W5-07 P0-10）。
	st.useJar(adminJar)
	conn := testutil.Connect(t, dsn)
	var targetID string
	if err := conn.QueryRow(context.Background(),
		"SELECT id::text FROM iam.users WHERE username='audit_student'").Scan(&targetID); err != nil {
		t.Fatalf("read target id: %v", err)
	}
	claimRows := auditRowsFor(t, dsn, "auth.claim-register")
	if len(claimRows) != 1 {
		t.Fatalf("claim audit rows = %d, want exactly 1 (auth.claim-register)", len(claimRows))
	}
	requireAPIAudit(t, claimRows[0], "auth.claim-register", "审计学生", "STUDENT", "2202506881")
	if claimRows[0].ActorID == nil || *claimRows[0].ActorID != targetID {
		t.Fatalf("claim actor_id = %v, want the new user %q", claimRows[0].ActorID, targetID)
	}
	if got := countAuditRows(t, dsn, "iam.student.register"); got != 0 {
		t.Fatalf("claim double-wrote iam.student.register: %d rows, want 0", got)
	}

	// 管理员改角色/状态 + 重置密码：actor_name 必须是真实姓名快照、request_id 非空。
	csrf := st.sessionCSRF(t)
	if resp, body := st.do(t, http.MethodPatch, "/api/users/"+targetID, map[string]string{"status": "DISABLED"}, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("patch user = %d: %s", resp.StatusCode, body)
	}
	statusRows := auditRowsFor(t, dsn, "iam.user.update_role_status")
	if len(statusRows) != 1 {
		t.Fatalf("status change audit rows = %d, want exactly 1", len(statusRows))
	}
	requireAPIAudit(t, statusRows[0], "iam.user.update_role_status", "管理员", "ADMIN")
	if resp, body := st.do(t, http.MethodPost, "/api/users/"+targetID+"/password-resets", nil, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("reset = %d: %s", resp.StatusCode, body)
	}
	resetRows := auditRowsFor(t, dsn, "iam.password.reset")
	if len(resetRows) != 1 {
		t.Fatalf("reset audit rows = %d, want exactly 1", len(resetRows))
	}
	requireAPIAudit(t, resetRows[0], "iam.password.reset", "管理员", "ADMIN")

	// detail 脱敏：所有审计 detail 里不得出现任何口令明文。
	var details []string
	rows, err := conn.Query(context.Background(), "SELECT coalesce(detail::text,'') FROM ops.operation_logs")
	if err != nil {
		t.Fatalf("query audit detail: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatalf("scan detail: %v", err)
		}
		details = append(details, detail)
	}
	for _, secret := range []string{claimPassword, adminPassword, newPassword} {
		for _, detail := range details {
			if strings.Contains(detail, secret) {
				t.Fatalf("audit detail leaks a password: %s", detail)
			}
		}
	}
}
