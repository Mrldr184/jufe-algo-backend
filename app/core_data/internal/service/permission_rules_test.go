package service

import (
	"context"
	"errors"
	"testing"

	"jufe-algo/api/core/v1/bulletin"
	"jufe-algo/app/common/permission"
	"jufe-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestSessionCapabilityMatrix 1B 强类型权限矩阵（docs/06 §3B.2）：
// 0=学生、1=教练(教师)、2=管理员；未知角色一律不放行。
func TestSessionCapabilityMatrix(t *testing.T) {
	tests := []struct {
		name      string
		sess      *auth.Session
		wantAdmin bool
		wantCoach bool
		wantMgr   bool
	}{
		{name: "nil session", sess: nil, wantAdmin: false, wantCoach: false, wantMgr: false},
		{name: "student", sess: &auth.Session{UserID: 3, RoleID: permission.RoleUser}, wantAdmin: false, wantCoach: false, wantMgr: false},
		{name: "admin", sess: &auth.Session{UserID: 1, RoleID: permission.RoleAdmin}, wantAdmin: true, wantCoach: false, wantMgr: true},
		{name: "coach", sess: &auth.Session{UserID: 2, RoleID: permission.RoleCoach}, wantAdmin: false, wantCoach: true, wantMgr: true},
		{name: "unknown role 99", sess: &auth.Session{UserID: 4, RoleID: 99}, wantAdmin: false, wantCoach: false, wantMgr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.sess.IsAdmin(); got != tt.wantAdmin {
				t.Fatalf("IsAdmin() = %v, want %v", got, tt.wantAdmin)
			}
			if got := tt.sess.IsCoach(); got != tt.wantCoach {
				t.Fatalf("IsCoach() = %v, want %v", got, tt.wantCoach)
			}
			if got := tt.sess.IsCoachOrAdmin(); got != tt.wantMgr {
				t.Fatalf("IsCoachOrAdmin() = %v, want %v", got, tt.wantMgr)
			}
			if got := tt.sess.CanManageBulletin(); got != tt.wantMgr {
				t.Fatalf("CanManageBulletin() = %v, want %v", got, tt.wantMgr)
			}
			if got := tt.sess.CanManageGroup(); got != tt.wantMgr {
				t.Fatalf("CanManageGroup() = %v, want %v", got, tt.wantMgr)
			}
		})
	}
}

// TestCanOperateUserMatrix 查看/管理他人数据：本人或教练/管理员。
func TestCanOperateUserMatrix(t *testing.T) {
	student := &auth.Session{UserID: 3, RoleID: permission.RoleUser}
	coach := &auth.Session{UserID: 2, RoleID: permission.RoleCoach}
	admin := &auth.Session{UserID: 1, RoleID: permission.RoleAdmin}
	if !student.CanOperateUser(3) || student.CanOperateUser(4) {
		t.Fatal("student 只能操作自己")
	}
	if !coach.CanOperateUser(2) || !coach.CanOperateUser(4) {
		t.Fatal("coach 可操作本人与学生")
	}
	if !admin.CanOperateUser(4) {
		t.Fatal("admin 可操作任意用户")
	}
	if (&auth.Session{}).CanOperateUser(5) || (&auth.Session{}).CanEditProfile(5) {
		t.Fatal("零值会话（UserID=0）不应放行他人数据")
	}
}

// TestCanEditProfileMatrix 改资料类写操作：本人或管理员（教练不能改其他学生资料）。
func TestCanEditProfileMatrix(t *testing.T) {
	student := &auth.Session{UserID: 3, RoleID: permission.RoleUser}
	coach := &auth.Session{UserID: 2, RoleID: permission.RoleCoach}
	admin := &auth.Session{UserID: 1, RoleID: permission.RoleAdmin}
	if !student.CanEditProfile(3) || student.CanEditProfile(4) {
		t.Fatal("student 只能改自己资料")
	}
	if !coach.CanEditProfile(2) || coach.CanEditProfile(4) {
		t.Fatal("coach 只能改自己资料")
	}
	if !admin.CanEditProfile(4) {
		t.Fatal("admin 可改任意用户资料")
	}
}

