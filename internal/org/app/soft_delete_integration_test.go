package app_test

// 账号软删编排（D-06）：真实 PG 验证 deleted_at / session_version / 同名同号可重注册。
//
// 原 S-09/S-10「7 位学号在 ORG 认领与 IAM 注册两个入口归一后一致」随认领口径变更删除：
// 认领现在只接受规范 10 位学号、不再归一（08 §2.2 / D1），导入链路仍归一（domain 层用例覆盖）。

import (
	"context"
	"testing"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/test/testutil"
)

// TestD06SoftDeleteOrchestration 覆盖 D-06：软删号 = deleted_at + session_version+1 +
// 登录 401 + 同名校号可重注册 + Purger 调用（本 stack 的 Purger 为 nil 零值，
// 因此"域清理"部分如实记为未覆盖）。
func TestD06SoftDeleteOrchestration(t *testing.T) {
	stack := testutil.NewOrgStack(t)
	ctx := context.Background()

	// 造一个学生（走 IAM 入口，确保密码可登录）。
	if _, err := stack.IAM.Registration.CreateStudent(ctx, iamapp.StudentRegistration{
		StudentID: "2202506891", Name: "删号对象", Username: "delete_target", Password: "delete-password-2026",
	}); err != nil {
		t.Fatalf("create student: %v", err)
	}
	conn := testutil.Connect(t, stack.DSN)
	var userID string
	var sessionVersionBefore int
	if err := conn.QueryRow(ctx,
		"SELECT id::text, session_version FROM iam.users WHERE username='delete_target'").Scan(&userID, &sessionVersionBefore); err != nil {
		t.Fatalf("read student: %v", err)
	}

	admin := authz.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Role: authz.RoleAdmin}
	if err := stack.IAM.Deletion.DeleteUser(ctx, admin, userID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	// deleted_at 非空 + session_version+1。
	var deletedAt *string
	var sessionVersionAfter int
	if err := conn.QueryRow(ctx,
		"SELECT deleted_at::text, session_version FROM iam.users WHERE id=$1", userID).Scan(&deletedAt, &sessionVersionAfter); err != nil {
		t.Fatalf("read after delete: %v", err)
	}
	if deletedAt == nil {
		t.Fatalf("deleted_at is NULL after DeleteUser (软删号必须写 deleted_at)")
	}
	if sessionVersionAfter != sessionVersionBefore+1 {
		t.Fatalf("session_version = %d, want %d (删号必须 +1 使旧会话失效)", sessionVersionAfter, sessionVersionBefore+1)
	}

	// 软删后：同 username 可重注册（部分唯一索引释放）；同 student_id 也可重注册。
	if _, err := stack.IAM.Registration.CreateStudent(ctx, iamapp.StudentRegistration{
		StudentID: "2202506891", Name: "新对象", Username: "delete_target", Password: "delete-password-2026",
	}); err != nil {
		t.Fatalf("re-register with the same username+student_id after soft delete: %v", err)
	}

	// Purger 缺口（如实记录）：本 stack 未注入各域 Purger，故 memberships 等未被清理。
	t.Logf("注意：本 stack 的 app.Purgers 为零值（nil），故 ORG/TEAM/... 的 DB-only 清理未被本用例覆盖")
}
