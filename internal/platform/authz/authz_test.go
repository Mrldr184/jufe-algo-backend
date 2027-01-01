package authz_test

import (
	"testing"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TestMatrixSpotChecks pins the 《权限与可见性》 matrix at its most consequential cells.
func TestMatrixSpotChecks(t *testing.T) {
	student := authz.Principal{UserID: "u1", Role: authz.RoleStudent}
	assistant := authz.Principal{UserID: "a1", Role: authz.RoleAssistant}
	admin := authz.Principal{UserID: "ad1", Role: authz.RoleAdmin}
	teacher := authz.Principal{UserID: "t1", Role: authz.RoleTeacher}

	cases := []struct {
		name      string
		principal authz.Principal
		action    authz.Action
		attrs     authz.Attrs
		want      bool
	}{
		// 全角色可读统计。
		{"student reads statistics", student, authz.StatisticsRead, authz.Attrs{}, true},
		{"teacher reads statistics", teacher, authz.StatisticsRead, authz.Attrs{}, true},
		// 教师只读：不能建队、不能绑 OJ、不能导自己。
		{"teacher cannot create team", teacher, authz.TeamCreateApply, authz.Attrs{}, false},
		{"teacher cannot bind oj", teacher, authz.OJAccountBindSync, authz.Attrs{OwnerID: "t1"}, false},
		{"teacher cannot export self", teacher, authz.ExportCreateSelf, authz.Attrs{OwnerID: "t1"}, false},
		// 学生不能进后台。
		{"student cannot write classes", student, authz.ClassesWrite, authz.Attrs{}, false},
		{"admin writes classes", admin, authz.ClassesWrite, authz.Attrs{}, true},
		// 班级公开目录列表全角色可读；详情/成员目录仍是 staff 面。
		{"student lists classes", student, authz.ClassesRead, authz.Attrs{}, true},
		{"assistant lists classes", assistant, authz.ClassesRead, authz.Attrs{}, true},
		{"teacher lists classes", teacher, authz.ClassesRead, authz.Attrs{}, true},
		{"admin lists classes", admin, authz.ClassesRead, authz.Attrs{}, true},
		{"student cannot read staff class detail/members", student, authz.ClassesReadStaff, authz.Attrs{}, false},
		{"assistant reads staff class detail/members", assistant, authz.ClassesReadStaff, authz.Attrs{}, true},
		{"teacher reads staff class detail/members", teacher, authz.ClassesReadStaff, authz.Attrs{}, true},
		{"admin reads staff class detail/members", admin, authz.ClassesReadStaff, authz.Attrs{}, true},
		// 名单批次读取仅 ADMIN（diff 含学号/姓名/班级，《权限与可见性》 admin.roster）。
		{"student cannot read roster batch", student, authz.RosterRead, authz.Attrs{}, false},
		{"assistant cannot read roster batch", assistant, authz.RosterRead, authz.Attrs{}, false},
		{"teacher cannot read roster batch", teacher, authz.RosterRead, authz.Attrs{}, false},
		{"admin reads roster batch", admin, authz.RosterRead, authz.Attrs{}, true},
		// 学生只能改自己。
		{"student updates self", student, authz.UsersUpdateSelf, authz.Attrs{OwnerID: "u1"}, true},
		{"student updates other", student, authz.UsersUpdateSelf, authz.Attrs{OwnerID: "u2"}, false},
		// 队长可审本队，非队长不可。
		{"leader reviews own team", student, authz.TeamReview, authz.Attrs{LeaderID: "u1"}, true},
		{"member cannot review team", student, authz.TeamReview, authz.Attrs{LeaderID: "u2"}, false},
		// 助教范围：本班内允许，跨班拒绝；管理员不限。
		{"assistant in scope", assistant, authz.ExportCreateClassTeam, authz.Attrs{InAssistantScope: true}, true},
		{"assistant out of scope", assistant, authz.ExportCreateClassTeam, authz.Attrs{InAssistantScope: false}, false},
		{"admin ignores scope", admin, authz.TaskManualCheck, authz.Attrs{}, true},
		// 学生不能直接发布/审核/置顶文化。
		{"student cannot review culture", student, authz.CultureReview, authz.Attrs{}, false},
		{"assistant reviews culture", assistant, authz.CultureReview, authz.Attrs{}, true},
		{"assistant cannot pin culture", assistant, authz.CulturePin, authz.Attrs{}, false},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := authz.Authorize(testCase.principal, testCase.action, testCase.attrs)
			if testCase.want && err != nil {
				t.Fatalf("expected allow, got %v", err)
			}
			if !testCase.want {
				if err == nil {
					t.Fatal("expected deny, got allow")
				}
				if code := problem.AsError(err).Code; code != problem.PermissionDenied {
					t.Fatalf("deny code = %s, want PERMISSION_DENIED", code)
				}
			}
		})
	}
}

// TestPrincipalUserUUID pins the malformed-id branch to the login 401.
func TestPrincipalUserUUID(t *testing.T) {
	id := "0192f0c4-7a3b-7c4d-8e9f-000000000001"
	parsed, err := authz.Principal{UserID: id}.UserUUID()
	if err != nil || parsed.String() != id {
		t.Fatalf("valid principal = %s (%v), want %s", parsed, err, id)
	}
	for _, raw := range []string{"", "not-a-uuid"} {
		_, err := authz.Principal{UserID: raw, Role: authz.RoleStudent}.UserUUID()
		boundary := problem.AsError(err)
		if boundary == nil || boundary.Status != 401 || boundary.Code != problem.Unauthenticated ||
			boundary.Detail != "请先登录。" {
			t.Fatalf("UserID %q error = %+v, want 401/UNAUTHENTICATED/请先登录。", raw, boundary)
		}
	}
}

// TestAuthorizeRequiresPrincipal covers the unauthenticated branch.
func TestAuthorizeRequiresPrincipal(t *testing.T) {
	err := authz.Authorize(authz.Principal{}, authz.StatisticsRead, authz.Attrs{})
	if err == nil {
		t.Fatal("expected error for anonymous principal")
	}
	if code := problem.AsError(err).Code; code != problem.Unauthenticated {
		t.Fatalf("code = %s, want UNAUTHENTICATED", code)
	}
}

// TestUnknownActionIsInternal guards the closed vocabulary.
func TestUnknownActionIsInternal(t *testing.T) {
	err := authz.Authorize(authz.Principal{UserID: "u1", Role: authz.RoleAdmin}, authz.Action("nope.nope"), authz.Attrs{})
	if err == nil {
		t.Fatal("expected error")
	}
	if code := problem.AsError(err).Code; code != problem.Internal {
		t.Fatalf("code = %s, want INTERNAL", code)
	}
}

// TestEveryActionHasAllRoles keeps the matrix exhaustive: every action must
// declare a decision for all four roles so an omitted role cannot silently deny.
func TestEveryActionHasAllRoles(t *testing.T) {
	for _, action := range authz.Actions() {
		for _, role := range authz.Roles() {
			principal := authz.Principal{UserID: "u1", Role: role}
			// Can must not panic and must be deterministic; the real assertion is
			// that Authorize never returns INTERNAL (which would mean a missing row).
			err := authz.Authorize(principal, action, authz.Attrs{OwnerID: "u1", LeaderID: "u1", InAssistantScope: true})
			if err == nil {
				continue
			}
			if code := problem.AsError(err).Code; code == problem.Internal {
				t.Fatalf("action %s role %s: policy row missing (INTERNAL)", action, role)
			}
		}
	}
}
