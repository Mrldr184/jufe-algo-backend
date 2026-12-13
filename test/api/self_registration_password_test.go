package api_test

// 自主注册（学生认领 / 教师邀请码）的密码由本人设置，第一次登录不得被判为
// 「必须先改密」。这里打真实二进制 + 真实 PostgreSQL（L3），同时核对
// iam.users.password_changed_at 已落库，避免只在响应层做文章。
//
// 机器下发密码的两条路径（seed 初始管理员、管理员重置）仍必须为 true，
// 由 TestMustChangePasswordGateIsEnforced / TestD05ResetPasswordLifecycle 覆盖。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"jufe-algo/test/testutil"
)

func TestSelfRegistrationDoesNotForcePasswordChange(t *testing.T) {
	testutil.RequirePostgres(t, "自主注册不强制改密")
	st, dsn := startServer(t)

	// 学生认领：名单学生 + 本人设置的密码。
	const studentPassword = "self-student-password-2026"
	insertRosterStudent(t, dsn, "2202506911", "自主注册学生", "W7 自主注册 2401")
	resp, payload := w7ClaimRegistration(t, st, "2202506911", "自主注册学生", "w7_self_student", studentPassword)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("claim registration = %d, want 201; body=%s", resp.StatusCode, payload)
	}

	csrf, mustChange := st.loginAs(t, "w7_self_student", studentPassword)
	if mustChange {
		t.Fatal("claim registration must not report must_change_password=true (password was set by the student)")
	}
	if csrf == "" {
		t.Fatal("claim registration login returned an empty csrf_token")
	}
	requireSessionMustChange(t, st, false, "claim registration")
	requirePasswordChangedAtSet(t, dsn, "w7_self_student")

	// 教师邀请码注册：同一套「本人设置密码」语义。
	st.resetCookies(t)
	const teacherPassword = "self-teacher-password-2026"
	insertTeacherInvite(t, dsn, "self-register-invite-2026")
	resp, payload = st.do(t, http.MethodPost, "/api/auth/teacher-registrations", map[string]string{
		"invite_code": "self-register-invite-2026", "username": "w7_self_teacher",
		"name": "自主注册教师", "password": teacherPassword,
	}, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("teacher registration = %d, want 201; body=%s", resp.StatusCode, payload)
	}
	_, mustChange = st.loginAs(t, "w7_self_teacher", teacherPassword)
	if mustChange {
		t.Fatal("teacher registration must not report must_change_password=true (password was set by the teacher)")
	}
	requireSessionMustChange(t, st, false, "teacher registration")
	requirePasswordChangedAtSet(t, dsn, "w7_self_teacher")
}

// requireSessionMustChange asserts GET /api/auth/session carries the expected flag.
func requireSessionMustChange(t *testing.T, st *stack, want bool, what string) {
	t.Helper()
	resp, payload := st.do(t, http.MethodGet, "/api/auth/session", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: GET /api/auth/session = %d; body=%s", what, resp.StatusCode, payload)
	}
	var session map[string]any
	if err := json.Unmarshal(payload, &session); err != nil {
		t.Fatalf("%s: decode session: %v (%s)", what, err, payload)
	}
	got, ok := session["must_change_password"].(bool)
	if !ok {
		t.Fatalf("%s: must_change_password missing/not a bool: %s", what, payload)
	}
	if got != want {
		t.Fatalf("%s: must_change_password = %v, want %v; body=%s", what, got, want, payload)
	}
}

// requirePasswordChangedAtSet proves the marker itself reached the row.
func requirePasswordChangedAtSet(t *testing.T, dsn, username string) {
	t.Helper()
	conn := testutil.Connect(t, dsn)
	var changed *time.Time
	if err := conn.QueryRow(context.Background(),
		"SELECT password_changed_at FROM iam.users WHERE lower(username)=lower($1)", username).Scan(&changed); err != nil {
		t.Fatalf("read password_changed_at for %s: %v", username, err)
	}
	if changed == nil {
		t.Fatalf("password_changed_at for %s is NULL; self-registration must write the marker", username)
	}
}
