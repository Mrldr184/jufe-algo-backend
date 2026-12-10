//go:build integration

package integration_test

// 独立验证（t9）：从 A 核心之前的结构（00002，仍有 roster_batches/entries）升级到
// 最新迁移——旧表与测试数据必须被删除、不回填，新表建立（07 §7-1、01 §5）。
// 单独验证「当前库 migrate」路径，而不只是空库迁移。

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jufe-algo/test/testutil"
)

func TestQAMigrateFromPreRosterSchema(t *testing.T) {
	testutil.RequirePostgres(t, "名单迁移")
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)

	// 只带 00001/00002 的旧迁移目录：复现 A 核心之前的 schema。
	oldDir := t.TempDir()
	for _, name := range []string{"00001_init.sql", "00002_submissions_platform_contest_index.sql"} {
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

	// 旧库里的名单数据：迁移必须直接删除且不回填。
	conn := testutil.Connect(t, dsn)
	ctx := context.Background()
	if _, err := conn.Exec(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES (gen_random_uuid(), 'qa_migrate_admin', '管理员', 'ADMIN', 'ACTIVE', 'x')`); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.roster_batches (id, kind, file_name, file_size_bytes, file_sha256, status, total_rows, uploaded_by)
		SELECT gen_random_uuid(), 'ADMIN', 'old-test.csv', 100, 'sha-old', 'COMMITTED', 1, id
		FROM iam.users WHERE username='qa_migrate_admin'`); err != nil {
		t.Fatalf("seed old batch: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO org.roster_entries (id, batch_id, row_no, student_id, name, college, major, class_name, committed_at)
		SELECT gen_random_uuid(), b.id, 1, '2202506853', '旧数据', '信息', '计科', '旧班', now()
		FROM org.roster_batches b WHERE b.file_name='old-test.csv'`); err != nil {
		t.Fatalf("seed old entry: %v", err)
	}

	newRun := testutil.Run(t, bin, root, env, "migrate")
	if newRun.ExitCode != 0 {
		t.Fatalf("upgrade migrate exit=%d; stdout=%s; stderr=%s", newRun.ExitCode, newRun.Stdout, newRun.Stderr)
	}

	var oldTables int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FROM pg_tables WHERE schemaname='org' AND tablename IN ('roster_batches','roster_entries')`).Scan(&oldTables); err != nil {
		t.Fatalf("count old tables: %v", err)
	}
	if oldTables != 0 {
		t.Fatalf("old roster tables still exist after upgrade: %d", oldTables)
	}
	var students int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM org.students").Scan(&students); err != nil {
		t.Fatalf("count students: %v", err)
	}
	if students != 0 {
		t.Fatalf("students = %d after upgrade, want 0 (旧表数据不迁移/不回填)", students)
	}
	var imports int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM org.roster_imports").Scan(&imports); err != nil {
		t.Fatalf("count roster_imports: %v", err)
	}
	if imports != 0 {
		t.Fatalf("roster_imports = %d after upgrade, want 0 (旧数据不迁移)", imports)
	}
	var sourceBatch int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema='org' AND table_name='memberships' AND column_name='source_batch_id'`).Scan(&sourceBatch); err != nil {
		t.Fatalf("check memberships column: %v", err)
	}
	if sourceBatch != 0 {
		t.Fatalf("org.memberships.source_batch_id still exists after upgrade")
	}
}
