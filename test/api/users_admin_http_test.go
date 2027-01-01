package api_test

// IAM 用户管理（按 《用户与登录》 口径）：
//   - PATCH /users/{id}：student_id 422；name/email 等未声明字段 400；本人改角色/状态 403；
//     非本人改用户名 403；ADMIN 改他人用户名 403；ADMIN 改其他管理员 403。
//   - 用户名自助：本人可改、旧名释放、新名可登录、重复 409、非法 422、审计一条、会话不受影响。
//   - GET /users/{id}：本人/staff/ADMIN 字段可见性（student_id）；班级为 admin_class/elective_class；
//     不再有 email 字段；不存在 404；列表过滤/分页/越权。
// 全部打真实二进制 + 真实 PostgreSQL（L3）；未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

const (
	seedUserPassword = "seed-password-2026"
)

// seedLoginUser inserts one login-capable user (password_changed_at = now() so the
// forced-change gateway does not intercept) and returns its id.
func seedLoginUser(t *testing.T, dsn, username, name, role, status string, studentID *string) string {
	t.Helper()
	hash := cheapFixtureHash(t, seedUserPassword)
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
	csrf, mustChange := client.loginAs(t, username, seedUserPassword)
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

// TestUsersReadVisibilityAndList covers 《权限与可见性》, private.yaml
// getUser/getUsers: 本人看 student_id；staff/ADMIN 可见；其他学生不可见；
// 班级以 admin_class/elective_class 返回；不再有 email；不存在 404；匿名 401。
func TestUsersReadVisibilityAndList(t *testing.T) {
	testutil.RequirePostgres(t, "用户详情字段可见性与列表过滤")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507001"
	targetID := seedLoginUser(t, dsn, "seed_target", "可见性对象", "STUDENT", "ACTIVE", &studentID)
	otherStudentID := "2202507002"
	seedLoginUser(t, dsn, "seed_viewer", "旁观学生", "STUDENT", "ACTIVE", &otherStudentID)
	seedLoginUser(t, dsn, "seed_teacher", "可见性教师", "TEACHER", "ACTIVE", nil)
	seedLoginUser(t, dsn, "seed_assistant", "可见性助教", "ASSISTANT", "ACTIVE", nil)

	// 目标学生的行政班：详情页应返回 ClassRef 对象；选修班未设置 → null。
	conn := testutil.Connect(t, dsn)
	var classID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.classes (id, type, name, college, major)
		VALUES (gen_random_uuid(), 'ADMIN', '运维 软件工程251', '信息', '软件工程')
		RETURNING id::text`).Scan(&classID); err != nil {
		t.Fatalf("seed class: %v", err)
	}
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1, $2)`, targetID, classID); err != nil {
		t.Fatalf("seed membership: %v", err)
	}

	targetClient, _ := loginInto(t, st, "seed_target")
	viewerClient, _ := loginInto(t, st, "seed_viewer")
	teacherClient, _ := loginInto(t, st, "seed_teacher")
	assistantClient, _ := loginInto(t, st, "seed_assistant")
	detailPath := "/api/users/" + targetID

	// 本人：student_id 可见；班级对象；email 字段不存在；响应不含密码/令牌。
	_, payload := targetClient.call(t, http.MethodGet, detailPath, nil, "", http.StatusOK, "")
	self := decodeBodyMap(t, payload)
	if self["student_id"] != studentID {
		t.Fatalf("self student_id = %v, want %s", self["student_id"], studentID)
	}
	requireNoCredentialFields(t, payload)
	if _, ok := self["email"]; ok {
		t.Fatalf("user detail still carries the removed email field: %v", self)
	}
	requireClassRef(t, self["admin_class"], classID, "运维 软件工程251")
	if self["elective_class"] != nil {
		t.Fatalf("elective_class = %v, want null", self["elective_class"])
	}

	// staff（教师/助教）与 ADMIN：看得到 student_id 与班级，不再有 email。
	for _, actor := range []struct {
		name   string
		client *stack
		csrf   string
	}{{"teacher", teacherClient, ""}, {"assistant", assistantClient, ""}, {"admin", st, adminCSRF}} {
		_, payload = actor.client.call(t, http.MethodGet, detailPath, nil, actor.csrf, http.StatusOK, "")
		body := decodeBodyMap(t, payload)
		if body["student_id"] != studentID {
			t.Fatalf("%s student_id = %v, want %s (staff/ADMIN 可见)", actor.name, body["student_id"], studentID)
		}
		if _, ok := body["email"]; ok {
			t.Fatalf("%s response carries the removed email field: %v", actor.name, body)
		}
		requireClassRef(t, body["admin_class"], classID, "运维 软件工程251")
	}

	// 其他学生：公开字段可读；student_id 为 null；班级可见（作品页需要班级名）。
	_, payload = viewerClient.call(t, http.MethodGet, detailPath, nil, "", http.StatusOK, "")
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
	requireClassRef(t, peerView["admin_class"], classID, "运维 软件工程251")

	// 不存在 → 404；匿名 → 401。
	st.call(t, http.MethodGet, "/api/users/01930000-0000-7000-8000-00000000dead", nil, "", http.StatusNotFound, "NOT_FOUND")
	freshClient(t, st).call(t, http.MethodGet, detailPath, nil, "", http.StatusUnauthorized, "UNAUTHENTICATED")

	// GET /api/users 列表：ADMIN 过滤 + 分页；学生 403。
	_, payload = st.call(t, http.MethodGet, "/api/users?role=STUDENT&keyword=seed_target&limit=1", nil, adminCSRF, http.StatusOK, "")
	list := decodeBodyMap(t, payload)
	items, _ := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != targetID {
		t.Fatalf("filtered list = %v, want exactly [%s]", list["items"], targetID)
	}
	if _, ok := items[0].(map[string]any)["email"]; ok {
		t.Fatalf("user list still carries the removed email field: %v", items[0])
	}
	_, payload = st.call(t, http.MethodGet, "/api/users?role=STUDENT&status=DISABLED", nil, adminCSRF, http.StatusOK, "")
	if strings.Contains(string(payload), targetID) {
		t.Fatalf("status=DISABLED list must not contain an ACTIVE user: %s", payload)
	}
	for _, raw := range []string{"0", "101", "abc"} {
		st.call(t, http.MethodGet, "/api/users?limit="+raw, nil, adminCSRF, http.StatusBadRequest, "INVALID_ARGUMENT")
	}
	st.call(t, http.MethodGet, "/api/users?role=SUPERUSER", nil, adminCSRF, http.StatusBadRequest, "INVALID_ARGUMENT")
	viewerClient.call(t, http.MethodGet, "/api/users", nil, "", http.StatusForbidden, "PERMISSION_DENIED")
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

// TestUsersPatchNameIsReadOnly covers 《用户与登录》: name/email are not
// part of UserPatchRequest; the strict boundary rejects them with 400, so nobody
// (including ADMIN) can rename through the API.
func TestUsersPatchNameIsReadOnly(t *testing.T) {
	testutil.RequirePostgres(t, "姓名只读与未知字段拒绝")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "seed_name_target", "原名学生", "STUDENT", "ACTIVE", nil)
	targetClient, targetCSRF := loginInto(t, st, "seed_name_target")
	targetPath := "/api/users/" + targetID

	// 本人传 name / email / 任意未知字段 → 400，且库内姓名不变。
	for _, body := range []map[string]any{
		{"name": "改名后的学生"},
		{"email": "student@example.com"},
		{"nickname": "x"},
	} {
		targetClient.call(t, http.MethodPatch, targetPath, body, targetCSRF, http.StatusBadRequest, "INVALID_ARGUMENT")
	}
	requireText(t, "name after rejected patches", lookupName(t, dsn, targetID), "原名学生")
	// ADMIN 也不能改姓名：同样是未知字段 400，且库内不变。
	st.call(t, http.MethodPatch, targetPath, map[string]any{"name": "管理员改名"}, adminCSRF, http.StatusBadRequest, "INVALID_ARGUMENT")
	requireText(t, "name after admin rejected patch", lookupName(t, dsn, targetID), "原名学生")
	// 本人改角色/状态 → 403（角色/状态只归 ADMIN）。
	for _, body := range []map[string]any{{"role": "ASSISTANT"}, {"status": "DISABLED"}} {
		targetClient.call(t, http.MethodPatch, targetPath, body, targetCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	}
	// 非本人改用户名 → 403（users.update_other 仅 ADMIN 用于角色/状态）。
	peerID := seedLoginUser(t, dsn, "seed_name_peer", "旁观者", "STUDENT", "ACTIVE", nil)
	targetClient.call(t, http.MethodPatch, "/api/users/"+peerID, map[string]any{"username": "seed_peer_renamed"}, targetCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	// ADMIN 也不能改他人用户名 → 403。
	st.call(t, http.MethodPatch, targetPath, map[string]any{"username": "seed_admin_renamed"}, adminCSRF, http.StatusForbidden, "PERMISSION_DENIED")
}

// TestUsersUsernameSelfService covers 《用户与登录》/ADR-025: 本人改用户名成功、旧名释放、
// 新名可登录、重复 409、非法 422、审计一条、不影响当前会话；软删后用户名释放。
func TestUsersUsernameSelfService(t *testing.T) {
	testutil.RequirePostgres(t, "用户名自助修改")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	targetID := seedLoginUser(t, dsn, "seed_rename_target", "更名学生", "STUDENT", "ACTIVE", nil)
	seedLoginUser(t, dsn, "seed_rename_taken", "占用者", "STUDENT", "ACTIVE", nil)
	targetClient, targetCSRF := loginInto(t, st, "seed_rename_target")
	targetPath := "/api/users/" + targetID

	// 非法用户名 → 422；重复 → 409；都没有改库。
	targetClient.call(t, http.MethodPatch, targetPath, map[string]any{"username": "ab"}, targetCSRF, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	targetClient.call(t, http.MethodPatch, targetPath, map[string]any{"username": "seed_rename_taken"}, targetCSRF, http.StatusConflict, "ALREADY_EXISTS")

	// 成功改名：200 + 新用户名；当前会话继续可用（会话绑 user id，不绑用户名）。
	_, payload := targetClient.call(t, http.MethodPatch, targetPath, map[string]any{"username": "seed_renamed"}, targetCSRF, http.StatusOK, "")
	requireText(t, "renamed username", fmt.Sprint(decodeBodyMap(t, payload)["username"]), "seed_renamed")
	targetClient.call(t, http.MethodGet, targetPath, nil, "", http.StatusOK, "")
	// 审计一条 iam.username.update（actor 是本人，target 是本人）。
	requireCount(t, "iam.username.update audit rows", countAuditRows(t, dsn, "iam.username.update"), 1)

	// 旧名已释放：可以给新用户使用；新名可登录。
	seedLoginUser(t, dsn, "seed_rename_target", "旧名新用户", "STUDENT", "ACTIVE", nil)
	status, body := freshClient(t, st).loginStatus(t, "seed_renamed", seedUserPassword)
	if status != http.StatusOK {
		t.Fatalf("login with new username = %d, want 200; body=%s", status, body)
	}

	// 软删后用户名释放：管理员删掉占用者，目标用户改名到该用户名成功。
	takenID := lookupUserID(t, dsn, "seed_rename_taken")
	st.call(t, http.MethodDelete, "/api/users/"+takenID, nil, adminCSRF, http.StatusNoContent, "")
	targetClient.call(t, http.MethodPatch, targetPath, map[string]any{"username": "seed_rename_taken"}, targetCSRF, http.StatusOK, "")
}

// TestUsersPatchGuardsAndSessionVersion covers 《用户与登录》 and
// private.yaml#patchUser: student_id 422；改其他管理员 403；
// 正常改角色/状态 200 且旧会话 401、新登录可用。
func TestUsersPatchGuardsAndSessionVersion(t *testing.T) {
	testutil.RequirePostgres(t, "管理员改用户角色/状态与会话失效")
	st, dsn := startServer(t)
	adminCSRF := st.unlockAdmin(t)

	studentID := "2202507011"
	targetID := seedLoginUser(t, dsn, "seed_patch_target", "被改学生", "STUDENT", "ACTIVE", &studentID)
	otherAdminID := seedLoginUser(t, dsn, "seed_patch_admin2", "另一管理员", "ADMIN", "ACTIVE", nil)
	peerID := seedLoginUser(t, dsn, "seed_patch_peer", "被越权对象", "STUDENT", "ACTIVE", nil)

	targetClient, targetCSRF := loginInto(t, st, "seed_patch_target")
	oldCookie := targetClient.sessionCookie(t)
	targetPath := "/api/users/" + targetID

	// 学生改他人用户名 → 403；ADMIN 改自己 role/status → 403；改其他管理员 → 403。
	targetClient.call(t, http.MethodPatch, "/api/users/"+peerID, map[string]any{"username": "seed_peer_renamed"}, targetCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	for _, body := range []map[string]any{{"role": "STUDENT"}, {"status": "DISABLED"}} {
		st.call(t, http.MethodPatch, "/api/users/"+adminSelfID(t, dsn), body, adminCSRF, http.StatusForbidden, "PERMISSION_DENIED")
	}
	st.call(t, http.MethodPatch, "/api/users/"+otherAdminID, map[string]any{"status": "DISABLED"}, adminCSRF, http.StatusForbidden, "PERMISSION_DENIED")

	// student_id 非 null 且发生变化 → 422，库内学号不变。
	st.call(t, http.MethodPatch, targetPath, map[string]any{"student_id": "2202507999"}, adminCSRF, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	requireText(t, "student_id after rejected patch", lookupStudentID(t, dsn, targetID), studentID)
	// 不存在的目标 → 404。
	st.call(t, http.MethodPatch, "/api/users/01930000-0000-7000-8000-00000000d00d",
		map[string]any{"status": "LEFT"}, adminCSRF, http.StatusNotFound, "NOT_FOUND")

	// 正常改角色：200 + DB role 更新 + 旧会话 401 + 新登录可用。
	_, payload := st.call(t, http.MethodPatch, targetPath, map[string]any{"role": "ASSISTANT"}, adminCSRF, http.StatusOK, "")
	requireText(t, "role after patch", fmt.Sprint(decodeBodyMap(t, payload)["role"]), "ASSISTANT")
	status, body := targetClient.requestWithCookieBody(t, oldCookie, http.MethodGet, "/api/users/"+targetID)
	if status != http.StatusUnauthorized {
		t.Fatalf("old session after role change = %d, want 401; body=%s", status, body)
	}
	targetClient, _ = loginInto(t, st, "seed_patch_target")
	targetClient.call(t, http.MethodGet, "/api/users/"+targetID, nil, "", http.StatusOK, "")

	// 正常改状态：200 + DB status 更新 + 会话失效。
	currentCookie := targetClient.sessionCookie(t)
	_, payload = st.call(t, http.MethodPatch, targetPath, map[string]any{"status": "DISABLED"}, adminCSRF, http.StatusOK, "")
	requireText(t, "status after patch", fmt.Sprint(decodeBodyMap(t, payload)["status"]), "DISABLED")
	requireText(t, "persisted status", lookupStatus(t, dsn, targetID), "DISABLED")
	status, body = targetClient.requestWithCookieBody(t, currentCookie, http.MethodGet, "/api/auth/session")
	requireSessionInvalid(t, dsn, currentCookie, status, body)

	// 审计：iam.user_role_status 落在目标用户上（《用户与登录》）。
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
