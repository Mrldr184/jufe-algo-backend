package auth

import (
	"context"
	"testing"

	"cwxu-algo/app/common/permission"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func assertUnauthorized(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("期望返回 401 错误，实际为 nil")
	}
	e := kerrors.FromError(err)
	if e.Code != 401 {
		t.Fatalf("错误码 = %d, want 401 (err=%v)", e.Code, err)
	}
	if e.Message == "" || e.Reason == "" {
		t.Fatalf("错误信息不应为空: %+v", e)
	}
}

func TestFromContextWithoutSession(t *testing.T) {
	if _, err := FromContext(context.Background()); err == nil {
		t.Fatal("无会话上下文应返回错误")
	} else {
		assertUnauthorized(t, err)
	}
	//nolint:staticcheck // 显式覆盖 nil ctx 的防御分支
	if _, err := FromContext(nil); err == nil {
		t.Fatal("nil context 应返回错误")
	}
}

func TestFromContextWithSession(t *testing.T) {
	want := &Session{UserID: 42, Username: "alice", Name: "爱丽丝", RoleID: permission.RoleCoach, TokenVersion: 3}
	got, err := FromContext(WithSession(context.Background(), want))
	if err != nil {
		t.Fatalf("FromContext 返回错误: %v", err)
	}
	if got != want {
		t.Fatalf("FromContext = %+v, want %+v", got, want)
	}
}

func TestFromContextInvalidSessions(t *testing.T) {
	cases := map[string]context.Context{
		"nil session":     WithSession(context.Background(), nil),
		"zero userID":     WithSession(context.Background(), &Session{UserID: 0, RoleID: permission.RoleAdmin}),
		"negative userID": WithSession(context.Background(), &Session{UserID: -1, RoleID: permission.RoleAdmin}),
		"unrelated value": context.WithValue(context.Background(), struct{}{}, "x"),
	}
	for name, ctx := range cases {
		if _, err := FromContext(ctx); err == nil {
			t.Fatalf("%s: 应返回 401 错误", name)
		}
	}
}

// capabilityCase 覆盖 §3.2 权限矩阵的一行：角色 × 全部能力方法。
type capabilityCase struct {
	name     string
	sess     *Session
	wantRole [4]bool // IsAdmin / IsCoach / IsStudent / IsTeacher
	wantCap  map[string]bool
}

// capabilityProbes 把能力方法名映射到调用，表驱动覆盖 0/1/2/3 与未知角色。
func capabilityProbes() map[string]func(*Session) bool {
	return map[string]func(*Session) bool{
		"IsKnownRole":           func(s *Session) bool { return s.IsKnownRole() },
		"IsCoachOrAdmin":        func(s *Session) bool { return s.IsCoachOrAdmin() },
		"IsStaff":               func(s *Session) bool { return s.IsStaff() },
		"CanManageBulletin":     func(s *Session) bool { return s.CanManageBulletin() },
		"CanManageGroup":        func(s *Session) bool { return s.CanManageGroup() },
		"CanViewAllStats":       func(s *Session) bool { return s.CanViewAllStats() },
		"CanViewMemberProfile":  func(s *Session) bool { return s.CanViewMemberProfile() },
		"CanCreatePersonalTask": func(s *Session) bool { return s.CanCreatePersonalTask() },
		"CanCreateClassTask":    func(s *Session) bool { return s.CanCreateClassTask() },
		"CanManualConfirmTask":  func(s *Session) bool { return s.CanManualConfirmTask() },
		"CanManageTeam":         func(s *Session) bool { return s.CanManageTeam() },
		"CanExportClassData":    func(s *Session) bool { return s.CanExportClassData() },
		"CanExportOwnData":      func(s *Session) bool { return s.CanExportOwnData() },
		"CanAccessAdmin":        func(s *Session) bool { return s.CanAccessAdmin() },
		"CanReviewCulture":      func(s *Session) bool { return s.CanReviewCulture() },
		"CanPublishCulture":     func(s *Session) bool { return s.CanPublishCulture() },
		"CanManageUsers":        func(s *Session) bool { return s.CanManageUsers() },
		"CanBindOJ":             func(s *Session) bool { return s.CanBindOJ() },
	}
}

