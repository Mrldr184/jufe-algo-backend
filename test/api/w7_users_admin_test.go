package api_test

// IAM 用户管理补测（W7-02，矩阵 G-10/G-11/G-28/G-30，B 包资料口径）：
//   - PATCH /users/{id}：student_id 422；name/email 等未声明字段 400；本人改角色/状态 403；
//     非本人改用户名 403；ADMIN 改他人用户名 403；ADMIN 改其他管理员 403。
//   - 用户名自助：本人可改、旧名释放、新名可登录、重复 409、非法 422、审计一条、会话不受影响。
//   - GET /users/{id}：本人/staff/ADMIN 字段可见性（student_id）；班级为 admin_class/elective_class；
//     不再有 email 字段；不存在 404；列表过滤/分页/越权。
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
func seedLoginUser(t *testing.T, dsn, username, name, role, status string, studentID *string) string {
	t.Helper()
	hash := computeArgonHash(t, w7t2Password)
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, status, student_id, password_hash, password_changed_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, now())
		RETURNING id::text`, username, name, role, status, studentID, hash).Scan(&id); err != nil {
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

// loginInto logs username in on a fresh jar and returns (stack, csrf).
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

// TestUsersReadVisibilityAndListG11G28 covers 《权限与可见性》, private.yaml
// getUser/getUsers: 本人看 student_id；staff/ADMIN 可见；其他学生不可见；
// 班级以 admin_class/elective_class 返回；不再有 email；不存在 404；匿名 401。
func TestUsersReadVisibilityAndListG11G28(t *testing.T) {
	testutil.RequirePostgres(t, "用户详情字段可见性与列表过滤")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507001"
	targetID := seedLoginUser(t, dsn, "w7t2_target", "可见性对象", "STUDENT", "ACTIVE", &studentID)
	otherStudentID := "2202507002"
	viewerID := seedLoginUser(t, dsn, "w7t2_viewer", "旁观学生", "STUDENT", "ACTIVE", &otherStudentID)
	teacherID := seedLoginUser(t, dsn, "w7t2_teacher", "可见性教师", "TEACHER", "ACTIVE", nil)
	assistantID := seedLoginUser(t, dsn, "w7t2_assistant", "可见性助教", "ASSISTANT", "ACTIVE", nil)

	// 目标学生的行政班：详情页应返回 ClassRef 对象；选修班未设置 → null。
	conn := testutil.Connect(t, dsn)
	var classID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.classes (id, type, name, college, major)
		VALUES (gen_random_uuid(), 'ADMIN', 'W7T2 软件工程251', '信息', '软件工程')
		RETURNING id::text`).Scan(&classID); err != nil {
		t.Fatalf("seed class: %v", err)
	}
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`, targetID, classID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}

	targetClient, _ := loginInto(t, st, "w7t2_target")
	viewerClient, _ := loginInto(t, st, "w7t2_viewer")
	teacherClient, _ := loginInto(t, st, "w7t2_teacher")
	assistantClient, _ := loginInto(t, st, "w7t2_assistant")

	detailPath := "/api/users/" + targetID
	// 本人：student_id 可见；班级对象；email 字段不存在；响应不含密码/令牌。
	resp, payload := targetClient.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("self GET user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	self := decodeBodyMap(t, payload)
	if self["student_id"] != studentID {
		t.Fatalf("self student_id = %v, want %s", self["student_id"], studentID)
	}
	requireNoCredentialFields(t, payload)
	if _, ok := self["email"]; ok {
		t.Fatalf("user detail still carries the removed email field: %v", self)
	}
	requireClassRef(t, self["admin_class"], classID, "W7T2 软件工程251")
	if self["elective_class"] != nil {
		t.Fatalf("elective_class = %v, want null", self["elective_class"])
	}
	// staff（教师/助教）：看得到 student_id 与班级，不再有 email。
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
		if _, ok := body["email"]; ok {
			t.Fatalf("%s response carries the removed email field: %v", actor.name, body)
		}
		requireClassRef(t, body["admin_class"], classID, "W7T2 软件工程251")
	}
	// ADMIN：student_id 可见；班级可见；无 email。
	resp, payload = st.do(t, http.MethodGet, detailPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin GET user = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	adminView := decodeBodyMap(t, payload)
	if adminView["student_id"] != studentID {
		t.Fatalf("admin view student_id = %v, want %s", adminView["student_id"], studentID)
	}
	if _, ok := adminView["email"]; ok {
		t.Fatalf("admin response carries the removed email field: %v", adminView)
	}
	// 其他学生：公开字段可读；student_id 为 null；班级可见（作品页需要班级名）。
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
	if peerView["student_id"] != nil {
		t.Fatalf("peer view leaked student_id: %v", peerView)
	}
	if _, ok := peerView["email"]; ok {
		t.Fatalf("peer view carries the removed email field: %v", peerView)
	}
	requireClassRef(t, peerView["admin_class"], classID, "W7T2 软件工程251")

	// 不存在 → 404；匿名 → 401。
	resp, payload = st.do(t, http.MethodGet, "/api/users/01930000-0000-7000-8000-00000000dead", nil, "")
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "GET missing user")
	resp, payload = (&stack{baseURL: st.baseURL, client: &http.Client{Timeout: st.client.Timeout}}).do(
		t, http.MethodGet, detailPath, nil, "")
	requireProblemCode(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED", "anonymous GET user")

	// GET /api/users 列表：ADMIN 过滤 + 分页；学生 403。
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
	if _, ok := items[0].(map[string]any)["email"]; ok {
		t.Fatalf("user list still carries the removed email field: %v", items[0])
	}
	resp, payload = st.do(t, http.MethodGet, "/api/users?role=STUDENT&status=DISABLED", nil, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin status filter = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if strings.Contains(string(payload), targetID) {
		t.Fatalf("status=DISABLED list must not contain an ACTIVE user: %s", payload)
	}
	for _, raw := range []string{"0", "101", "abc"} {
		resp, payload = st.do(t, http.MethodGet, "/api/users?limit="+raw, nil, adminCSRF)
		requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "list limit="+raw)
	}
	resp, payload = st.do(t, http.MethodGet, "/api/users?role=SUPERUSER", nil, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "list bad role")
	resp, payload = viewerClient.do(t, http.MethodGet, "/api/users", nil, "")
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "student list")
	_ = viewerID
}

// requireClassRef asserts one ClassRef object (id/name) on a user detail.
func requireClassRef(t *testing.T, value any, wantID, wantName string) {
	t.Helper()
	ref, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("class ref = %v (%T), want an object", value, value)
	}
	if ref["id"] != wantID || ref["name"] != wantName {
		t.Fatalf("class ref = %v, want id=%s name=%s", ref, wantID, wantName)
	}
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

// TestUsersPatchNameIsReadOnlyG10 covers 《用户与登录》: name/email are not
// part of UserPatchRequest; the strict boundary rejects them with 400, so nobody
// (including ADMIN) can rename through the API.
func TestUsersPatchNameIsReadOnlyG10(t *testing.T) {
	testutil.RequirePostgres(t, "姓名只读与未知字段拒绝")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "w7t2_name_target", "原名学生", "STUDENT", "ACTIVE", nil)
	targetClient, targetCSRF := loginInto(t, st, "w7t2_name_target")
	targetPath := "/api/users/" + targetID

	// 本人传 name / email / 任意未知字段 → 400，且库内姓名不变。
	for _, body := range []map[string]any{
		{"name": "改名后的学生"},
		{"email": "student@example.com"},
		{"nickname": "x"},
	} {
		resp, payload := targetClient.do(t, http.MethodPatch, targetPath, body, targetCSRF)
		requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "self patch unknown field")
	}
	if got := lookupName(t, dsn, targetID); got != "原名学生" {
		t.Fatalf("name after rejected patches = %q, want 原名学生", got)
	}
	// ADMIN 也不能改姓名：同样是未知字段 400，且库内不变。
	resp, payload := st.do(t, http.MethodPatch, targetPath, map[string]any{"name": "管理员改名"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT", "admin patch name")
	if got := lookupName(t, dsn, targetID); got != "原名学生" {
		t.Fatalf("name after admin rejected patch = %q, want 原名学生", got)
	}
	// 本人改角色/状态 → 403（角色/状态只归 ADMIN）。
	for _, body := range []map[string]any{{"role": "ASSISTANT"}, {"status": "DISABLED"}} {
		resp, payload = targetClient.do(t, http.MethodPatch, targetPath, body, targetCSRF)
		requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "self role/status patch")
	}
	// 非本人改用户名 → 403（users.update_other 仅 ADMIN 用于角色/状态）。
	peerID := seedLoginUser(t, dsn, "w7t2_name_peer", "旁观者", "STUDENT", "ACTIVE", nil)
	resp, payload = targetClient.do(t, http.MethodPatch, "/api/users/"+peerID, map[string]any{"username": "w7t2_peer_renamed"}, targetCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "peer username patch")
	// ADMIN 也不能改他人用户名 → 403。
	resp, payload = st.do(t, http.MethodPatch, targetPath, map[string]any{"username": "w7t2_admin_renamed"}, adminCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "admin renames another user")
}

// TestUsersUsernameSelfServiceG12G30 covers 《用户与登录》/ADR-025: 本人改用户名成功、旧名释放、
// 新名可登录、重复 409、非法 422、审计一条、不影响当前会话；软删后用户名释放。
func TestUsersUsernameSelfServiceG12G30(t *testing.T) {
	testutil.RequirePostgres(t, "用户名自助修改")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "w7t2_rename_target", "更名学生", "STUDENT", "ACTIVE", nil)
	seedLoginUser(t, dsn, "w7t2_rename_taken", "占用者", "STUDENT", "ACTIVE", nil)
	targetClient, targetCSRF := loginInto(t, st, "w7t2_rename_target")
	targetPath := "/api/users/" + targetID

	// 非法用户名 → 422；重复 → 409；都没有改库。
	resp, payload := targetClient.do(t, http.MethodPatch, targetPath, map[string]any{"username": "ab"}, targetCSRF)
	requireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE", "invalid username")
	resp, payload = targetClient.do(t, http.MethodPatch, targetPath, map[string]any{"username": "w7t2_rename_taken"}, targetCSRF)
	requireProblemCode(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS", "duplicate username")

	// 成功改名：200 + 新用户名；当前会话继续可用（会话绑 user id，不绑用户名）。
	resp, payload = targetClient.do(t, http.MethodPatch, targetPath, map[string]any{"username": "w7t2_renamed"}, targetCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	if got := decodeBodyMap(t, payload)["username"]; got != "w7t2_renamed" {
		t.Fatalf("renamed username = %v, want w7t2_renamed", got)
	}
	resp, payload = targetClient.do(t, http.MethodGet, targetPath, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same session after rename = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	// 审计一条 iam.username.update（actor 是本人，target 是本人）。
	if got := countAuditRows(t, dsn, "iam.username.update"); got != 1 {
		t.Fatalf("iam.username.update audit rows = %d, want 1", got)
	}

	// 旧名已释放：可以给新用户使用。
	seedLoginUser(t, dsn, "w7t2_rename_target", "旧名新用户", "STUDENT", "ACTIVE", nil)

	// 新名可登录（旧名已释放给上面新建的用户，这里只验证新名）。
	status, body := (&stack{baseURL: st.baseURL, client: &http.Client{Timeout: st.client.Timeout}}).
		loginStatus(t, "w7t2_renamed", w7t2Password)
	if status != http.StatusOK {
		t.Fatalf("login with new username = %d, want 200; body=%s", status, body)
	}

	// 软删后用户名释放：管理员删掉占用者，目标用户改名到该用户名成功。
	takenID := lookupUserID(t, dsn, "w7t2_rename_taken")
	resp, payload = st.do(t, http.MethodDelete, "/api/users/"+takenID, nil, adminCSRF)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete taken user = %d, want 204; body=%s", resp.StatusCode, payload)
	}
	resp, payload = targetClient.do(t, http.MethodPatch, targetPath, map[string]any{"username": "w7t2_rename_taken"}, targetCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rename to a soft-deleted name = %d, want 200; body=%s", resp.StatusCode, payload)
	}
}

// TestUsersPatchGuardsAndSessionVersionG10G30 covers 《用户与登录》 and
// private.yaml#patchUser: student_id 422；改其他管理员 403；
// 正常改角色/状态 200 且 session_version+1（旧会话 401、新登录可用）。
func TestUsersPatchGuardsAndSessionVersionG10G30(t *testing.T) {
	testutil.RequirePostgres(t, "管理员改用户角色/状态与会话失效")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507011"
	targetID := seedLoginUser(t, dsn, "w7t2_patch_target", "被改学生", "STUDENT", "ACTIVE", &studentID)
	otherAdminID := seedLoginUser(t, dsn, "w7t2_patch_admin2", "另一管理员", "ADMIN", "ACTIVE", nil)
	peerID := seedLoginUser(t, dsn, "w7t2_patch_peer", "被越权对象", "STUDENT", "ACTIVE", nil)

	targetClient, targetCSRF := loginInto(t, st, "w7t2_patch_target")
	oldCookie := targetClient.sessionCookie(t)
	targetPath := "/api/users/" + targetID

	// 学生改他人用户名 → 403；ADMIN 改自己 role/status → 403；改其他管理员 → 403。
	resp, payload := targetClient.do(t, http.MethodPatch, "/api/users/"+peerID, map[string]any{"username": "w7t2_peer_renamed"}, targetCSRF)
	requireProblemCode(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED", "peer username patch")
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

	// 正常改角色：200 + DB role 更新 + session_version 递增 + 旧会话 401。
	beforeVersion := lookupSessionVersion(t, dsn, targetID)
	resp, payload = st.do(t, http.MethodPatch, targetPath, map[string]any{"role": "ASSISTANT"}, adminCSRF)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin role patch = %d, want 200; body=%s", resp.StatusCode, payload)
	}
	updated := decodeBodyMap(t, payload)
	if updated["role"] != "ASSISTANT" {
		t.Fatalf("role after patch = %v, want ASSISTANT", updated["role"])
	}
	if got := lookupSessionVersion(t, dsn, targetID); got != beforeVersion+1 {
		t.Fatalf("session_version after role change = %d, want %d (+1)", got, beforeVersion+1)
	}
	status, body := targetClient.requestWithCookieBody(t, oldCookie, http.MethodGet, "/api/users/"+targetID)
	if status != http.StatusUnauthorized {
		t.Fatalf("old session after role change = %d, want 401; body=%s", status, body)
	}
	targetClient, _ = loginInto(t, st, "w7t2_patch_target")
	resp, payload = targetClient.do(t, http.MethodGet, "/api/users/"+targetID, nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("new session after role change = %d, want 200; body=%s", resp.StatusCode, payload)
	}

	// 正常改状态：200 + DB status 更新 + session_version 再递增 + 会话失效。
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
	requireSessionInvalid(t, dsn, currentCookie, status, body)

	// 审计：iam.user.update_role_status 落在目标用户上（《用户与登录》）。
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

// lookupUserID resolves one username to its user id.
func lookupUserID(t *testing.T, dsn, username string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var id string
	if err := conn.QueryRow(context.Background(),
		`SELECT id::text FROM iam.users WHERE lower(username) = lower($1) AND deleted_at IS NULL`, username).Scan(&id); err != nil {
		t.Fatalf("lookup user %q: %v", username, err)
	}
	return id
}

// lookupName reads iam.users.name.
func lookupName(t *testing.T, dsn, userID string) string {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var name string
	if err := conn.QueryRow(context.Background(),
		`SELECT name FROM iam.users WHERE id = $1`, userID).Scan(&name); err != nil {
		t.Fatalf("lookup name: %v", err)
	}
	return name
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
