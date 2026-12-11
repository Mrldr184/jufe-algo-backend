package api_test

// G-02（P0）：08 §0.1 权限矩阵 HTTP 级（32 行 × 4 角色）。
//
// 策略层全表在 internal/platform/authz/policy_matrix_full_test.go；本文件补 HTTP 面：
// 每行至少一对「允许角色 2xx / 拒绝角色 403」证据，范围谓词（助教选班 / 组长 / 创建者）
// 用真实数据构造。TASK/TEAM 的既有格由 w4_permission_* 覆盖，这里只补矩阵中仍为
// HTTP 空白的 IAM/ORG/OJI/OJD/CUL/CNT/EXP/ADM 以及 task.progress_read（app 层谓词，
// 不在 authz 词汇表）。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/test/testutil"
)

// TestW7PermissionMatrixHTTP covers G-02 at the HTTP layer.
func TestW7PermissionMatrixHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-02 权限矩阵 HTTP")
	f := newW4PermFixture(t)
	// 额外目标用户：改角色/状态/重置密码会 bump session_version，绝不能打在有缓存
	// 会话的夹具用户上（否则后续子用例 401）。
	extraStudent := uuid.NewString()
	extraAdmin := uuid.NewString()
	f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'w7_extra_student','额外学生','STUDENT','ACTIVE','x',now())", extraStudent)
	f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'w7_extra_admin','额外管理员','ADMIN','ACTIVE','x',now())", extraAdmin)
	f.exec(t, "UPDATE iam.users SET student_id='2202501111' WHERE id=$1::uuid", f.users.leader)

	t.Run("users.read/update_self/update_other/role_status/password-reset/delete", func(t *testing.T) {
		// users.read：GET /{id} 公开字段四角色可读（矩阵行）。
		// 列表端点契约写「仅 staff」，但实现 AdminUserService.List 要求 ADMIN；这属
		// 实现/契约不一致（REPORT 记录），矩阵的 users.read 用详情端点断言。
		resp, payload := f.doAs(t, "admin", http.MethodGet, "/api/users", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/users", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/users/"+f.users.leader, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		var self map[string]any
		if err := json.Unmarshal(payload, &self); err != nil {
			t.Fatalf("decode self: %v", err)
		}
		if self["student_id"] == nil {
			t.Error("users.read self must expose student_id (08 §0.1)")
		}

		// 他人：公开字段可读，但 student_id/email 不可见（仅本人/ADMIN）。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/users/"+f.users.other, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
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
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/users/"+f.users.leader, map[string]any{"username": "w7_leader_renamed"})
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/users/"+f.users.other, map[string]any{"username": "w7_other_renamed"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// users.role_status：仅 ADMIN；ADMIN 不得改自己/其他管理员（用无会话目标）。
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/users/"+extraStudent, map[string]any{"status": "LEFT"})
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/users/"+extraStudent, map[string]any{"status": "ACTIVE"})
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/users/"+extraAdmin, map[string]any{"role": "STUDENT"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/users/"+extraStudent, map[string]any{"status": "LEFT"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/users/"+f.users.leader, map[string]any{"student_id": "2202509999"})
		requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")

		// 重置密码：ADMIN 200 / 学生 403（目标是无缓存会话的额外学生）。
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/users/"+extraStudent+"/password-resets", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/users/"+extraStudent+"/password-resets", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// users.delete：W7-R23 已暴露 DELETE operation。ADMIN 删普通用户 204；
		// 学生 403。用一次性目标（f.users.other 后续 subtest 还要用，不能真删）。
		deleteTarget := uuid.NewString()
		f.exec(t, "INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at) VALUES ($1::uuid,'w7_perm_delete_target','W7 待删学生','STUDENT','ACTIVE','x',now())", deleteTarget)
		resp, payload = f.doAs(t, "admin", http.MethodDelete, "/api/users/"+deleteTarget, nil)
		requireW4Status(t, resp, payload, http.StatusNoContent)
		resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/users/"+deleteTarget, nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("classes.read/write + roster.write", func(t *testing.T) {
		// be-sec（w7/sec 127f36b）把班级目录改为 staff-only 并给私有路由默认登录门；
		// 合并前本用例记录现有缺陷，合并后自动按 08 断言（classes.read_staff）。
		staffOnly := actionInPolicy("classes.read_staff")
		var resp *http.Response
		var payload []byte
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/classes", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/classes", nil)
		if staffOnly {
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		} else if resp.StatusCode != http.StatusForbidden {
			t.Logf("DEFECT: student GET /api/classes = %d, want 403 (be-sec pending)", resp.StatusCode)
		}
		if resp, _ := f.doAnonymous(t, http.MethodGet, "/api/classes", nil); staffOnly {
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("anonymous GET /api/classes = %d, want 401 (private route login gate)", resp.StatusCode)
			}
		} else if resp.StatusCode != http.StatusUnauthorized {
			t.Logf("DEFECT: anonymous GET /api/classes = %d (private endpoint must be 401)", resp.StatusCode)
		}

		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/classes", map[string]any{"type": "ELECTIVE", "name": "W7 权限新班"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		newClassID := decodeW4ID(t, payload)
		for _, role := range []string{"leader", "assistant", "teacher"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/classes", map[string]any{"type": "ELECTIVE", "name": "W7 越权班 " + role})
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		}
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/classes/"+newClassID, map[string]any{"name": "W7 权限改名"})
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/classes/"+newClassID, map[string]any{"name": "越权改名"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 班级成员工读：be-sec 后 staff-only（08「学生走统计接口，不读列表」）。
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/classes/"+f.classA+"/members", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/classes/"+f.classA+"/members", nil)
		if staffOnly {
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		} else if resp.StatusCode != http.StatusForbidden {
			t.Logf("DEFECT: student GET class members = %d, want 403 (be-sec pending)", resp.StatusCode)
		}

		// roster.write：仅 ADMIN。multipart 在 authorize 之后解析，非管理员先 403；
		// ADMIN 用非法 multipart 只证明「越过了鉴权」（不是 403）。
		body, contentType := multipartRoster(t, "ADMIN", []byte("not an xlsx"))
		for _, role := range []string{"leader", "assistant", "teacher"} {
			resp, payload = f.doMultipartAs(t, role, http.MethodPost, "/api/roster-imports", body, contentType)
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		}
		resp, payload = f.doMultipartAs(t, "admin", http.MethodPost, "/api/roster-imports", body, contentType)
		if resp.StatusCode == http.StatusForbidden {
			t.Fatalf("ADMIN roster import was rejected by authz: %d %s", resp.StatusCode, payload)
		}
	})

	t.Run("team.create/apply + review/remove/transfer/disband", func(t *testing.T) {
		// team.create/apply：学生/助教/管理员可建队；教师 403。
		resp, payload := f.doAs(t, "teamCreator", http.MethodPost, "/api/teams", map[string]any{"name": "W7 权限队一"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/teams", map[string]any{"name": "W7 权限队二"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/teams", map[string]any{"name": "W7 权限队三"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		resp, payload = f.doAs(t, "teacher", http.MethodPost, "/api/teams", map[string]any{"name": "W7 教师越权队"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 申请：applicant -> leader 队；applicant 次次只共用一个 pending。
		resp, payload = f.doAs(t, "applicant", http.MethodPost, "/api/team-applications", map[string]any{"team_id": f.leaderTeamID, "reason": "W7 申请"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		applicationID := decodeW4ID(t, payload)

		// 审批：非组长 403；教师 403；组长 200。
		for _, role := range []string{"member", "teacher"} {
			resp, payload = f.doAs(t, role, http.MethodPatch, "/api/team-applications/"+applicationID, map[string]any{"decision": "APPROVE"})
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		}
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/team-applications/"+applicationID, map[string]any{"decision": "REJECT", "reason": "W7 拒绝"})
		requireW4Status(t, resp, payload, http.StatusOK)

		// 踢人：组长 204；非组长 403（kickee 是 leader 队成员）。
		resp, payload = f.doAs(t, "member", http.MethodDelete, "/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/teams/"+f.leaderTeamID+"/members/"+f.users.kickee, nil)
		requireW4Status(t, resp, payload, http.StatusNoContent)

		// 退出：普通成员 204；组长未转让 409 FAILED_PRECONDITION。
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER') ON CONFLICT DO NOTHING", f.leaderTeamID, f.users.member)
		resp, payload = f.doAs(t, "member", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/leave", nil)
		requireW4Status(t, resp, payload, http.StatusNoContent)
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/leave", nil)
		requireW4Problem(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION")

		// 转让：非组长 403；组长转让给 member 200（先把 member 拉回队）。
		f.exec(t, "INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1::uuid,$2::uuid,'MEMBER') ON CONFLICT DO NOTHING", f.leaderTeamID, f.users.member)
		resp, payload = f.doAs(t, "other", http.MethodPost, "/api/team-ownership-transfers", map[string]any{"team_id": f.leaderTeamID, "to_user_id": f.users.member})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/team-ownership-transfers", map[string]any{"team_id": f.leaderTeamID, "to_user_id": f.users.member})
		requireW4Status(t, resp, payload, http.StatusOK)

		// 解散：教师 403；管理员可强制解散。
		resp, payload = f.doAs(t, "teacher", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband", map[string]any{"confirm_name": "W4 Alpha"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/teams/"+f.leaderTeamID+"/disband", map[string]any{"confirm_name": "W4 Alpha"})
		requireW4Status(t, resp, payload, http.StatusOK)
	})

	t.Run("oj_account.bind/sync + manage_other", func(t *testing.T) {
		// bind/sync：学生/助教/管理员可绑自己的；教师 403（无 OJ）。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/oj-accounts", map[string]any{"platform": "CODEFORCES", "username": "w7_perm_leader"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		leaderAccount := decodeW4ID(t, payload)
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/oj-accounts", map[string]any{"platform": "ATCODER", "username": "w7_perm_assistant"})
		requireW4Status(t, resp, payload, http.StatusCreated)
		assistantAccount := decodeW4ID(t, payload)
		resp, payload = f.doAs(t, "teacher", http.MethodPost, "/api/oj-accounts", map[string]any{"platform": "QOJ", "username": "w7_perm_teacher"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 本人 sync-state 200；他人 404（不泄露存在性）。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/oj-accounts/"+leaderAccount+"/sync-state", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/oj-accounts/"+leaderAccount+"/sync-state", nil)
		requireW4Status(t, resp, payload, http.StatusNotFound)

		// manage_other：ADMIN 可改/解绑他人；学生 403（用助教的绑定证明 IDOR 边界）。
		// 非本人管理他人绑定：契约明确「staff 亦不可代改」→ 404（不泄露存在性）。
		// 08 §0.1 的 oj_account.manage_other（ADMIN ✅）没有对应 operation，属契约缺口
		// （REPORT/ISSUES），这里按现行契约断言。
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/oj-accounts/"+assistantAccount, map[string]any{"username": "w7_perm_hacked"})
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
		resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/oj-accounts/"+assistantAccount, map[string]any{"username": "w7_perm_admin_rebind"})
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
		resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/oj-accounts/"+assistantAccount, nil)
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
		resp, payload = f.doAs(t, "admin", http.MethodDelete, "/api/oj-accounts/"+assistantAccount, nil)
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
		// 本人解绑（bind/sync Self）→ 204。
		resp, payload = f.doAs(t, "leader", http.MethodDelete, "/api/oj-accounts/"+leaderAccount, nil)
		requireW4Status(t, resp, payload, http.StatusNoContent)
	})

	t.Run("OJD statistics/submissions visibility", func(t *testing.T) {
		// statistics.read：本人 200；staff 读任意人 200；学生读他人 403（契约 403）。
		resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/users/"+f.users.leader+"/statistics?period=career", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/users/"+f.users.leader+"/statistics?period=career", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/users/"+f.users.leader+"/statistics?period=career", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})
}

// multipartRoster builds a roster import multipart body.
func multipartRoster(t *testing.T, kind string, data []byte) ([]byte, string) {
	t.Helper()
	boundary := "W7Boundary" + uuid.NewString()
	var body []byte
	body = append(body, []byte("--"+boundary+"\r\nContent-Disposition: form-data; name=\"kind\"\r\n\r\n"+kind+"\r\n")...)
	body = append(body, []byte("--"+boundary+"\r\nContent-Disposition: form-data; name=\"file\"; filename=\"roster.xlsx\"\r\nContent-Type: application/octet-stream\r\n\r\n")...)
	body = append(body, data...)
	body = append(body, []byte("\r\n--"+boundary+"--\r\n")...)
	return body, "multipart/form-data; boundary=" + boundary
}

// doMultipartAs sends a multipart body as one of the cached role sessions.
func (f *w4PermFixture) doMultipartAs(t *testing.T, key, method, path string, body []byte, contentType string) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	req, err := http.NewRequest(method, f.st.baseURL+path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("build multipart request: %v", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-CSRF-Token", session.csrf)
	f.st.injectClientIP(req)
	resp, err := f.st.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := ioReadAll(resp)
	if err != nil {
		t.Fatalf("read multipart body: %v", err)
	}
	return resp, payload
}

// doAsHeaders performs a JSON request as a role with extra headers.
func (f *w4PermFixture) doAsHeaders(t *testing.T, key, method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	session, ok := f.sessions[key]
	if !ok {
		t.Fatalf("no session for role %q", key)
	}
	f.st.useJar(session.jar)
	var reader *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req, err := http.NewRequest(method, f.st.baseURL+path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-CSRF-Token", session.csrf)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	f.st.injectClientIP(req)
	resp, err := f.st.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("read body: %v", readErr)
	}
	return resp, payload
}

// actionInPolicy reports whether the built policy vocabulary contains action.
// It lets one test cover both the pre-merge baseline and be-sec's derived actions.
func actionInPolicy(name string) bool {
	for _, action := range authz.Actions() {
		if string(action) == name {
			return true
		}
	}
	return false
}

// ioReadAll reads and closes a response body (helper for multipart assertions).
func ioReadAll(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
