package db_test

// I 组 — 数据库约束（07 `3.2 / `3.3）在真实 PostgreSQL 上逐条断言。
//
// 这些约束是「代码以为有、迁移可能没建」的高风险点（ORG checklist `7.22），
// 所以直接问 pg_constraint / 直接撞约束，而不是信任 repo 层。
// 未设 JUFE_TEST_POSTGRES_DSN 时整体 skip（PR 档无 DB）。

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"jufe-algo/test/testutil"
)

// newSchemaDB creates a migrated throwaway database and returns a connection.
func newSchemaDB(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	return testutil.Connect(t, dsn)
}

// execOK runs a statement expecting success.
func execOK(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("expected success for %q: %v", sql, err)
	}
}

// execFail runs a statement expecting a constraint violation.
func execFail(t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(context.Background(), sql, args...); err == nil {
		t.Fatalf("expected a constraint violation for %q, but it succeeded", sql)
	}
}

// TestI01UsernamePartialUnique covers 07:105 + 07:120: lower(username) is unique only
// among live rows, so a soft-deleted row releases the name.
func TestI01UsernamePartialUnique(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'CaseUser', 'A', 'STUDENT', 'x')`)
	// 反例：大小写不同的同名活跃行 -> 唯一冲突。
	execFail(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'caseuser', 'B', 'STUDENT', 'x')`)
	// 正例：软删后同名校验释放（部分唯一 WHERE deleted_at IS NULL）。
	execOK(t, conn, `UPDATE iam.users SET deleted_at = now() WHERE lower(username) = 'caseuser'`)
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'caseuser', 'C', 'STUDENT', 'x')`)
}

// TestI02StudentIDPartialUnique covers 07:111: unique WHERE NOT NULL; repeated NULLs
// are allowed (可空唯一 NULL 纪律).
func TestI02StudentIDPartialUnique(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, student_id, password_hash)
		VALUES (gen_random_uuid(), 'uniq_u1', 'A', 'STUDENT', '2202506853', 'x')`)
	execFail(t, conn, `INSERT INTO iam.users (id, username, name, role, student_id, password_hash)
		VALUES (gen_random_uuid(), 'uniq_u2', 'B', 'STUDENT', '2202506853', 'x')`)
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'uniq_u3', 'C', 'STUDENT', 'x')`)
	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'uniq_u4', 'D', 'STUDENT', 'x')`)
}

