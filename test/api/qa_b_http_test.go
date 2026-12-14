package api_test

// 独立验证（t34）：B 包 HTTP 契约（真实二进制 + 真 PG + 真实会话/CSRF）。
// 期望来自 08 §0.1/§2.12-7/§2.19/§2.15、private.yaml/public.yaml 与 ADR-023~027。

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func (f *w4PermFixture) qaDoWithHeaders(t *testing.T, key, method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	session := f.sessions[key]
	f.st.useJar(session.jar)
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.st.baseURL+path, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-CSRF-Token", session.csrf)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.st.client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	payload, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, payload
}

func TestQABUserPatchContractAndAudit(t *testing.T) {
	f := newW4PermFixture(t)
	leaderPath := "/api/users/" + f.users.leader

	resp, payload := f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"name": "新姓名"})
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"email": "x@y.invalid"})
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"role": "TEACHER"})
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"status": "LEFT"})
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"student_id": "2205900001"})
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")

	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"username": "ab"})
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"username": "W4_PERM_MEMBER"})
	requireW4Problem(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS")
	resp, payload = f.doAs(t, "admin", http.MethodPatch, leaderPath, map[string]any{"username": "qa_b_admin_rename"})
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

	resp, payload = f.doAs(t, "leader", http.MethodPatch, leaderPath, map[string]any{"username": "qa_b_http_leader"})
	requireW4Status(t, resp, payload, http.StatusOK)
	var updated struct {
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	if err := json.Unmarshal(payload, &updated); err != nil {
		t.Fatalf("decode updated user: %v (%s)", err, payload)
	}
	if updated.Username != "qa_b_http_leader" || updated.Name != "W4 学生组长" {
		t.Fatalf("updated user = %+v", updated)
	}

	var audits int
	if err := f.conn.QueryRow(t.Context(),
		"SELECT count(*) FROM ops.operation_logs WHERE action='iam.username.update' AND target_id=$1",
		f.users.leader).Scan(&audits); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if audits != 1 {
		t.Fatalf("username audit rows = %d, want 1", audits)
	}

	// 旧名释放：旧名登录失败、新名登录成功；改名前建立的会话仍可用。
	f.st.resetCookies(t)
	if status, body := f.st.loginStatus(t, "w4_perm_leader", w4PermPassword); status != http.StatusUnauthorized {
		t.Fatalf("old username login = %d (%s), want 401", status, body)
	}
	f.st.resetCookies(t)
	if status, body := f.st.loginStatus(t, "qa_b_http_leader", w4PermPassword); status != http.StatusOK {
		t.Fatalf("new username login = %d (%s), want 200", status, body)
	}
	f.st.useJar(f.sessions["leader"].jar)
	resp, payload = f.doAs(t, "leader", http.MethodGet, leaderPath, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
}

func TestQABUserDetailAndTeamContract(t *testing.T) {
	f := newW4PermFixture(t)
	f.exec(t, "UPDATE iam.users SET student_id='2205900002' WHERE id=$1::uuid", f.users.leader)
	leaderPath := "/api/users/" + f.users.leader

	self := f.qaGetUser(t, "leader", leaderPath)
	if self.StudentID != "2205900002" {
		t.Fatalf("self student_id = %q, want 2205900002", self.StudentID)
	}
	if self.HasEmail {
		t.Fatalf("user detail still exposes email: %+v", self.Raw)
	}
	if self.AdminClass == nil || self.AdminClass.ID != f.classA || self.ElectiveClass == nil || self.ElectiveClass.ID != f.elective {
		t.Fatalf("class refs = %+v / %+v", self.AdminClass, self.ElectiveClass)
	}

	peer := f.qaGetUser(t, "member", leaderPath)
	if peer.StudentID != "" {
		t.Fatalf("peer sees student_id %q, want hidden/null", peer.StudentID)
	}
	for _, key := range []string{"teacher", "assistant", "admin"} {
		staffView := f.qaGetUser(t, key, leaderPath)
		if staffView.StudentID != "2205900002" {
			t.Fatalf("%s student_id = %q, want 2205900002", key, staffView.StudentID)
		}
		if staffView.HasEmail {
			t.Fatalf("%s response exposes email", key)
		}
	}

	// 团队反查：队长/成员/无队/未知/匿名/教师可读。
	leaderTeam := f.qaGetTeam(t, "leader", f.users.leader)
	if leaderTeam.Team == nil || leaderTeam.Team.ID != f.leaderTeamID || leaderTeam.Team.Role != "LEADER" || leaderTeam.Team.JoinedAt == "" {
		t.Fatalf("leader team = %+v", leaderTeam)
	}
	kickeeTeam := f.qaGetTeam(t, "member", f.users.kickee)
	if kickeeTeam.Team == nil || kickeeTeam.Team.Role != "MEMBER" {
		t.Fatalf("kickee team = %+v", kickeeTeam)
	}
	otherTeam := f.qaGetTeam(t, "other", f.users.other)
	if otherTeam.Team != nil {
		t.Fatalf("user without team = %+v, want null", otherTeam)
	}
	teacherTeam := f.qaGetTeam(t, "teacher", f.users.leader)
	if teacherTeam.Team == nil {
		t.Fatalf("teacher cannot read public team: %+v", teacherTeam)
	}

	resp, payload := f.doAs(t, "member", http.MethodGet, "/api/users/01930000-0000-7000-8000-000000000999/team", nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/users/"+f.users.leader+"/team", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
}

type qaUserView struct {
	StudentID     string
	HasEmail      bool
	AdminClass    *struct{ ID, Name string }
	ElectiveClass *struct{ ID, Name string }
	Raw           map[string]any
}

func (f *w4PermFixture) qaGetUser(t *testing.T, key, path string) qaUserView {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, path, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		t.Fatalf("decode user: %v (%s)", err, payload)
	}
	view := qaUserView{Raw: raw}
	if v, ok := raw["student_id"].(string); ok {
		view.StudentID = v
	}
	_, view.HasEmail = raw["email"]
	if c, ok := raw["admin_class"].(map[string]any); ok {
		view.AdminClass = &struct{ ID, Name string }{ID: stringField(c, "id"), Name: stringField(c, "name")}
	}
	if c, ok := raw["elective_class"].(map[string]any); ok {
		view.ElectiveClass = &struct{ ID, Name string }{ID: stringField(c, "id"), Name: stringField(c, "name")}
	}
	return view
}

type qaTeamView struct {
	Team *struct {
		ID       string
		Name     string
		Role     string
		JoinedAt string
	}
}

func (f *w4PermFixture) qaGetTeam(t *testing.T, key, userID string) qaTeamView {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/users/"+userID+"/team", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var raw struct {
		Team *struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Role     string `json:"role"`
			JoinedAt string `json:"joined_at"`
		} `json:"team"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		t.Fatalf("decode team: %v (%s)", err, payload)
	}
	if raw.Team == nil {
		return qaTeamView{}
	}
	return qaTeamView{Team: &struct {
		ID       string
		Name     string
		Role     string
		JoinedAt string
	}{raw.Team.ID, raw.Team.Name, raw.Team.Role, raw.Team.JoinedAt}}
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func TestQABRosterImportNoLocationAndLimits(t *testing.T) {
	f := newW4PermFixture(t)
	roster := []byte("学号,姓名,学院,专业,班级\n2205900001,名单甲,信息,计科,QA-B-HTTP\n")
	resp, payload := f.w7RosterUpload(t, "admin", "ADMIN", "qa-b-roster.csv", roster)
	requireW4Status(t, resp, payload, http.StatusCreated)
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("roster import 201 Location = %q, want none (t26)", loc)
	}

	big := bytes.Repeat([]byte("x"), 5*1024*1024+1)
	resp, payload = f.w7RosterUpload(t, "admin", "ADMIN", "qa-b-big.csv", big)
	requireW4Problem(t, resp, payload, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")

	// 匿名认领 201 不带 Location / 不建会话。
	resp, payload = f.doAnonymous(t, http.MethodPost, "/api/auth/claim-registrations", map[string]any{
		"student_id": "2205900001", "name": "名单甲", "username": "qa_b_claim", "password": "password-2026",
	})
	requireW4Status(t, resp, payload, http.StatusCreated)
	if loc := resp.Header.Get("Location"); loc != "" {
		t.Fatalf("claim 201 Location = %q, want none", loc)
	}
	if cookies := resp.Header.Values("Set-Cookie"); len(cookies) != 0 {
		t.Fatalf("claim created a session: %v", cookies)
	}
}

func TestQABEntryNoRateLimitAndExportQuota(t *testing.T) {
	f := newW4PermFixture(t)

	// 登录不再有入口 429：连续失败后正确密码仍 200。
	f.st.resetCookies(t)
	for i := 0; i < 6; i++ {
		if status, body := f.st.loginStatus(t, "w4_perm_admin", "wrong-password"); status == http.StatusTooManyRequests {
			t.Fatalf("login attempt %d returned 429 (%s); entry rate limiting must be gone", i+1, body)
		}
	}
	f.st.resetCookies(t)
	if status, body := f.st.loginStatus(t, "w4_perm_admin", w4PermPassword); status != http.StatusOK {
		t.Fatalf("login after failures = %d (%s), want 200", status, body)
	}

	// 普通私有 API 连续请求不出 429。
	for i := 0; i < 30; i++ {
		resp, body := f.doAs(t, "member", http.MethodGet, "/api/users?limit=1", nil)
		if resp.StatusCode == http.StatusTooManyRequests {
			t.Fatalf("private request %d returned 429 (%s)", i+1, body)
		}
	}

	// 导出：同一用户已有进行中作业时，新请求 409 FAILED_PRECONDITION（配额保留）。
	first, firstBody := f.qaDoWithHeaders(t, "leader", http.MethodPost, "/api/export-jobs",
		map[string]any{"target_type": "USER", "format": "CSV"},
		map[string]string{"Idempotency-Key": "qa-b-export-1"})
	requireW4Status(t, first, firstBody, http.StatusAccepted)

	// 409 的前置条件必须由数据给定，不能靠两次请求的先后：真实 worker 处理一个 0 行导出
	// 与第二次请求同为毫秒级，先跑完就落进「无进行中作业」的合法分支（08 §2.15-4 只拦
	// QUEUED/RUNNING）。这里直接落一条 QUEUED 行——没有 River 作业，worker 永远不会领走。
	inflightID := uuid.NewString()
	f.exec(t, "INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status) VALUES ($1::uuid,$2::uuid,'USER','CSV','SINGLE_FILE','QUEUED')",
		inflightID, f.users.member)
	second, secondBody := f.qaDoWithHeaders(t, "member", http.MethodPost, "/api/export-jobs",
		map[string]any{"target_type": "USER", "format": "CSV"},
		map[string]string{"Idempotency-Key": "qa-b-export-2"})
	requireW4Problem(t, second, secondBody, http.StatusConflict, "FAILED_PRECONDITION")

	// 配额是「进行中」而不是「创建过就永久占位」：作业结束后同一用户可再次创建。
	f.exec(t, "UPDATE export.export_jobs SET status='SUCCEEDED', finished_at=now() WHERE id=$1::uuid", inflightID)
	third, thirdBody := f.qaDoWithHeaders(t, "member", http.MethodPost, "/api/export-jobs",
		map[string]any{"target_type": "USER", "format": "CSV"},
		map[string]string{"Idempotency-Key": "qa-b-export-3"})
	requireW4Status(t, third, thirdBody, http.StatusAccepted)
}
