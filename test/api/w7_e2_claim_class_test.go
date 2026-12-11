package api_test

// G-24（P2，矩阵 A17 / 04 §6 E2）：名单学生（org.students 夹具）→ 学生认领 →
// 登录 → 班级归属 → 统计可见 的 API 级真栈链路。
//
// 规范来源：04 §6 E2「名单导入 → 学生认领 → 登录 → 班级归属」、08 §2.2（认领）、
// 08 §2.4（名单）、08 §2.5（班级成员）、08 §2.10（统计只读）。原 E2 缺口是
// 「认领→班级→统计」没有连成一条 HTTP 链，本文件把四段串起来并逐段断言 DB 事实。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

var w7E2Password = "w7-e2-claim-Passw0rd"

// w7ClaimRegistration performs the anonymous claim registration request.
func w7ClaimRegistration(t *testing.T, st *stack, studentID, name, username, password string) (*http.Response, []byte) {
	t.Helper()
	previous := st.client.Jar
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	st.client.Jar = jar
	defer func() { st.client.Jar = previous }()
	return st.do(t, http.MethodPost, "/api/auth/claim-registrations", map[string]string{
		"student_id": studentID, "name": name, "username": username, "password": password,
	}, "")
}

// TestW7E2ClaimToClassChainG24 covers the E2 chain end to end.
func TestW7E2ClaimToClassChainG24(t *testing.T) {
	st, dsn := startServer(t)
	csrf := st.unlockAdmin(t)

	// ---- 段 1：管理员建班（真实 API），名单学生以夹具落库（等同导入结果） ----
	const className = "W7-E2 计算机2401"
	resp, payload := st.do(t, http.MethodPost, "/api/classes", map[string]any{
		"type": "ADMIN", "name": className, "college": "信息管理学院", "major": "计算机科学与技术",
	}, csrf)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/classes = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	var class struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(payload, &class); err != nil || class.ID == "" {
		t.Fatalf("decode class: %v (%s)", err, payload)
	}
	if class.Name != className {
		t.Fatalf("class name = %q, want %q", class.Name, className)
	}
	insertRosterStudent(t, dsn, "2202506901", "认领学生", className)

	// ---- 段 2：学生认领 → 201 + STUDENT 摘要（无 Location，先验匿名公开接口） ----
	resp, payload = w7ClaimRegistration(t, st, "2202506901", "认领学生", "w7_e2_student", w7E2Password)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("claim = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	if location := resp.Header.Get("Location"); location != "" {
		t.Fatalf("claim must not return Location (00 §5.1 例外), got %q", location)
	}
	var claimed struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Name     string `json:"name"`
		Role     string `json:"role"`
	}
	if err := json.Unmarshal(payload, &claimed); err != nil || claimed.ID == "" {
		t.Fatalf("decode claimed user: %v (%s)", err, payload)
	}
	if claimed.Username != "w7_e2_student" || claimed.Role != "STUDENT" || claimed.Name != "认领学生" {
		t.Fatalf("claimed summary = %+v, want STUDENT/w7_e2_student/认领学生", claimed)
	}

	// ---- 段 3：DB 事实：users.student_id + org.memberships 归属到该行政班 ----
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	var dbStudentID, dbStatus, dbClassID string
	if err := conn.QueryRow(ctx, `
		SELECT u.student_id, u.status, m.admin_class_id::text
		FROM iam.users u JOIN org.memberships m ON m.user_id = u.id
		WHERE u.id = $1::uuid`, claimed.ID).Scan(&dbStudentID, &dbStatus, &dbClassID); err != nil {
		t.Fatalf("read claimed user membership: %v", err)
	}
	if dbStudentID != "2202506901" || dbStatus != "ACTIVE" {
		t.Fatalf("DB user = student_id %q status %q, want 2202506901/ACTIVE", dbStudentID, dbStatus)
	}
	if dbClassID != class.ID {
		t.Fatalf("membership.admin_class_id = %s, want %s (claim 必须进班)", dbClassID, class.ID)
	}
	var membershipRows int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid",
		claimed.ID).Scan(&membershipRows); err != nil {
		t.Fatalf("count memberships: %v", err)
	}
	if membershipRows != 1 {
		t.Fatalf("memberships = %d, want exactly 1", membershipRows)
	}

	// ---- 段 4：登录 → 会话 200，学习端可见自己 ----
	adminJar := st.client.Jar
	studentJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("student cookie jar: %v", err)
	}
	st.client.Jar = studentJar
	csrfStudent, mustChange := st.loginAs(t, "w7_e2_student", w7E2Password)
	// 认领账号首次登录处于强制改密态（IAM 对非管理员创建的账号一律 password_changed_at=NULL）。
	// E2 的「登录」段必须走完这条真实网关：改密后同一会话继续使用。
	if mustChange {
		nextPassword := w7E2Password + "-changed"
		if resp, body := st.do(t, http.MethodPatch, "/api/auth/password", map[string]string{
			"current_password": w7E2Password, "new_password": nextPassword,
		}, csrfStudent); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("first-login password change = %d, want 204; body=%s", resp.StatusCode, body)
		}
		w7E2Password = nextPassword
	}
	resp, payload = st.do(t, http.MethodGet, "/api/auth/session", nil, csrfStudent)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/auth/session = %d; body=%s", resp.StatusCode, payload)
	}

	// ---- 段 5：班级成员可见（不泄露学号/邮箱）+ 班级统计成员数=1 ----
	st.client.Jar = adminJar
	resp, payload = st.do(t, http.MethodGet, "/api/classes/"+class.ID+"/members", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET class members = %d; body=%s", resp.StatusCode, payload)
	}
	var members struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &members); err != nil {
		t.Fatalf("decode class members: %v (%s)", err, payload)
	}
	if len(members.Items) != 1 {
		t.Fatalf("class members = %d, want 1: %s", len(members.Items), payload)
	}
	if members.Items[0]["id"] != claimed.ID || members.Items[0]["username"] != "w7_e2_student" {
		t.Fatalf("class member row = %+v", members.Items[0])
	}
	// 08 §0.1：class members 返回 User，student_id 为 null；email 字段已删除（不出现）。
	if members.Items[0]["student_id"] != nil {
		t.Fatalf("class member list leaks student_id: %s", payload)
	}
	if _, ok := members.Items[0]["email"]; ok {
		t.Fatalf("class member list still carries the removed email field: %s", payload)
	}
	if strings.Contains(string(payload), "2202506901") || strings.Contains(string(payload), "@") {
		t.Fatalf("class member list leaks the roster identity: %s", payload)
	}

	resp, payload = st.do(t, http.MethodGet, "/api/classes/"+class.ID+"/statistics", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET class statistics = %d; body=%s", resp.StatusCode, payload)
	}
	var classStats struct {
		MemberCount int     `json:"member_count"`
		TotalAC     int     `json:"total_ac"`
		WeekAC      int     `json:"week_ac"`
		AvgAC       float64 `json:"avg_ac"`
		Members     []struct {
			UserID  string `json:"user_id"`
			TotalAC int    `json:"total_ac"`
			WeekAC  int    `json:"week_ac"`
		} `json:"members"`
	}
	if err := json.Unmarshal(payload, &classStats); err != nil {
		t.Fatalf("decode class statistics: %v (%s)", err, payload)
	}
	if classStats.MemberCount != 1 || len(classStats.Members) != 1 ||
		classStats.Members[0].UserID != claimed.ID {
		t.Fatalf("class statistics = %+v, want member_count=1 and the claimed user", classStats)
	}
	if classStats.TotalAC != 0 || classStats.WeekAC != 0 || classStats.AvgAC != 0 {
		t.Fatalf("fresh member statistics = total %d week %d avg %v, want zeros",
			classStats.TotalAC, classStats.WeekAC, classStats.AvgAC)
	}

	// ---- 段 6：个人统计（本人读）200，三数为 0 而不是 null ----
	st.client.Jar = studentJar
	resp, payload = st.do(t, http.MethodGet, "/api/users/"+claimed.ID+"/statistics?period=CAREER", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET user statistics = %d; body=%s", resp.StatusCode, payload)
	}
	var userStats struct {
		UserID     string `json:"user_id"`
		Period     string `json:"period"`
		Solved     int    `json:"solved_problems"`
		ACSubmits  int    `json:"ac_submits"`
		Submits    int    `json:"submits"`
		ActiveDays int    `json:"active_days"`
	}
	if err := json.Unmarshal(payload, &userStats); err != nil {
		t.Fatalf("decode user statistics: %v (%s)", err, payload)
	}
	if userStats.UserID != claimed.ID || userStats.Period != "CAREER" ||
		userStats.Solved != 0 || userStats.ACSubmits != 0 || userStats.Submits != 0 {
		t.Fatalf("user statistics = %+v, want CAREER/三数=0（新账号无事实）", userStats)
	}
	// 旧字段整条删除：解码到 map 才能证明它们真的不在响应里（解码进结构体会静默变 0）。
	var userStatsRaw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &userStatsRaw); err != nil {
		t.Fatalf("decode user statistics raw: %v", err)
	}
	for _, retired := range []string{"career_ac", "period_ac", "period_submits", "period_ac_rate"} {
		if _, present := userStatsRaw[retired]; present {
			t.Errorf("user statistics still carries the retired field %q: %s", retired, payload)
		}
	}

	// ---- 反例 1：名单里不存在的学号 → 404 NOT_FOUND（不泄露名单内容） ----
	resp, payload = w7ClaimRegistration(t, st, "2202509999", "查无此人", "w7_e2_ghost", w7E2Password)
	requireProblemCode(t, resp, payload, http.StatusNotFound, "NOT_FOUND", "claim unknown student_id")

	// ---- 反例 2：姓名与名单不匹配 → 422 UNPROCESSABLE，且不创建账号 ----
	resp, payload = w7ClaimRegistration(t, st, "2202506901", "冒名顶替", "w7_e2_imposter", w7E2Password)
	requireProblemCode(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE", "claim wrong name")
	var ghost int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM iam.users WHERE username = 'w7_e2_imposter'").Scan(&ghost); err != nil {
		t.Fatalf("count imposter: %v", err)
	}
	if ghost != 0 {
		t.Fatalf("wrong-name claim created an account")
	}

	// ---- 边界：同一学号重复认领 → 409 ALREADY_EXISTS，且成员行不重复 ----
	resp, payload = w7ClaimRegistration(t, st, "2202506901", "认领学生", "w7_e2_dup", w7E2Password)
	requireProblemCode(t, resp, payload, http.StatusConflict, "ALREADY_EXISTS", "duplicate claim")
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM org.memberships WHERE user_id = $1::uuid",
		claimed.ID).Scan(&membershipRows); err != nil {
		t.Fatalf("re-count memberships: %v", err)
	}
	if membershipRows != 1 {
		t.Fatalf("memberships after duplicate claim = %d, want 1", membershipRows)
	}
}
