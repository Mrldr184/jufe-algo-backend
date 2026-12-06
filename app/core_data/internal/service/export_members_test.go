package service

// 导出权限判定与成员解析单测（03 §5.1 权限矩阵、§3.3 成员过滤/排序；不连库）。

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func TestAuthorizeSyncScopeMatrix(t *testing.T) {
	tests := []struct {
		name      string
		session   *auth.Session
		query     *ExportQuery
		wantHTTP  int
		wantCode  int64
		wantInMsg string
	}{
		{"学生 self", &auth.Session{UserID: 1, RoleID: 0}, &ExportQuery{Scope: ExportScopeSelf}, 0, 0, ""},
		{"助教 self", &auth.Session{UserID: 300, RoleID: 1}, &ExportQuery{Scope: ExportScopeSelf}, 0, 0, ""},
		{"管理员 self", &auth.Session{UserID: 200, RoleID: 2}, &ExportQuery{Scope: ExportScopeSelf}, 0, 0, ""},
		{"教师 self", &auth.Session{UserID: 100, RoleID: 3}, &ExportQuery{Scope: ExportScopeSelf}, 403, ExportCodeForbidden, "教师账号没有 OJ 数据"},
		{"未知角色 self", &auth.Session{UserID: 9, RoleID: 99}, &ExportQuery{Scope: ExportScopeSelf}, 403, ExportCodeForbidden, "无权导出"},
		{"学生 user 自己", &auth.Session{UserID: 1, RoleID: 0}, &ExportQuery{Scope: ExportScopeUser, UserID: 1}, 0, 0, ""},
		{"学生 user 他人", &auth.Session{UserID: 1, RoleID: 0}, &ExportQuery{Scope: ExportScopeUser, UserID: 2}, 403, ExportCodeForbidden, "导出他人记录"},
		{"助教 user 他人", &auth.Session{UserID: 300, RoleID: 1}, &ExportQuery{Scope: ExportScopeUser, UserID: 2}, 0, 0, ""},
		{"教师 user 他人", &auth.Session{UserID: 100, RoleID: 3}, &ExportQuery{Scope: ExportScopeUser, UserID: 2}, 0, 0, ""},
		{"学生 class", &auth.Session{UserID: 1, RoleID: 0}, &ExportQuery{Scope: ExportScopeClass}, 403, ExportCodeForbidden, "导出班级记录"},
		{"助教 class", &auth.Session{UserID: 300, RoleID: 1}, &ExportQuery{Scope: ExportScopeClass}, 400, ExportCodeInvalidParam, "异步导出"},
		{"教师 team", &auth.Session{UserID: 100, RoleID: 3}, &ExportQuery{Scope: ExportScopeTeam}, 400, ExportCodeInvalidParam, "异步导出"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := authorizeSyncScope(tt.session, tt.query)
			if tt.wantHTTP == 0 {
				if err != nil {
					t.Fatalf("期望通过，实际 %v", err)
				}
				return
			}
			exportErr := mustExportError(t, err, tt.wantHTTP, tt.name)
			if exportErr.Code != tt.wantCode || !strings.Contains(exportErr.Message, tt.wantInMsg) {
				t.Fatalf("错误 = %+v, want code %d 含 %q", exportErr, tt.wantCode, tt.wantInMsg)
			}
		})
	}
}

func TestAuthorizeSyncScopeUnauthorized(t *testing.T) {
	err := authorizeSyncScope(nil, &ExportQuery{Scope: ExportScopeSelf})
	if err == nil || kerrors.Code(err) != 401 {
		t.Fatalf("nil 会话应返回 401，实际 %v", err)
	}
}

func TestExportMembersFromOrgUsers(t *testing.T) {
	users := []contracts.OrgUser{
		{UserID: 3, Username: "u3", Name: "李四", StudentID10: "2023001235", IsTest: true},
		{UserID: 1, Username: "u1", Name: "张三", StudentID7: "023001234", StudentID10: "2023001234", Status: "left"},
		{UserID: 2, Username: "u2", Name: "王五", Status: "disabled"},
		{UserID: 5, Username: "u5", Name: "赵六", StudentID10: "2023001234", Status: "active"},
	}
	members := exportMembersFromOrgUsers(users)
	if len(members) != 3 {
		t.Fatalf("成员数 = %d, want 3（排除测试号）", len(members))
	}
	// 学号升序：2023001234 两人按 userId 升序（1 的学号来自 StudentID7 回落），空学号最后。
	wantOrder := []int64{1, 5, 2}
	for i, want := range wantOrder {
		if members[i].UserID != want {
			t.Fatalf("成员排序 = %+v, want userId 顺序 %v", members, wantOrder)
		}
	}
	if members[0].StudentID != "2023001234" || members[1].StudentID != "2023001234" || members[2].StudentID != "" {
		t.Fatalf("学号回落/排序 = %+v", members)
	}
	// 离校/禁用成员保留（04 第 5 轮：历史不断档）——这里 u1=left、u2=disabled 都在结果里。
	if len(members) != 3 {
		t.Fatalf("非 active 成员被过滤: %+v", members)
	}
}