// TestCapabilityMatrix 表驱动覆盖 0/1/2/3 + 未知角色 + nil receiver × 全部能力方法（§3.2）。
func TestCapabilityMatrix(t *testing.T) {
	tests := []capabilityCase{
		{
			name:     "student",
			sess:     &Session{UserID: 7, RoleID: permission.RoleUser},
			wantRole: [4]bool{false, false, true, false},
			wantCap: map[string]bool{
				"IsKnownRole": true, "IsCoachOrAdmin": false, "IsStaff": false,
				"CanManageBulletin": false, "CanManageGroup": false,
				"CanViewAllStats": true, "CanViewMemberProfile": true, "CanCreatePersonalTask": true,
				"CanCreateClassTask": false, "CanManualConfirmTask": false, "CanManageTeam": false,
				"CanExportClassData": false, "CanExportOwnData": true, "CanAccessAdmin": false,
				"CanReviewCulture": false, "CanPublishCulture": false, "CanManageUsers": false, "CanBindOJ": true,
			},
		},
		{
			name:     "coach",
			sess:     &Session{UserID: 8, RoleID: permission.RoleCoach},
			wantRole: [4]bool{false, true, false, false},
			wantCap: map[string]bool{
				"IsKnownRole": true, "IsCoachOrAdmin": true, "IsStaff": true,
				"CanManageBulletin": true, "CanManageGroup": true,
				"CanViewAllStats": true, "CanViewMemberProfile": true, "CanCreatePersonalTask": true,
				"CanCreateClassTask": true, "CanManualConfirmTask": true, "CanManageTeam": false,
				"CanExportClassData": true, "CanExportOwnData": true, "CanAccessAdmin": false,
				"CanReviewCulture": true, "CanPublishCulture": true, "CanManageUsers": false, "CanBindOJ": true,
			},
		},
		{
			name:     "admin",
			sess:     &Session{UserID: 1, RoleID: permission.RoleAdmin},
			wantRole: [4]bool{true, false, false, false},
			wantCap: map[string]bool{
				"IsKnownRole": true, "IsCoachOrAdmin": true, "IsStaff": true,
				"CanManageBulletin": true, "CanManageGroup": true,
				"CanViewAllStats": true, "CanViewMemberProfile": true, "CanCreatePersonalTask": true,
				"CanCreateClassTask": true, "CanManualConfirmTask": true, "CanManageTeam": true,
				"CanExportClassData": true, "CanExportOwnData": true, "CanAccessAdmin": true,
				"CanReviewCulture": true, "CanPublishCulture": true, "CanManageUsers": true, "CanBindOJ": true,
			},
		},
		{
			name:     "teacher",
			sess:     &Session{UserID: 9, RoleID: permission.RoleTeacher},
			wantRole: [4]bool{false, false, false, true},
			wantCap: map[string]bool{
				"IsKnownRole": true, "IsCoachOrAdmin": false, "IsStaff": true,
				"CanManageBulletin": true, "CanManageGroup": false,
				"CanViewAllStats": true, "CanViewMemberProfile": true, "CanCreatePersonalTask": true,
				"CanCreateClassTask": true, "CanManualConfirmTask": true, "CanManageTeam": false,
				"CanExportClassData": true, "CanExportOwnData": false, "CanAccessAdmin": false,
				"CanReviewCulture": true, "CanPublishCulture": true, "CanManageUsers": false, "CanBindOJ": false,
			},
		},
	}
	probes := capabilityProbes()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.sess.IsAdmin(); got != tt.wantRole[0] {
				t.Fatalf("IsAdmin = %v, want %v", got, tt.wantRole[0])
			}
			if got := tt.sess.IsCoach(); got != tt.wantRole[1] {
				t.Fatalf("IsCoach = %v, want %v", got, tt.wantRole[1])
			}
			if got := tt.sess.IsStudent(); got != tt.wantRole[2] {
				t.Fatalf("IsStudent = %v, want %v", got, tt.wantRole[2])
			}
			if got := tt.sess.IsTeacher(); got != tt.wantRole[3] {
				t.Fatalf("IsTeacher = %v, want %v", got, tt.wantRole[3])
			}
			for name, probe := range probes {
				want, ok := tt.wantCap[name]
				if !ok {
					t.Fatalf("capability %s 未在用例中声明期望值", name)
				}
				if got := probe(tt.sess); got != want {
					t.Fatalf("%s = %v, want %v (role=%d)", name, got, want, tt.sess.RoleID)
				}
			}
		})
	}
}

