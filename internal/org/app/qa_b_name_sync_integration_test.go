package app_test

// 独立验证（t34）：ADMIN 名单导入同步已认领账号姓名（08 §2.4、ADR-024）。
// 期望：ADMIN 导入在同一事务更新 students.name 与 users.name；ELECTIVE 不改姓名；
// 已软删账号跳过同步；未认领学生没有 users 行可同步。

import (
	"context"
	"testing"

	"jufe-algo/internal/org/app"
	"jufe-algo/test/testutil"
)

func qaBAdminCSV(line string) []byte { return rosterCSV(line) }
func qaBElectiveCSV(line string) []byte {
	return []byte("学号,姓名,班级\n" + line + "\n")
}

func qaBUserName(t *testing.T, st *testutil.OrgStack, username string) (id, name string) {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	if err := conn.QueryRow(context.Background(),
		"SELECT id::text, name FROM iam.users WHERE username=$1", username).Scan(&id, &name); err != nil {
		t.Fatalf("read user %q: %v", username, err)
	}
	return id, name
}

func TestQABAdminImportSyncsClaimedNameOnly(t *testing.T) {
	st := testutil.NewOrgStack(t)
	ctx := context.Background()
	const studentID = "2202601001"

	// 第一次 ADMIN 导入时学生尚未认领：不报错，students.name 写入名单名。
	importRoster(t, st, qaBAdminCSV(studentID+",张三,信息,计科,QA-B-SYNC"), "qa-b-sync-1.csv")
	if _, err := st.Org.Claims.Claim(ctx, app.ClaimInput{
		StudentID: studentID, Name: "张三", Username: "qa_b_sync", Password: "password-2026",
	}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	userID, userName := qaBUserName(t, st, "qa_b_sync")
	if userName != "张三" {
		t.Fatalf("users.name after claim = %q, want 张三", userName)
	}

	// ADMIN 重导改名：students.name 与 users.name 同步更新。
	importRoster(t, st, qaBAdminCSV(studentID+",张三丰,信息,计科,QA-B-SYNC"), "qa-b-sync-2.csv")
	if got := scalarString(t, st, "SELECT name FROM org.students WHERE student_id=$1", studentID); got != "张三丰" {
		t.Fatalf("students.name = %q, want 张三丰", got)
	}
	if _, got := qaBUserName(t, st, "qa_b_sync"); got != "张三丰" {
		t.Fatalf("users.name after ADMIN import = %q, want 张三丰", got)
	}

	// 已软删账号不跟随名单改名。
	conn := testutil.Connect(t, st.DSN)
	if _, err := conn.Exec(ctx, "UPDATE iam.users SET deleted_at=now() WHERE id=$1::uuid", userID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	importRoster(t, st, qaBAdminCSV(studentID+",李四,信息,计科,QA-B-SYNC"), "qa-b-sync-3.csv")
	if got := scalarString(t, st, "SELECT name FROM org.students WHERE student_id=$1", studentID); got != "李四" {
		t.Fatalf("students.name = %q, want 李四", got)
	}
	if _, got := qaBUserName(t, st, "qa_b_sync"); got != "张三丰" {
		t.Fatalf("soft-deleted users.name = %q, want 张三丰 (must be skipped)", got)
	}

	// ELECTIVE 导入只改选课班，不改姓名。
	if _, err := st.Org.Roster.Import(ctx, adminActor(), app.ImportInput{
		Kind: "ELECTIVE", FileName: "qa-b-sync-elective.csv",
		Data: qaBElectiveCSV(studentID + ",王五,QA-B-ELECTIVE"),
	}); err != nil {
		t.Fatalf("elective import: %v", err)
	}
	if got := scalarString(t, st, "SELECT name FROM org.students WHERE student_id=$1", studentID); got != "李四" {
		t.Fatalf("students.name after ELECTIVE = %q, want 李四", got)
	}
	if _, got := qaBUserName(t, st, "qa_b_sync"); got != "张三丰" {
		t.Fatalf("users.name after ELECTIVE = %q, want 张三丰 (ELECTIVE must not sync names)", got)
	}
}

func scalarString(t *testing.T, st *testutil.OrgStack, query string, args ...any) string {
	t.Helper()
	conn := testutil.Connect(t, st.DSN)
	var out string
	if err := conn.QueryRow(context.Background(), query, args...).Scan(&out); err != nil {
		t.Fatalf("scalar query %q: %v", query, err)
	}
	return out
}