func newExportMembersTestService(t *testing.T, limits ExportLimits) *ExportService {
	t.Helper()
	bridge := &fakeExportOrgBridge{
		users: map[int64]contracts.OrgUser{
			1: {UserID: 1, Username: "stu1", Name: "张三", RoleID: 0, Status: "active", StudentID10: "2023001235", ClassID: 10},
			2: {UserID: 2, Username: "stu2", Name: "李四", RoleID: 0, Status: "left", StudentID10: "2023001234", ClassID: 10},
			3: {UserID: 3, Username: "test", Name: "测试号", RoleID: 0, Status: "active", StudentID10: "2023001233", IsTest: true, ClassID: 10, TeamID: 30},
			4: {UserID: 4, Username: "stu4", Name: "王五", RoleID: 0, Status: "disabled", StudentID10: "2023001236", TeamID: 30},
		},
		classes: map[int64]contracts.ClassBrief{
			10: {ClassID: 10, Type: "admin", Name: "软件工程 231 班", Status: "active"},
			20: {ClassID: 20, Type: "admin", Name: "空班", Status: "active"},
		},
		teams: map[int64]contracts.TeamBrief{
			30: {TeamID: 30, Name: "梦之队", LeaderID: 4, Status: "active"},
			31: {TeamID: 31, Name: "空队", LeaderID: 4, Status: "active"},
		},
	}
	var reader exportSubmitLogReader
	service := newExportTestService(reader, bridge, limits, nil)
	return service
}

func TestResolveScopeMembersClass(t *testing.T) {
	service := newExportMembersTestService(t, DefaultExportLimits())
	name, members, err := service.resolveScopeMembers(context.Background(), ExportScopeClass, 10)
	if err != nil {
		t.Fatalf("解析班级成员失败: %v", err)
	}
	if name != "软件工程 231 班" {
		t.Fatalf("targetName = %q", name)
	}
	if len(members) != 2 {
		t.Fatalf("成员数 = %d, want 2（排除 is_test，保留 left）", len(members))
	}
	if members[0].UserID != 2 || members[1].UserID != 1 {
		t.Fatalf("学号升序 = %+v", members)
	}
}

func TestResolveScopeMembersTeam(t *testing.T) {
	service := newExportMembersTestService(t, DefaultExportLimits())
	name, members, err := service.resolveScopeMembers(context.Background(), ExportScopeTeam, 30)
	if err != nil {
		t.Fatalf("解析团队成员失败: %v", err)
	}
	if name != "梦之队" || len(members) != 1 || members[0].UserID != 4 {
		t.Fatalf("团队解析 = %q %+v", name, members)
	}
}

func TestResolveScopeMembersErrors(t *testing.T) {
	service := newExportMembersTestService(t, DefaultExportLimits())
	// 空班级 / 空队伍 → 400。
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeClass, 20); err == nil {
		t.Fatal("空班级应返回 400")
	} else if exportErr, ok := err.(*ExportError); !ok || exportErr.HTTPStatus != 400 || !strings.Contains(exportErr.Message, "没有成员") {
		t.Fatalf("空班级错误 = %v", err)
	}
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeTeam, 31); err == nil {
		t.Fatal("空队伍应返回 400")
	}
	// 不存在 → 404。
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeClass, 999); err == nil {
		t.Fatal("不存在班级应返回 404")
	} else if exportErr, ok := err.(*ExportError); !ok || exportErr.HTTPStatus != 404 {
		t.Fatalf("不存在班级错误 = %v", err)
	}
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeTeam, 999); err == nil {
		t.Fatal("不存在团队应返回 404")
	}
	// 非法 scope / targetId。
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeSelf, 10); err == nil {
		t.Fatal("非法 scope 应返回 400")
	}
	if _, _, err := service.resolveScopeMembers(context.Background(), ExportScopeClass, 0); err == nil {
		t.Fatal("targetId=0 应返回 400")
	}
}

func TestResolveScopeMembersStudentLimit(t *testing.T) {
	limits := DefaultExportLimits()
	limits.MaxStudents = 1
	service := newExportMembersTestService(t, limits)
	_, _, err := service.resolveScopeMembers(context.Background(), ExportScopeClass, 10)
	exportErr := mustExportError(t, err, 413, "人数超上限")
	if exportErr.Code != ExportCodeTooLarge || !strings.Contains(exportErr.Message, "2 人") {
		t.Fatalf("人数超限 413 = %+v", exportErr)
	}
}