// TestCapabilityUnknownRoleAndNil 未知角色与 nil receiver 一律拒绝全部能力。
func TestCapabilityUnknownRoleAndNil(t *testing.T) {
	unknown := &Session{UserID: 3, RoleID: permission.RoleTeacher + 1}
	var nilSess *Session
	for _, sess := range []*Session{unknown, nilSess} {
		for name, probe := range capabilityProbes() {
			if probe(sess) {
				t.Fatalf("%s 对未知角色/nil 会话应返回 false", name)
			}
		}
		if sess.IsAdmin() || sess.IsCoach() || sess.IsStudent() || sess.IsTeacher() {
			t.Fatal("未知角色/nil 不应命中任何身份方法")
		}
	}
}

func TestCanOperateUser(t *testing.T) {
	const selfID int64 = 42
	student := &Session{UserID: selfID, RoleID: permission.RoleUser}
	coach := &Session{UserID: selfID, RoleID: permission.RoleCoach}
	admin := &Session{UserID: selfID, RoleID: permission.RoleAdmin}
	teacher := &Session{UserID: selfID, RoleID: permission.RoleTeacher}

	if !student.CanOperateUser(selfID) || student.CanOperateUser(7) {
		t.Fatal("学生只能操作自己")
	}
	if !coach.CanOperateUser(selfID) || !coach.CanOperateUser(7) {
		t.Fatal("助教可操作任意用户（含自己）")
	}
	if !admin.CanOperateUser(selfID) || !admin.CanOperateUser(7) {
		t.Fatal("管理员可操作任意用户")
	}
	if !teacher.CanOperateUser(selfID) || !teacher.CanOperateUser(7) {
		t.Fatal("教师可查看任意用户（只读）")
	}
	var nilSess *Session
	if nilSess.CanOperateUser(selfID) {
		t.Fatal("nil receiver 应返回 false")
	}
}

func TestCanEditProfile(t *testing.T) {
	const selfID int64 = 42
	student := &Session{UserID: selfID, RoleID: permission.RoleUser}
	coach := &Session{UserID: selfID, RoleID: permission.RoleCoach}
	admin := &Session{UserID: selfID, RoleID: permission.RoleAdmin}
	teacher := &Session{UserID: selfID, RoleID: permission.RoleTeacher}

	if !student.CanEditProfile(selfID) || student.CanEditProfile(7) {
		t.Fatal("学生只能编辑自己")
	}
	if !coach.CanEditProfile(selfID) || coach.CanEditProfile(7) {
		t.Fatal("助教只能编辑自己（改他人资料需管理员）")
	}
	if !teacher.CanEditProfile(selfID) || teacher.CanEditProfile(7) {
		t.Fatal("教师只能编辑自己（改他人资料需管理员）")
	}
	if !admin.CanEditProfile(selfID) || !admin.CanEditProfile(7) {
		t.Fatal("管理员可编辑任意用户资料")
	}
	var nilSess *Session
	if nilSess.CanEditProfile(selfID) {
		t.Fatal("nil receiver 应返回 false")
	}
}
