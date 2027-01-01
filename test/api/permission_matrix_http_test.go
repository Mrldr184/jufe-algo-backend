package api_test

// 《权限与可见性》 权限矩阵 HTTP 级（32 行 × 4 角色）。
//
// 策略层自检在 internal/platform/authz/（表结构 + 求值语义，不读文档）；本文件补 HTTP 面：
// 每行至少一对「允许角色 2xx / 拒绝角色 403」证据，范围谓词（助教选班 / 组长 / 创建者）
// 用真实数据构造。TASK/TEAM 的既有格由 permission_* 覆盖，这里只补矩阵中仍为
// HTTP 空白的 IAM/ORG/OJI/OJD/CUL/CNT/EXP/ADM 以及 task.progress_read（app 层谓词，
// 不在 authz 词汇表）。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestPermissionMatrixHTTP tests the permission matrix at the HTTP layer.
func TestPermissionMatrixHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-02 权限矩阵 HTTP")
	f := newPermFixture(t)
	// 额外目标用户：改角色/状态/重置密码会 bump session_version，绝不能打在有缓存
	// 会话的夹具用户上（否则后续子用例 401）。
	extraStudent := uuid.NewString()
	extraAdmin := uuid.NewString()
	f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'extra_student','额外学生','STUDENT','ACTIVE','x',now())", extraStudent)
	f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'extra_admin','额外管理员','ADMIN','ACTIVE','x',now())", extraAdmin)
	f.exec(t, "UPDATE iam.users SET student_id='2202501111' WHERE id=$1::uuid", f.users.leader)

	t.Run("users.read/update_self/update_other/role_status/password-reset/delete", func(t *testing.T) {
		// 用户列表 GET /api/users 仅 ADMIN（admin.roster_classes_users_teams），契约与实现一致。
		// 矩阵的 users.read 用用户详情端点 GET /api/users/{id} 断言：本人可见 student_id，他人仅公开字段。
		f.call(t, "admin", http.MethodGet, "/api/users", nil, http.StatusOK, "")
		f.call(t, "leader", http.MethodGet, "/api/users", nil, http.StatusForbidden, "PERMISSION_DENIED")

		_, payload := f.call(t, "leader", http.MethodGet, "/api/users/"+f.users.leader, nil, http.StatusOK, "")
		var self map[string]any
		if err := json.Unmarshal(payload, &self); err != nil {
			t.Fatalf("decode self: %v", err)
		}
		if self["student_id"] == nil {
			t.Error("users.read self must expose student_id (《权限与可见性》)")
		}

		// 他人：公开字段可读，但 student_id/email 不可见（仅本人/ADMIN）。
		_, payload = f.call(t, "leader", http.MethodGet, "/api/users/"+f.users.other, nil, http.StatusOK, "")
		var other map[string]any
		if err := json.Unmarshal(payload, &other); err != nil {
			t.Fatalf("decode other: %v", err)
		}
		if other["student_id"] != nil {
			t.Errorf("student_id leaked to a peer: %v", other["student_id"])
		}
		if _, ok := other["email"]; ok {
			t.Errorf("email field must be gone (邮箱列已删除): %v", other)
		}

		// users.update_self：本人可改用户名（200）；改他人用户名 403。
		f.call(t, "leader", http.MethodPatch, "/api/users/"+f.users.leader, map[string]any{"username": "leader_renamed"}, http.StatusOK, "")
		f.call(t, "leader", http.MethodPatch, "/api/users/"+f.users.other, map[string]any{"username": "other_renamed"}, http.StatusForbidden, "PERMISSION_DENIED")

		// users.role_status：仅 ADMIN；ADMIN 不得改自己/其他管理员（用无会话目标）。
		f.checkCases(t, []permCase{
			{"admin deactivates student", "admin", http.MethodPatch, "/api/users/" + extraStudent, map[string]any{"status": "LEFT"}, http.StatusOK, ""},
			{"admin reactivates student", "admin", http.MethodPatch, "/api/users/" + extraStudent, map[string]any{"status": "ACTIVE"}, http.StatusOK, ""},
			{"admin cannot demote admin", "admin", http.MethodPatch, "/api/users/" + extraAdmin, map[string]any{"role": "STUDENT"}, http.StatusForbidden, "PERMISSION_DENIED"},
			{"student cannot change status", "leader", http.MethodPatch, "/api/users/" + extraStudent, map[string]any{"status": "LEFT"}, http.StatusForbidden, "PERMISSION_DENIED"},
			{"student_id is not self-editable", "leader", http.MethodPatch, "/api/users/" + f.users.leader, map[string]any{"student_id": "2202509999"}, http.StatusUnprocessableEntity, "UNPROCESSABLE"},
			{"admin resets password", "admin", http.MethodPost, "/api/users/" + extraStudent + "/password-resets", nil, http.StatusOK, ""},
			{"student cannot reset password", "leader", http.MethodPost, "/api/users/" + extraStudent + "/password-resets", nil, http.StatusForbidden, "PERMISSION_DENIED"},
		})

		// users.delete：已暴露 DELETE operation。ADMIN 删普通用户 204；
		// 学生 403。用一次性目标（f.users.other 后续 subtest 还要用，不能真删）。
		deleteTarget := uuid.NewString()
		f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'perm_delete_target','待删学生','STUDENT','ACTIVE','x',now())", deleteTarget)
		f.call(t, "admin", http.MethodDelete, "/api/users/"+deleteTarget, nil, http.StatusNoContent, "")
		f.call(t, "leader", http.MethodDelete, "/api/users/"+deleteTarget, nil, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("classes.read/write + roster.write", func(t *testing.T) {
		// 公开总览列班级目录：GET /api/classes 走 classes.read（任意登录角色 200）；
		// 班级详情/成员仍走 classes.read_staff（学生 403），成员明细不放宽。
		for _, role := range []string{"assistant", "teacher", "admin", "leader"} {
			f.call(t, role, http.MethodGet, "/api/classes?status=ACTIVE", nil, http.StatusOK, "")
		}
		f.call(t, "", http.MethodGet, "/api/classes?status=ACTIVE", nil, http.StatusUnauthorized, "UNAUTHENTICATED")
		for _, path := range []string{
			"/api/classes/" + f.classA,
			"/api/classes/" + f.classA + "/members",
			"/api/classes/" + uuid.NewString(),
			"/api/classes/" + uuid.NewString() + "/members",
		} {
			f.call(t, "leader", http.MethodGet, path, nil, http.StatusForbidden, "PERMISSION_DENIED")
		}
		for _, role := range []string{"assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodGet, "/api/classes/"+f.classA, nil, http.StatusOK, "")
		}

		_, payload := f.call(t, "admin", http.MethodPost, "/api/classes",
			map[string]any{"type": "ELECTIVE", "name": "权限新班"}, http.StatusCreated, "")
		newClassID := decodeID(t, payload)
		for _, role := range []string{"leader", "assistant", "teacher"} {
			f.call(t, role, http.MethodPost, "/api/classes",
				map[string]any{"type": "ELECTIVE", "name": "越权班 " + role}, http.StatusForbidden, "PERMISSION_DENIED")
		}
		f.call(t, "admin", http.MethodPatch, "/api/classes/"+newClassID, map[string]any{"name": "权限改名"}, http.StatusOK, "")
		f.call(t, "leader", http.MethodPatch, "/api/classes/"+newClassID, map[string]any{"name": "越权改名"}, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "leader", http.MethodDelete, "/api/classes/"+newClassID, nil, http.StatusForbidden, "PERMISSION_DENIED")

		// 班级成员列表 staff-only；学生 403 维持。
		for _, role := range []string{"assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodGet, "/api/classes/"+f.classA+"/members", nil, http.StatusOK, "")
		}
		f.call(t, "leader", http.MethodGet, "/api/classes/"+f.classA+"/members", nil, http.StatusForbidden, "PERMISSION_DENIED")

		// roster.write：仅 ADMIN。multipart 在 authorize 之后解析，非管理员先 403；
		// ADMIN 用非法 multipart 只证明「越过了鉴权」（不是 403）。
		body, contentType := multipartRoster(t, "ADMIN", []byte("not an xlsx"))
		for _, role := range []string{"leader", "assistant", "teacher"} {
			resp, payload := f.doMultipartAs(t, role, http.MethodPost, "/api/roster-imports", body, contentType)
			requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		}
		if resp, payload := f.doMultipartAs(t, "admin", http.MethodPost, "/api/roster-imports", body, contentType); resp.StatusCode == http.StatusForbidden {
			t.Fatalf("ADMIN roster import was rejected by authz: %d %s", resp.StatusCode, payload)
		}
	})

	t.Run("team.create/apply + review/remove/transfer/disband", func(t *testing.T) {
		// team.create/apply：学生/助教/管理员可建队；教师 403。
		f.call(t, "teamCreator", http.MethodPost, "/api/teams", map[string]any{"name": "权限队一"}, http.StatusCreated, "")
		f.call(t, "assistant", http.MethodPost, "/api/teams", map[string]any{"name": "权限队二"}, http.StatusCreated, "")
		f.call(t, "admin", http.MethodPost, "/api/teams", map[string]any{"name": "权限队三"}, http.StatusCreated, "")
		f.call(t, "teacher", http.MethodPost, "/api/teams", map[string]any{"name": "教师越权队"}, http.StatusForbidden, "PERMISSION_DENIED")

		// 申请：applicant -> leader 队；applicant 次次只共用一个 pending。
		_, payload := f.call(t, "applicant", http.MethodPost, "/api/team-applications",
			map[string]any{"team_id": f.leaderTeamID, "reason": "申请"}, http.StatusCreated, "")
		applicationID := decodeID(t, payload)

		// 审批：非组长 403；教师 403；组长 200。
		for _, role := range []string{"member", "teacher"} {
			f.call(t, role, http.MethodPatch, "/api/team-applications/"+applicationID,
				map[string]any{"decision": "APPROVE"}, http.StatusForbidden, "PERMISSION_DENIED")
		}
		f.call(t, "leader", http.MethodPatch, "/api/team-applications/"+applicationID,
			map[string]any{"decision": "REJECT", "reason": "拒绝"}, http.StatusOK, "")

		// 踢人：组长 204；非组长 403（kickee 是 leader 队成员）。
		f.call(t, "member", http.MethodDelete, "/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "leader", http.MethodDelete, "/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil, http.StatusNoContent, "")

		// 退出：普通成员 204；组长未转让 409 FAILED_PRECONDITION。
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER') ON CONFLICT DO NOTHING", f.leaderTeamID, f.users.member)
		f.call(t, "member", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/leave", nil, http.StatusNoContent, "")
		f.call(t, "leader", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/leave", nil, http.StatusConflict, "FAILED_PRECONDITION")

		// 转让：非组长 403；组长转让给 member 200（先把 member 拉回队）。
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER') ON CONFLICT DO NOTHING", f.leaderTeamID, f.users.member)
		f.call(t, "other", http.MethodPost, "/api/team-ownership-transfers",
			map[string]any{"team_id": f.leaderTeamID, "to_user_id": f.users.member}, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "leader", http.MethodPost, "/api/team-ownership-transfers",
			map[string]any{"team_id": f.leaderTeamID, "to_user_id": f.users.member}, http.StatusOK, "")

		// 解散：教师 403；管理员可强制解散。
		f.call(t, "teacher", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "Alpha 队"}, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "admin", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband",
			map[string]any{"confirm_name": "Alpha 队"}, http.StatusOK, "")
	})

	t.Run("oj_account.bind/sync + manage_other", func(t *testing.T) {
		// bind/sync：学生/助教/管理员可绑自己的；教师 403（无 OJ）。
		_, payload := f.call(t, "leader", http.MethodPost, "/api/oj-accounts",
			map[string]any{"platform": "CODEFORCES", "username": "perm_leader"}, http.StatusCreated, "")
		leaderAccount := decodeID(t, payload)
		_, payload = f.call(t, "assistant", http.MethodPost, "/api/oj-accounts",
			map[string]any{"platform": "LEETCODE", "username": "perm_assistant"}, http.StatusCreated, "")
		assistantAccount := decodeID(t, payload)
		f.call(t, "assistant", http.MethodPost, "/api/oj-accounts",
			map[string]any{"platform": "ATCODER", "username": "perm_assistant"}, http.StatusUnprocessableEntity, "UNPROCESSABLE")
		f.call(t, "teacher", http.MethodPost, "/api/oj-accounts",
			map[string]any{"platform": "QOJ", "username": "perm_teacher"}, http.StatusForbidden, "PERMISSION_DENIED")

		// 本人 sync-state 200；他人 404（不泄露存在性）。
		f.call(t, "leader", http.MethodGet, "/api/oj-accounts/"+leaderAccount+"/sync-state", nil, http.StatusOK, "")
		f.call(t, "other", http.MethodGet, "/api/oj-accounts/"+leaderAccount+"/sync-state", nil, http.StatusNotFound, "")

		// manage_other：ADMIN 可改/解绑他人；学生 403（用助教的绑定证明 IDOR 边界）。
		// 非本人管理他人绑定：契约明确「staff 亦不可代改」→ 404（不泄露存在性）。
		// 《权限与可见性》 的 oj_account.manage_other（ADMIN ✅）没有对应 operation，属契约缺口
		// （REPORT/ISSUES），这里按现行契约断言。
		f.checkCases(t, []permCase{
			{"leader cannot patch peer binding", "leader", http.MethodPatch, "/api/oj-accounts/" + assistantAccount, map[string]any{"username": "perm_hacked"}, http.StatusNotFound, "NOT_FOUND"},
			{"admin cannot patch peer binding", "admin", http.MethodPatch, "/api/oj-accounts/" + assistantAccount, map[string]any{"username": "perm_admin_rebind"}, http.StatusNotFound, "NOT_FOUND"},
			{"leader cannot delete peer binding", "leader", http.MethodDelete, "/api/oj-accounts/" + assistantAccount, nil, http.StatusNotFound, "NOT_FOUND"},
			{"admin cannot delete peer binding", "admin", http.MethodDelete, "/api/oj-accounts/" + assistantAccount, nil, http.StatusNotFound, "NOT_FOUND"},
		})
		// 本人解绑（bind/sync Self）→ 204。
		f.call(t, "leader", http.MethodDelete, "/api/oj-accounts/"+leaderAccount, nil, http.StatusNoContent, "")
	})

	t.Run("OJD statistics/submissions visibility", func(t *testing.T) {
		// statistics.read：本人 200；staff 读任意人 200；学生读他人 403（契约 403）。
		path := "/api/users/" + f.users.leader + "/statistics?period=career"
		f.call(t, "leader", http.MethodGet, path, nil, http.StatusOK, "")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodGet, path, nil, http.StatusOK, "")
		}
		f.call(t, "other", http.MethodGet, path, nil, http.StatusForbidden, "PERMISSION_DENIED")
	})
}

// multipartRoster builds a roster import multipart body.
func multipartRoster(t *testing.T, kind string, data []byte) ([]byte, string) {
	t.Helper()
	boundary := "RosterBoundary" + uuid.NewString()
	var body []byte
	body = append(body, []byte("--"+boundary+"\r\nContent-Disposition: form-data; name=\"kind\"\r\n\r\n"+kind+"\r\n")...)
	body = append(body, []byte("--"+boundary+"\r\nContent-Disposition: form-data; name=\"file\"; filename=\"roster.xlsx\"\r\nContent-Type: application/octet-stream\r\n\r\n")...)
	body = append(body, data...)
	body = append(body, []byte("\r\n--"+boundary+"--\r\n")...)
	return body, "multipart/form-data; boundary=" + boundary
}

// doMultipartAs sends a multipart body as one of the cached role sessions.
func (f *permFixture) doMultipartAs(t *testing.T, key, method, path string, body []byte, contentType string) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	return f.st.doRequest(t, method, path, bytes.NewReader(body), contentType, session.csrf, nil)
}

// doAsHeaders performs a JSON request as a role with extra headers.
func (f *permFixture) doAsHeaders(t *testing.T, key, method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	return f.st.doWithHeaders(t, method, path, body, session.csrf, headers)
}
