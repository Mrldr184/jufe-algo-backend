package api_test

// IAM 用户管理补测（W7-02，矩阵 G-10/G-11/G-28/G-30）：
//   - PATCH /users/{id}：student_id 422、自改角色/状态 403、改其他管理员 403、
//     非本人改资料 403、正常改角色/状态 200 + session_version 递增（旧会话 401）。
//   - GET /users/{id}：本人/staff/ADMIN 字段可见性（student_id/email），不存在 404。
//   - GET /users：管理员过滤/分页、学生 403。
// 全部打真实二进制 + 真实 PostgreSQL（L3）；未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

const (
	w7t2Password = "w7t2-password-2026"
)

// seedLoginUser inserts one login-capable user (password_changed_at = now() so the
// forced-change gateway does not intercept) and returns its id.
func seedLoginUser(t *testing.T, dsn, username, name, role, status string, studentID, email *string) string {
	t.Helper()
	hash := computeArgonHash(t, w7t2Password)
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, email, role, status, student_id, password_hash, password_changed_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, now())
		RETURNING id::text`, username, name, email, role, status, studentID, hash).Scan(&id); err != nil {
		t.Fatalf("seed user %q: %v", username, err)
	}
	return id
}

// freshClient returns a second HTTP session (independent cookie jar) against the
// same server instance.
func freshClient(t *testing.T, st *stack) *stack {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	return &stack{baseURL: st.baseURL, client: &http.Client{Jar: jar, Timeout: st.client.Timeout}, out: st.out}
}

// loginInto logs username in on a fresh jar and returns (stack, csrf, user id).
func loginInto(t *testing.T, st *stack, username string) (*stack, string) {
	t.Helper()
	client := freshClient(t, st)
	csrf, mustChange := client.loginAs(t, username, w7t2Password)
	if mustChange {
		t.Fatalf("fixture user %q must not start with must_change_password", username)
	}
	return client, csrf
}

// decodeBodyMap decodes a JSON object response body.
func decodeBodyMap(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode body: %v (%s)", err, payload)
	}
	return out
}

// requireProblemCode asserts status + Content-Type + stable problem code.
func requireProblemCode(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode, what string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s = %d, want %d; body=%s", what, resp.StatusCode, wantStatus, payload)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("%s Content-Type = %q, want application/problem+json", what, ct)
	}
	var body struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatalf("%s: decode problem: %v (%s)", what, err, payload)
	}
	if body.Status != wantStatus || body.Code != wantCode {
		t.Fatalf("%s problem = %d/%s, want %d/%s; body=%s", what, body.Status, body.Code, wantStatus, wantCode, payload)
	}
}

// TestUsersReadVisibilityAndListG11G28 covers 08 §0.1/§2.19, private.yaml
// getUser/getUsers: 本人看 student_id 不看 email；staff 看 student_id 不看 email；
// ADMIN 两者可见；其他学生只公开字段；不存在 404；匿名 401；列表过滤/分页/越权。
func TestUsersReadVisibilityAndListG11G28(t *testing.T) {
	testutil.RequirePostgres(t, "用户详情字段可见性与列表过滤")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507001"
	email := "w7t2-target@example.com"
	targetID := seedLoginUser(t, dsn, "w7t2_target", "可见性对象", "STUDENT", "ACTIVE", &studentID, &email)
	otherStudentID := "2202507002"
	viewerID := seedLoginUser(t, dsn, "w7t2_viewer", "旁观学生", "STUDENT", "ACTIVE", &otherStudentID, nil)
	teacherID := seedLoginUser(t, dsn, "w7t2_teacher", "可见性教师", "TEACHER", "ACTIVE", nil, nil)
	assistantID := seedLoginUser(t, dsn, "w7t2_assistant", "可见性助教", "ASSISTANT", "ACTIVE", nil, nil)

	// 各角色会话。
	targetClient, _ := loginInto(t, st, "w7t2_target")
	viewerClient, _ := loginInto(t, st, "w7t2_viewer")
	teacherClient, _ := loginInto(t, st, "w7t2_teacher")
	assistantClient, _ := loginInto(t, st, "w7t2_assistant")

	detailPath := "/api/users/" + targetID
	// 本人：student_id 可见、email 不可见；响应永不包含密码/令牌字段。
	resp, payload := targetClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("self GET user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	self := decodeBodyMap(t, payload)
	if self["student_id"] != studentID {
		t.Fatalf("self student_id = %v, want %s", self["student_id"], studentID)
	}
	requireNoCredentialFields(t, payload)
	if self["email"] != nil {
		t.Fatalf("self email = %v, want nil (08 §0.1 email 仅 ADMIN)", self["email"])
	}
	// staff（教师/助教）：看得到 student_id、看不到 email。
	for _, actor := range []struct {
		name   string
		client *stack
	}{{"teacher", teacherClient}, {"assistant", assistantClient}} {
		resp, payload = actor.client.do(t, http.MethodGet, detailPath, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET user = %d, want 200; body=%s", actor.name, resp.StatusCode, payload)
		}
		body := decodeBodyMap(t, payload)
		if body["student_id"] != studentID {
			t.Fatalf("%s student_id = %v, want %s (staff 可见)", actor.name, body["student_id"], studentID)
		}
		if body["email"] != nil {
			t.Fatalf("%s email = %v, want nil (仅 ADMIN)", actor.name, body["email"])
		}
	}
	// ADMIN：student_id 与 email 都可见。
	resp, payload = st.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin GET user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	adminView := decodeBodyMap(t, payload)
	if adminView["student_id"] != studentID || adminView["email"] != email {
		t.Fatalf("admin view = student_id %v / email %v, want %s / %s", adminView["student_id"], adminView["email"], studentID, email)
	}
	// 其他学生：公开字段可读，student_id 与 email 均为 null。
	resp, payload = viewerClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("peer GET user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	peerView := decodeBodyMap(t, payload)
	for _, field := range []string{"id", "username", "name", "role", "status"} {
		if value, ok := peerView[field]; !ok || value == nil || value == "" {
			t.Fatalf("peer view missing %s: %v", field, peerView)
		}
	}
	if peerView["student_id"] != nil || peerView["email"] != nil {
		t.Fatalf("peer view leaked protected fields: %v", peerView)
	}
	// 不存在 → 404；匿名 → 401。
	resp, payload = st.do(t, http.MethodGet, "/api/users/01930000-0000-7000-8000-00000000dead", nil, "")
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "GET missing user")
	resp, payload = (&stack{baseURL: st.baseURL, client: &http.Client{Timeout: st.client.Timeout}}).do(
		t, http.MethodGet, detailPath, nil, "")
	requireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous GET user")

	// ── GET /api/users 列表：ADMIN 过滤 + 分页；学生 403。
	_ = teacherID
	_ = assistantID
	resp, payload = st.do(t, http.MethodGet, "/api/users?role=STUDENT&keyword=w7t2_target&limit=1", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin list = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	list := decodeBodyMap(t, payload)
	items, _ := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != targetID {
		t.Fatalf("filtered list = %v, want exactly [%s]", list["items"], targetID)
	}
	// 过滤条件组合：status=DISABLED 时该用户不出现。
	resp, payload = st.do(t, http.MethodGet, "/api/users?role=STUDENT&status=DISABLED", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin status filter = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if strings.Contains(string(payload), targetID) {
		t.Fatalf("status=DISABLED list must not contain an ACTIVE user: %s", payload)
	}
	// limit 越界与非法 role → 400；学生列表 → 403。
	resp, payload = st.do(t, http.MethodGet, "/api/users?limit=101", nil, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "list limit=101")
	resp, payload = st.do(t, http.MethodGet, "/api/users?role=SUPERUSER", nil, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "list bad role")
	resp, payload = viewerClient.do(t, http.MethodGet, "/api/users", nil, "")
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "student list")
	_ = viewerID
}

// requireNoCredentialFields rejects any credential/token field in a user payload.
func requireNoCredentialFields(t *testing.T, payload []byte) {
	t.Helper()
	for _, forbidden := range []string{"password_hash", "password", "token", "secret"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("user response leaks %q: %s", forbidden, payload)
		}
	}
}

// TestUsersPatchGuardsAndSessionVersionG10G30 covers 08 §2.19-2/§2.18 and
// private.yaml#patchUser: student_id 422；自改角色/状态 403；改其他管理员 403；
// 非本人改资料 403；改角色/状态 200 且 session_version+1（旧会话 401、新登录可用）。
func TestUsersPatchGuardsAndSessionVersionG10G30(t *testing.T) {
	testutil.RequirePostgres(t, "管理员改用户角色/状态与会话失效")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507011"
	targetID := seedLoginUser(t, dsn, "w7t2_patch_target", "被改学生", "STUDENT", "ACTIVE", &studentID, nil)
	otherAdminID := seedLoginUser(t, dsn, "w7t2_patch_admin2", "另一管理员", "ADMIN", "ACTIVE", nil, nil)
	peerID := seedLoginUser(t, dsn, "w7t2_patch_peer", "被越权对象", "STUDENT", "ACTIVE", nil, nil)

	targetClient, targetCSRF := loginInto(t, st, "w7t2_patch_target")
	oldCookie := targetClient.sessionCookie(t)
	targetPath := "/api/users/" + targetID

	// 学生本人改 name → 200；本人改 role/status → 403。
	resp, payload := targetClient.do(t, http.MethodPatch, targetPath, map[string]any{"name": "改名后的学生"}, targetCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("self name patch = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if got := decodeBodyMap(t, payload)["name"]; got != "改名后的学生" {
		t.Fatalf("self name = %v, want 改名后的学生", got)
	}
	for _, body := range []map[string]any{{"role": "ASSISTANT"}, {"status": "DISABLED"}} {
		resp, payload = targetClient.do(t, http.MethodPatch, targetPath, body, targetCSRF)
		requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "self role/status patch")
	}
	// 学生改他人 → 403（users.update_other 仅 ADMIN）。
	resp, payload = targetClient.do(t, http.MethodPatch, "/api/users/"+peerID, map[string]any{"name": "越权"}, targetCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "peer profile patch")

	// 管理员改自己 role/status → 403；改其他管理员 → 403。
	for _, body := range []map[string]any{{"role": "STUDENT"}, {"status": "DISABLED"}} {
		resp, payload = st.do(t, http.MethodPatch, "/api/users/"+adminSelfID(t, dsn), body, adminCSRF)
		requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "admin self role/status patch")
	}
	resp, payload = st.do(t, http.MethodPatch, "/api/users/"+otherAdminID, map[string]any{"status": "DISABLED"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "patch another admin")

	// student_id 非 null 且发生变化 → 422，库内学号不变。
	resp, payload = st.do(t, http.MethodPatch, targetPath, map[string]any{"student_id": "2202507999"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE", "patch student_id")
	if got := lookupStudentID(t, dsn, targetID); got != studentID {
		t.Fatalf("student_id after rejected patch = %q, want %q", got, studentID)
	}
	// 不存在的目标 → 404。
	resp, payload = st.do(t, http.MethodPatch, "/api/users/01930000-0000-7000-8000-00000000d00d",
		map[string]any{"status": "LEFT"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "patch missing user")

	// 正常改角色：200 + DB role 更新 + session_version 递增。
	beforeVersion := lookupSessionVersion(t, dsn, targetID)
	resp, payload = st.do(t, http.MethodPatch, targetPath, map[string]any{"role": "ASSISTANT"}, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin role patch = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	updated := decodeBodyMap(t, payload)
	if updated["role"] != "ASSISTANT" {
		t.Fatalf("role after patch = %v, want ASSISTANT", updated["role"])
	}
	afterVersion := lookupSessionVersion(t, dsn, targetID)
	if afterVersion != beforeVersion+1 {
		t.Fatalf("session_version after role change = %d, want %d (+1)", afterVersion, beforeVersion+1)
	}
	// 旧会话立刻失效（session_version 不匹配 → 401）。
	status, body := targetClient.requestWithCookieBody(t, oldCookie, http.MethodGet, "/api/users/"+targetID)
	if status != http.StatusUnauthorized {
		t.Fatalf("old session after role change = %d, want 401; body=%s", status, body)
	}
	// 新登录可用（新会话带新 session_version）。
	targetClient, _ = loginInto(t, st, "w7t2_patch_target")
	resp, payload = targetClient.do(t, http.MethodGet, "/api/users/"+targetID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new session after role change = %d, want 200; body=%s", resp.StatusCode, payload)
	}

	// 正常改状态：200 + DB status 更新 + session_version 再次递增 + 新会话 401。
	currentCookie := targetClient.sessionCookie(t)
	beforeStatusVersion := lookupSessionVersion(t, dsn, targetID)
	resp, payload = st.do(t, http.MethodPatch, targetPath, map[string]any{"status": "DISABLED"}, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin status patch = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if got := decodeBodyMap(t, payload)["status"]; got != "DISABLED" {
		t.Fatalf("status after patch = %v, want DISABLED", got)
	}
	if got := lookupStatus(t, dsn, targetID); got != "DISABLED" {
		t.Fatalf("persisted status = %q, want DISABLED", got)
	}
	if got := lookupSessionVersion(t, dsn, targetID); got != beforeStatusVersion+1 {
		t.Fatalf("session_version after status change = %d, want %d (+1)", got, beforeStatusVersion+1)
	}
	status, body = targetClient.requestWithCookieBody(t, currentCookie, http.MethodGet, "/api/auth/session")
	// 停用后旧会话不是「登录失败」，而是「会话失效」：401 UNAUTHENTICATED + 请先登录。，
	// 且服务端会话必须被销毁（旧 Cookie 再打也不会反复查 iam.users）。
	requireSessionInvalid(t, dsn, currentCookie, status, body)
	status, body = targetClient.requestWithCookieBody(t, currentCookie, http.MethodGet, "/api/auth/session")
	requireSessionInvalid(t, dsn, currentCookie, status, body)

	// 写操作审计：iam.user.update_role_status 落在目标用户上（08 §2.19-4）。
	conn := testutil.Connect(t, dsn)
	var audits int
	if err := conn.QueryRow(context.Background(),
		`SELECT count(*) FROM ops.operation_logs WHERE action = 'iam.user.update_role_status' AND target_id = $1`,
		targetID).Scan(&audits); err != nil {
		t.Fatalf("count audits: %v", err)
	}
	if audits == 0 {
		t.Fatal("admin role/status change must write ops.operation_logs")
	}
}

// adminSelfID returns the seeded administrator's id.
func adminSelfID(t *testing.T, dsn string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(),
		`SELECT id::text FROM iam.users WHERE lower(username) = lower($1)`, adminUsername).Scan(&id); err != nil {
		t.Fatalf("lookup admin id: %v", err)
	}
	return id
}

// lookupStudentID reads iam.users.student_id (NULL → "").
func lookupStudentID(t *testing.T, dsn, userID string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var value *string
	if err := conn.QueryRow(context.Background(),
		`SELECT student_id FROM iam.users WHERE id = $1`, userID).Scan(&value); err != nil {
		t.Fatalf("lookup student_id: %v", err)
	}
	if value == nil {
		return ""
	}
	return *value
}

// lookupSessionVersion reads iam.users.session_version.
func lookupSessionVersion(t *testing.T, dsn, userID string) int {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var version int
	if err := conn.QueryRow(context.Background(),
		`SELECT session_version FROM iam.users WHERE id = $1`, userID).Scan(&version); err != nil {
		t.Fatalf("lookup session_version: %v", err)
	}
	return version
}

// lookupStatus reads iam.users.status.
func lookupStatus(t *testing.T, dsn, userID string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var status string
	if err := conn.QueryRow(context.Background(),
		`SELECT status FROM iam.users WHERE id = $1`, userID).Scan(&status); err != nil {
		t.Fatalf("lookup status: %v", err)
	}
	return status
}
