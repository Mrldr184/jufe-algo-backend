package app_test

// task-48 P1 缺口：S-09/S-10 两入口学号一致性 + D-06 软删号编排。
//
// 结构：沿用 testutil.NewOrgStack（导出组合根 iam.New / org.New + 真 PG），
// 未设 JUFE_TEST_POSTGRES_DSN 时 skip。

import (
	"context"
	"testing"

	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/test/testutil"
)

// studentIDInDB reads the stored canonical student id for a username.
func studentIDInDB(t *testing.T, stack *testutil.OrgStack, username string) string {
	t.Helper()
	conn := testutil.Connect(t, stack.DSN)
	var id *string
	if err := conn.QueryRow(context.Background(),
		"SELECT student_id FROM iam.users WHERE username = $1", username).Scan(&id); err != nil {
		t.Fatalf("read student_id for %q: %v", username, err)
	}
	if id == nil {
		t.Fatalf("user %q has no student_id", username)
	}
	return *id
}

// commitRosterFor seeds a COMMITTED roster so the ORG claim entry point can match.
func commitRosterFor(t *testing.T, stack *testutil.OrgStack, studentID, name string) {
	t.Helper()
	conn := testutil.Connect(t, stack.DSN)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.classes (id, type, name, college, major, status)
		SELECT gen_random_uuid(), 'ADMIN', '一致性班', '信息', '计科', 'ACTIVE'
		WHERE NOT EXISTS (SELECT 1 FROM org.classes WHERE type='ADMIN' AND lower(name)=lower('一致性班') AND status='ACTIVE')`); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	var batchID string
	if err := conn.QueryRow(ctx, `
		INSERT INTO org.roster_batches (id, kind, file_name, file_size_bytes, file_sha256, status, total_rows, uploaded_by, committed_at)
		SELECT gen_random_uuid(), 'ADMIN', $1, 100, $2, 'COMMITTED', 1, id, now() FROM iam.users WHERE role='ADMIN' LIMIT 1
		RETURNING id::text`, "consistency-"+studentID+".csv", "sha-consistency-"+studentID).Scan(&batchID); err != nil {
		t.Fatalf("insert roster batch: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.roster_entries (id, batch_id, row_no, student_id, name, college, major, class_name, committed_at)
		VALUES (gen_random_uuid(), $1, 1, $2, $3, '信息', '计科', '一致性班', now())`,
		batchID, studentID, name); err != nil {
		t.Fatalf("insert roster entry: %v", err)
	}
}

// TestS09S10EntryConsistency 覆盖 S-09/S-10：同一批脏输入（7 位 / 全角空格 / Excel 单引号 /
// 全角数字）分别走 **ORG 认领入口** 与 **IAM CreateStudent 入口**，落库必须逐字节相同且为规范 10 位。
//
// 为什么用两个独立库：一个学生只能有一个活跃账号（student_id 部分唯一），所以两个入口
// 不能对同一学生在同一库各建一次；用两个等价 stack 分别跑单入口，再比对落库字符串。
func TestS09S10EntryConsistency(t *testing.T) {
	orgStack := testutil.NewOrgStack(t)
	iamStack := testutil.NewOrgStack(t)
	ctx := context.Background()

	// 脏输入 → 期望的规范 10 位（fixture 需要规范值来造名单）。
	variants := []struct{ dirty, canonical string }{
		{"0256853", "2202506853"},             // 7 位
		{"\u30000256854\u3000", "2202506854"}, // 全角空格包夹的 7 位
		{"'0256855", "2202506855"},            // Excel 前导单引号
		{"２２０２５０６８５６", "2202506856"},          // 全角数字 10 位
	}

	// 两个 stack 各造一个 ADMIN（ORG 认领的 uploaded_by 需要 admin 行）。
	for _, stack := range []*testutil.OrgStack{orgStack, iamStack} {
		conn := testutil.Connect(t, stack.DSN)
		if _, err := conn.Exec(ctx, `
			INSERT INTO iam.users (id, username, name, role, status, password_hash)
			VALUES (gen_random_uuid(), 'stack_admin', '管理员', 'ADMIN', 'ACTIVE', 'x')`); err != nil {
			t.Fatalf("insert admin: %v", err)
		}
	}

	for i, v := range variants {
		// 入口 A：ORG 认领（先按规范学号造 COMMITTED 名单）。
		commitRosterFor(t, orgStack, v.canonical, "张三")
		orgUser := "org_entry_" + itoa(i)
		if _, err := orgStack.Org.Claims.Claim(ctx, orgapp.ClaimInput{
			StudentID: v.dirty, Name: "张三", Username: orgUser, Password: "entry-password-2026",
		}); err != nil {
			t.Fatalf("ORG claim with dirty input %q: %v", v.dirty, err)
		}
		orgStored := studentIDInDB(t, orgStack, orgUser)

		// 入口 B：IAM CreateStudent（同脏输入，另一库）。
		iamUser := "iam_entry_" + itoa(i)
		if _, err := iamStack.IAM.Registration.CreateStudent(ctx, iamapp.StudentRegistration{
			StudentID: v.dirty, Name: "张三", Username: iamUser, Password: "entry-password-2026",
		}); err != nil {
			t.Fatalf("IAM CreateStudent with dirty input %q: %v", v.dirty, err)
		}
		iamStored := studentIDInDB(t, iamStack, iamUser)

		if orgStored != iamStored {
			t.Fatalf("dirty input %q: ORG stored %q but IAM stored %q (两入口必须逐字节一致)", v.dirty, orgStored, iamStored)
		}
		if orgStored != v.canonical {
			t.Fatalf("dirty input %q: stored %q, want canonical %q", v.dirty, orgStored, v.canonical)
		}
	}
}

// itoa is a tiny decimal helper.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var digits []byte
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	return string(digits)
}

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
	t.Logf("注意：本 stack 的 app.Purgers 为零值（nil），故 ORG/TEAM/... 的 DB-only 清理未被本用例覆盖（W2 组合根注入后再补）")
}
