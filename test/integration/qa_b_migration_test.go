//go:build integration

package integration_test

// 独立验证（t34）：从 00003（仍含 iam.users.email）升级到 00004 的迁移路径。
// 期望：旧用户保留、email 列与 lower(email) 索引删除、不导出邮箱数据；
// username lower 唯一索引在迁移后仍生效；重复执行 migrate 幂等。

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/test/testutil"
)

func TestQABDropEmailMigration(t *testing.T) {
	testutil.RequirePostgres(t, "B 包删邮箱迁移")
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)

	oldDir := t.TempDir()
	for _, name := range []string{
		"00001_init.sql",
		"00002_submissions_platform_contest_index.sql",
		"00003_roster_single_table.sql",
	} {
		data, err := os.ReadFile(filepath.Join(root, "migrations", name))
		if err != nil {
			t.Fatalf("read old migration %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(oldDir, name), data, 0o600); err != nil {
			t.Fatalf("copy old migration %s: %v", name, err)
		}
	}
	env := testutil.EnvWith("DATABASE_URL=" + dsn)
	oldRun := testutil.Run(t, bin, root, env, "migrate", "-migrations", oldDir)
	if oldRun.ExitCode != 0 {
		t.Fatalf("old-schema migrate exit=%d; stdout=%s; stderr=%s", oldRun.ExitCode, oldRun.Stdout, oldRun.Stderr)
	}

	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, email, password_hash)
		VALUES (gen_random_uuid(), 'qa_b_old_user', '旧邮箱用户', 'STUDENT', 'ACTIVE', 'old@example.invalid', 'x')`); err != nil {
		t.Fatalf("seed old user with email: %v", err)
	}

	newRun := testutil.Run(t, bin, root, env, "migrate")
	if newRun.ExitCode != 0 {
		t.Fatalf("upgrade migrate exit=%d; stdout=%s; stderr=%s", newRun.ExitCode, newRun.Stdout, newRun.Stderr)
	}

	var emailColumns int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema='iam' AND table_name='users' AND column_name='email'`).Scan(&emailColumns); err != nil {
		t.Fatalf("check email column: %v", err)
	}
	if emailColumns != 0 {
		t.Fatalf("iam.users.email still exists after 00004")
	}
	var emailIndexes int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FROM pg_indexes
		WHERE schemaname='iam' AND indexname='uq_users_email_lower'`).Scan(&emailIndexes); err != nil {
		t.Fatalf("check email index: %v", err)
	}
	if emailIndexes != 0 {
		t.Fatalf("uq_users_email_lower still exists after 00004")
	}
	var username string
	if err := conn.QueryRow(ctx, "SELECT username FROM iam.users WHERE username='qa_b_old_user'").Scan(&username); err != nil {
		t.Fatalf("old user lost after migration: %v", err)
	}

	// username 大小写不敏感唯一仍生效（lower(username) 部分唯一）。
	_, err := conn.Exec(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES (gen_random_uuid(), 'QA_B_OLD_USER', '重复名', 'STUDENT', 'ACTIVE', 'x')`)
	if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
		t.Fatalf("case-insensitive duplicate username err = %v, want SQLSTATE 23505", err)
	}

	rerun := testutil.Run(t, bin, root, env, "migrate")
	if rerun.ExitCode != 0 {
		t.Fatalf("second migrate exit=%d; stdout=%s; stderr=%s", rerun.ExitCode, rerun.Stdout, rerun.Stderr)
	}
}