// TestFromContextMissingSession 未登录时必须返回 401，业务层据此直接拒绝。
func TestFromContextMissingSession(t *testing.T) {
	if _, err := auth.FromContext(context.Background()); kerrors.Code(err) != 401 {
		t.Fatalf("FromContext without session code = %d, want 401", kerrors.Code(err))
	}
	sess := &auth.Session{UserID: 7, RoleID: permission.RoleUser}
	got, err := auth.FromContext(auth.WithSession(context.Background(), sess))
	if err != nil || got == nil || got.UserID != 7 {
		t.Fatalf("FromContext with session = %+v, err = %v", got, err)
	}
}

// TestPlatformDetailPermission PlatformDetail 必须本人或教练/管理员（SEC-12）。
func TestPlatformDetailPermission(t *testing.T) {
	s := &StatisticService{}
	if _, err := s.PlatformDetail(context.Background(), 5, "LuoGu", "ac", 1, 30); kerrors.Code(err) != 401 {
		t.Fatalf("未登录 code = %d, want 401", kerrors.Code(err))
	}
	studentCtx := auth.WithSession(context.Background(), &auth.Session{UserID: 3, RoleID: permission.RoleUser})
	if _, err := s.PlatformDetail(studentCtx, 5, "LuoGu", "ac", 1, 30); kerrors.Code(err) != 403 {
		t.Fatalf("学生看他人 code = %d, want 403", kerrors.Code(err))
	}
}

// TestStatisticAdminEndpointsPermission 缓存/操作日志等管理接口仅教练/管理员可访问。
func TestStatisticAdminEndpointsPermission(t *testing.T) {
	s := &StatisticService{}
	studentCtx := auth.WithSession(context.Background(), &auth.Session{UserID: 3, RoleID: permission.RoleUser})
	if _, err := s.ClearCache(studentCtx, 3); kerrors.Code(err) != 403 {
		t.Fatalf("学生清缓存 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := s.OperationLogs(studentCtx, 1, 20, ""); kerrors.Code(err) != 403 {
		t.Fatalf("学生查操作日志 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := s.CacheStatus(studentCtx, 3); kerrors.Code(err) != 403 {
		t.Fatalf("学生查缓存状态 code = %d, want 403", kerrors.Code(err))
	}
	if _, err := s.SpiderAudit(studentCtx, 5); kerrors.Code(err) != 403 {
		t.Fatalf("学生查他人审计 code = %d, want 403", kerrors.Code(err))
	}
}

// TestInternalErrorSanitized SEC-17：内部错误对外只暴露通用中文提示。
func TestInternalErrorSanitized(t *testing.T) {
	err := internalError("查询失败", "test", errors.New("pq: password authentication failed"))
	if kerrors.Code(err) != 500 {
		t.Fatalf("code = %d, want 500", kerrors.Code(err))
	}
	if got := kerrors.FromError(err).Message; got == "" || got == "pq: password authentication failed" {
		t.Fatalf("message = %q, 不应透传 DB 原始错误", got)
	}
}

// TestBulletinServicePermissionGates 公告管理归教练/管理员：学生与未登录均返回 Code 1。
func TestBulletinServicePermissionGates(t *testing.T) {
	s := &BulletinService{}
	student := auth.WithSession(context.Background(), &auth.Session{UserID: 3, RoleID: permission.RoleUser})
	assertDenied := func(name string, code int64, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s err = %v, want nil", name, err)
		}
		if code != 1 {
			t.Fatalf("%s code = %d, want 1", name, code)
		}
	}
	res, err := s.Create(student, &bulletin.CreateBulletinReq{Title: "t", Content: "c"})
	assertDenied("学生发公告", res.GetCode(), err)
	res2, err := s.Update(student, &bulletin.UpdateBulletinReq{Id: 1, Title: "t"})
	assertDenied("学生改公告", res2.GetCode(), err)
	res3, err := s.Delete(student, &bulletin.DeleteBulletinReq{Id: 1})
	assertDenied("学生删公告", res3.GetCode(), err)
	res4, err := s.Create(context.Background(), &bulletin.CreateBulletinReq{Title: "t", Content: "c"})
	assertDenied("未登录发公告", res4.GetCode(), err)
}