// TestI03EnumChecks covers 07:109/110/131/135: text+CHECK enums reject lowercase values.
func TestI03EnumChecks(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	execFail(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'badrole', 'A', 'student', 'x')`)
	execFail(t, conn, `INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES (gen_random_uuid(), 'badstatus', 'A', 'STUDENT', 'active', 'x')`)
	execFail(t, conn, `INSERT INTO org.classes (id, type, name) VALUES (gen_random_uuid(), 'class', 'A')`)
	execOK(t, conn, `INSERT INTO org.classes (id, type, name) VALUES (gen_random_uuid(), 'ADMIN', 'OK')`)
}

// TestI04StudentConstraints covers 《数据长什么样》: the 10-digit primary key, the name/class
// CHECKs, the RESTRICT foreign keys, and the import-log CHECKs.
func TestI04StudentConstraints(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	var classID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.classes (id, type, name) VALUES (gen_random_uuid(), 'ADMIN', 'SE-I04') RETURNING id::text`).Scan(&classID); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	execOK(t, conn, `INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2202506853', '张三', $1)`, classID)
	// 主键：同一学号重复插入 → 23505。
	execFail(t, conn, `INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2202506853', '张三', $1)`, classID)
	// 学号必须是 10 位数字。
	execFail(t, conn, `INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('0256853', '张三', $1)`, classID)
	// 两个班都空 → CHECK 拒绝；任一非空即可。
	execFail(t, conn, `INSERT INTO org.students (student_id, name) VALUES ('2202506854', '李四')`)
	execOK(t, conn, `INSERT INTO org.students (student_id, name, elective_class_id) VALUES ('2202506854', '李四', $1)`, classID)
	// 姓名 1..64。
	execFail(t, conn, `INSERT INTO org.students (student_id, name, admin_class_id) VALUES ('2202506855', '', $1)`, classID)
	// FK RESTRICT：班级仍有名单学生时不能物理删。
	execFail(t, conn, `DELETE FROM org.classes WHERE id = $1`, classID)
	// 学生全部迁走/删除后，班级可删。
	execOK(t, conn, `DELETE FROM org.students WHERE student_id IN ('2202506853','2202506854')`)
	execOK(t, conn, `DELETE FROM org.classes WHERE id = $1`, classID)

	// roster_imports：状态枚举与计数非负。
	uploader := "00000000-0000-7000-8000-0000000000e1"
	execOK(t, conn, `INSERT INTO org.roster_imports (id, kind, file_name, status, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'x.csv', 'FAILED', $1)`, uploader)
	execFail(t, conn, `INSERT INTO org.roster_imports (id, kind, file_name, status, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'x.csv', 'PREVIEWED', $1)`, uploader)
	execFail(t, conn, `INSERT INTO org.roster_imports (id, kind, file_name, status, total_rows, uploaded_by)
		VALUES (gen_random_uuid(), 'ADMIN', 'x.csv', 'SUCCEEDED', -1, $1)`, uploader)
	execFail(t, conn, `INSERT INTO org.roster_imports (id, kind, file_name, status, uploaded_by)
		VALUES (gen_random_uuid(), 'STUDENT', 'x.csv', 'SUCCEEDED', $1)`, uploader)
}

// TestI05MembershipFKSetNull covers 07:177-179: deleting a class NULLs the membership
// column instead of deleting the row.
func TestI05MembershipFKSetNull(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	var classID, userID string
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO org.classes (id, type, name) VALUES (gen_random_uuid(), 'ADMIN', 'SE-SETNULL') RETURNING id::text`).Scan(&classID); err != nil {
		t.Fatalf("insert class: %v", err)
	}
	if err := conn.QueryRow(context.Background(), `
		INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'setnull_user', 'A', 'STUDENT', 'x') RETURNING id::text`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	execOK(t, conn, `INSERT INTO org.memberships (user_id, admin_class_id) VALUES ($1,$2)`, userID, classID)
	execOK(t, conn, `DELETE FROM org.classes WHERE id = $1`, classID)

	var adminClass *string
	if err := conn.QueryRow(context.Background(), `SELECT admin_class_id::text FROM org.memberships WHERE user_id=$1`, userID).Scan(&adminClass); err != nil {
		t.Fatalf("read membership: %v", err)
	}
	if adminClass != nil {
		t.Fatalf("membership.admin_class_id = %v, want NULL (ON DELETE SET NULL)", *adminClass)
	}
	var rows int
	if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM org.memberships WHERE user_id=$1`, userID).Scan(&rows); err != nil {
		t.Fatalf("count membership: %v", err)
	}
	if rows != 1 {
		t.Fatalf("membership row deleted (%d rows); must be kept with NULL column", rows)
	}
}

// TestI06PasswordChangedAtNullable covers 08:377: NULL = still on a temporary password.
func TestI06PasswordChangedAtNullable(t *testing.T) {
	testutil.RequirePostgres(t, "DB 约束")
	conn := newSchemaDB(t)

	execOK(t, conn, `INSERT INTO iam.users (id, username, name, role, password_hash)
		VALUES (gen_random_uuid(), 'pwd_null', 'A', 'STUDENT', 'x')`)
	var changed *string
	if err := conn.QueryRow(context.Background(),
		"SELECT password_changed_at::text FROM iam.users WHERE username='pwd_null'").Scan(&changed); err != nil {
		t.Fatalf("read password_changed_at: %v", err)
	}
	if changed != nil {
		t.Fatalf("password_changed_at = %v, want NULL by default", *changed)
	}
}
