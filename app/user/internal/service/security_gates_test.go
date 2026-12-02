package service

import (
	"context"
	"testing"

	"cwxu-algo/api/user/v1/group"
	"cwxu-algo/api/user/v1/profile"
	"cwxu-algo/app/common/permission"
	"cwxu-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestNormalizeGroupListSize(t *testing.T) {
	tests := []struct {
		in, want int64
	}{
		{-5, 10},
		{0, 10},
		{1, 1},
		{100, 100},
		{101, 100},
		{9999, 100},
	}
	for _, tt := range tests {
		if got := normalizeGroupListSize(tt.in); got != tt.want {
			t.Fatalf("normalizeGroupListSize(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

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

func TestGroupServicePermissionGates(t *testing.T) {
	g := &GroupService{}
	if _, err := g.Create(context.Background(), &group.CreateRequest{Name: "x"}); kerrors.Code(err) != 401 {
		t.Fatalf("未登录创建分组 code = %d, want 401", kerrors.Code(err))
	}
	if _, err := g.Create(studentCtx(), &group.CreateRequest{Name: "x"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生创建分组 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := g.Delete(studentCtx(), &group.DeleteRequest{Id: 1}); kerrors.Code(err) != 403 {
		t.Fatalf("学生删除分组 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := g.Update(studentCtx(), &group.UpdateRequest{Id: 1, Name: "x"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生更新分组 code = %d, want 403", kerrors.Code(err))
	}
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
	if _, err := p.MoveGroup(studentCtx(), &profile.MoveGroupReq{UserId: 5, GroupId: 1}); kerrors.Code(err) != 403 {
		t.Fatalf("学生移动用户分组 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := p.ChangePassword(studentCtx(), &ChangePasswordRequest{UserId: 5, NewPassword: "12345678"}); kerrors.Code(err) != 403 {
		t.Fatalf("学生重置他人密码 code = %d, want 403", kerrors.Code(err))
	}
}
