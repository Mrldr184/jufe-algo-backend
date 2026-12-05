package service

import (
	"context"
	"testing"

	"jufe-algo/api/user/v1/profile"
	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestNormalizeProfilePageSize(t *testing.T) {
	tests := []struct {
		in, want int64
	}{
		{-1, 10},
		{0, 10},
		{1, 1},
		{100, 100},
		{1000, 100},
	}
	for _, tt := range tests {
		if got := normalizeProfilePageSize(tt.in); got != tt.want {
			t.Fatalf("normalizeProfilePageSize(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// studentCtx / adminCtx 用 auth.WithSession 构造强类型登录态（隧道与生产一致）。
func studentCtx() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 3, RoleID: permission.RoleUser})
}

func adminCtx() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 1, RoleID: permission.RoleAdmin})
}

func teacherCtx() context.Context {
	return auth.WithSession(context.Background(), &auth.Session{UserID: 9, RoleID: permission.RoleTeacher})
}

func TestProfileServicePermissionGates(t *testing.T) {
	p := &ProfileService{}
	if _, err := p.Update(context.Background(), &profile.UpdateReq{UserId: 5, Name: "x"}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录改资料 code = %d, want 401", kerrors.Code(err))
	}
	if _, err := p.Update(studentCtx(), &profile.UpdateReq{UserId: 5, Name: "x"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生改他人资料 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := p.SetEmailEnabled(studentCtx(), &profile.SetEmailEnabledReq{UserId: 5}); kerrors.Code(err) != 403 {
		t.Fatalf("学生改他人邮件开关 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := p.ChangePassword(studentCtx(), &ChangePasswordRequest{UserId: 5, NewPassword: "12345678"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生重置他人密码 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := p.Update(teacherCtx(), &profile.UpdateReq{UserId: 5, Name: "x"}); kerrors.Code(err) != 403 {
		t.Fatalf("教师改他人资料 code = %d, want 403（教师只读）", kerrors.Code(err))
	}
}

// TestAdminUserPermissionGates 管理员用户管理接口：仅管理员可进入；教师/学生 403，未登录 401。
func TestAdminUserPermissionGates(t *testing.T) {
	a := &AdminService{}
	if _, err := a.ListUsers(context.Background(), &AdminUserListRequest{}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录查用户列表 code = %d, want 401", kerrors.Code(err))
	}
	if _, err := a.ListUsers(studentCtx(), &AdminUserListRequest{}); kerrors.Code(err) != 403 {
		t.Fatalf("学生查用户列表 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := a.ListUsers(teacherCtx(), &AdminUserListRequest{}); kerrors.Code(err) != 403 {
		t.Fatalf("教师查用户列表 code = %d, want 403（教师不进后台）", kerrors.Code(err))
	}
	if _, err := a.UpdateOrg(studentCtx(), &AdminUpdateOrgRequest{UserID: 5}); kerrors.Code(err) != 403 {
		t.Fatalf("学生改用户组织 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := a.ResetPassword(teacherCtx(), &AdminResetPasswordRequest{UserID: 5}); kerrors.Code(err) != 403 {
		t.Fatalf("教师重置密码 code = %d, want 403", kerrors.Code(err))
	}
}
