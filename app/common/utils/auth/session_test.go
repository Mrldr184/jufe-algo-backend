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

// TestCapabilityMatrix 覆盖三种角色 + 未知角色 + nil receiver。
func TestCapabilityMatrix(t *testing.T) {
	tests := []struct {
		name          string
		sess          *Session
		wantAdmin     bool
		wantCoach     bool
		wantStudent   bool
		wantCoachOrAd bool
		wantBulletin  bool
		wantGroup     bool
	}{
		{name: "nil receiver", sess: nil},
		{name: "student", sess: &Session{UserID: 7, RoleID: permission.RoleUser}, wantStudent: true},
		{name: "admin", sess: &Session{UserID: 1, RoleID: permission.RoleAdmin}, wantAdmin: true, wantCoachOrAd: true, wantBulletin: true, wantGroup: true},
		{name: "coach", sess: &Session{UserID: 2, RoleID: permission.RoleCoach}, wantCoach: true, wantCoachOrAd: true, wantBulletin: true, wantGroup: true},
		{name: "unknown role 3", sess: &Session{UserID: 3, RoleID: 3}},
		{name: "unknown role -1", sess: &Session{UserID: 4, RoleID: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.sess.IsAdmin(); got != tt.wantAdmin {
				t.Fatalf("IsAdmin = %v, want %v", got, tt.wantAdmin)
			}
			if got := tt.sess.IsCoach(); got != tt.wantCoach {
				t.Fatalf("IsCoach = %v, want %v", got, tt.wantCoach)
			}
			if got := tt.sess.IsStudent(); got != tt.wantStudent {
				t.Fatalf("IsStudent = %v, want %v", got, tt.wantStudent)
			}
			if got := tt.sess.IsCoachOrAdmin(); got != tt.wantCoachOrAd {
				t.Fatalf("IsCoachOrAdmin = %v, want %v", got, tt.wantCoachOrAd)
			}
			if got := tt.sess.CanManageBulletin(); got != tt.wantBulletin {
				t.Fatalf("CanManageBulletin = %v, want %v", got, tt.wantBulletin)
			}
			if got := tt.sess.CanManageGroup(); got != tt.wantGroup {
				t.Fatalf("CanManageGroup = %v, want %v", got, tt.wantGroup)
			}
		})
	}
}

func TestCanOperateUser(t *testing.T) {
	const selfID int64 = 42
	student := &Session{UserID: selfID, RoleID: permission.RoleUser}
	coach := &Session{UserID: selfID, RoleID: permission.RoleCoach}
	admin := &Session{UserID: selfID, RoleID: permission.RoleAdmin}

	if !student.CanOperateUser(selfID) || student.CanOperateUser(7) {
		t.Fatal("学生只能操作自己")
	}
	if !coach.CanOperateUser(selfID) || !coach.CanOperateUser(7) {
		t.Fatal("教练可操作任意用户（含自己）")
	}
	if !admin.CanOperateUser(selfID) || !admin.CanOperateUser(7) {
		t.Fatal("管理员可操作任意用户")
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

	if !student.CanEditProfile(selfID) || student.CanEditProfile(7) {
		t.Fatal("学生只能编辑自己")
	}
	if !coach.CanEditProfile(selfID) || coach.CanEditProfile(7) {
		t.Fatal("教练只能编辑自己（改他人资料需管理员）")
	}
	if !admin.CanEditProfile(selfID) || !admin.CanEditProfile(7) {
		t.Fatal("管理员可编辑任意用户资料")
	}
	var nilSess *Session
	if nilSess.CanEditProfile(selfID) {
		t.Fatal("nil receiver 应返回 false")
	}
}
