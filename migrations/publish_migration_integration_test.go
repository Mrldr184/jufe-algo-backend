//go:build integration

package migrations

// C0：发布时迁移（-migrate）与启动 schema 校验的集成测试（默认不进 CI，需要真实 PostgreSQL 16）。
//
// 运行方式（只允许本机一次性演练库，禁止指向生产）：
//
//	docker run -d --name jufe-pg-v1-rehearsal -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=algo -p 127.0.0.1:15433:5432 postgres:16
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run 'TestPublishMigration|TestCheckV1Schema' -v ./migrations/
//
// 覆盖 C0 验收的三类场景：
//  1. TestPublishMigrationV1Flow：空库 -migrate 成功 → 重复 -migrate 幂等 → CheckV1Schema 通过；
//  2. TestPublishMigrationRejectsOldDatabase：旧库（goose 0..11）/「同号陷阱」旧库（goose 0..1）/
//     非受管脏库上执行 -migrate 必须失败且不改库（A4 复核建议 3、D7 plain CREATE TABLE 语义）；
//  3. TestCheckV1SchemaRejectsDrift：版本落后 / 版本超前 / 未应用行 / 签名不符 / 缺版本表时启动被拒。
//
// 证据口径说明（Lead 2026-12-05 裁决）：
//  旧 0001~0011 迁移文件在 A 阶段已随基线 squash 删除，无法重放「真实旧库」；
//  这里用 SQL 直接伪造 goose_db_version 与最小旧结构（users.student_id_7/student_id_10、
//  classes.term、platforms.pending_full_sync、submit_logs.problem/lang/contest、
//  system_configs.id、user_solved_problems.first_ac_at），确保拒绝原因确实是版本/签名不符，
//  而不是缺表或连接错误。真实旧库还带有 0002~0011 的其它列/索引，本仿真未覆盖，但签名探测
//  依赖的列与旧库完全一致。

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	"jufe-algo/app/common/data/migrate"
)

// seedGooseVersionTable 按 goose v3 实际结构建版本表并写入给定 (version_id,is_applied) 行，
// 用于伪造旧库版本历史（0 是 goose 建表哨兵，迁移版本从 1 开始）。
func seedGooseVersionTable(t *testing.T, db *sql.DB, rows []gooseRow) {
	t.Helper()
	mustExec(t, db, "创建 goose_db_version", `CREATE TABLE goose_db_version (
  id SERIAL NOT NULL,
  version_id BIGINT NOT NULL,
  is_applied BOOLEAN NOT NULL,
  tstamp TIMESTAMP DEFAULT NOW(),
  PRIMARY KEY (id)
)`)
	for i, row := range rows {
		mustExec(t, db, "写入 goose 版本行", "INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, $2)", row.Version, row.Applied)
		_ = i
	}
	if got := readGooseRows(t, db); gooseRowsString(got) != gooseRowsString(rows) {
		t.Fatalf("伪造 goose_db_version 失败：got %s want %s", gooseRowsString(got), gooseRowsString(rows))
	}
}

// seedOldPreV1Schema 伪造「v1 之前的旧结构」中与签名相关的表/列（不含 contest_calendar）。
// 依据 18 §4：users 双学号列、classes.term、platforms.pending_full_sync、
// submit_logs.problem/lang/contest、system_configs.id、user_solved_problems.first_ac_at。
func seedOldPreV1Schema(t *testing.T, db *sql.DB) {
	t.Helper()
	mustExec(t, db, "旧 users", `CREATE TABLE users (
  id BIGSERIAL PRIMARY KEY,
  username VARCHAR(64) NOT NULL DEFAULT '',
  student_id_7 VARCHAR(16),
  student_id_10 VARCHAR(16)
)`)
	mustExec(t, db, "旧 classes", "CREATE TABLE classes (id BIGSERIAL PRIMARY KEY, name VARCHAR(128) NOT NULL DEFAULT '', term VARCHAR(16) NOT NULL DEFAULT '')")
	mustExec(t, db, "旧 platforms", "CREATE TABLE platforms (id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL DEFAULT 0, platform VARCHAR(16) NOT NULL DEFAULT '', username VARCHAR(128) NOT NULL DEFAULT '', pending_full_sync BOOLEAN NOT NULL DEFAULT FALSE)")
	mustExec(t, db, "旧 submit_logs", "CREATE TABLE submit_logs (id BIGSERIAL PRIMARY KEY, problem TEXT NOT NULL DEFAULT '', lang VARCHAR(64) NOT NULL DEFAULT '', contest VARCHAR(128) NOT NULL DEFAULT '')")
	mustExec(t, db, "旧 system_configs", "CREATE TABLE system_configs (id BIGSERIAL PRIMARY KEY, key VARCHAR(128) NOT NULL DEFAULT '', value TEXT NOT NULL DEFAULT '')")
	mustExec(t, db, "旧 user_solved_problems", "CREATE TABLE user_solved_problems (user_id BIGINT NOT NULL DEFAULT 0, platform VARCHAR(16) NOT NULL DEFAULT '', problem_key VARCHAR(255) NOT NULL DEFAULT '', first_ac_at TIMESTAMPTZ NOT NULL DEFAULT NOW())")
}

// seedSameNumberTrapSchema 构造「goose 版本为 0,1 与 v1 同号、但结构是旧库」的陷阱库：
// 版本断言能通过，必须靠 v1 结构签名拒绝（A4 复核建议 3 的核心场景）。
func seedSameNumberTrapSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	seedGooseVersionTable(t, db, []gooseRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}})
	seedOldPreV1Schema(t, db)
}

// schemaTables 返回 public schema 全部基表名（含 goose_db_version），用于断言「失败不改库」。
func schemaTables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	return queryStrings(t, db, "SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1")
}

// TestPublishMigrationV1Flow 覆盖空库 → -migrate 成功 → 重复 -migrate 幂等 → 启动校验通过。
func TestPublishMigrationV1Flow(t *testing.T) {
	ctx := context.Background()
	db := openRehearsalDB(t)
	resetPublicSchema(t, db)

	if n := mustQueryInt(t, db, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'"); n != 0 {
		t.Fatalf("STEP 0 失败：演练库 public schema 应为空，实际 %d 张表", n)
	}
	t.Log("STEP 0 空库就绪：public schema 0 张表")

	// STEP 1：空库执行发布迁移（等价 ./jufe-algo -migrate）。
	if err := migrate.RunPublishMigration(ctx, db, FS); err != nil {
		t.Fatalf("STEP 1 失败：空库 -migrate 报错: %v", err)
	}
	assertGooseBaselineState(t, db)
	assertBusinessTableInventory(t, db)
	fp1 := fingerprintSchema(t, db)
	// 启动校验（等价服务正常启动时的 fail-fast 检查）必须通过。
	if err := migrate.CheckV1Schema(ctx, db); err != nil {
		t.Fatalf("STEP 1 失败：-migrate 后启动校验未通过: %v", err)
	}
	t.Logf("EVIDENCE ① 空库 -migrate 成功：goose=[0:true 1:true]；36 表齐全；CheckV1Schema 通过；fingerprint=%+v", fp1)

	// STEP 2：重复执行 -migrate 必须幂等（发布脚本重复跑不报错、schema 不变）。
	if err := migrate.RunPublishMigration(ctx, db, FS); err != nil {
		t.Fatalf("STEP 2 失败：重复 -migrate 应幂等成功，实际报错: %v", err)
	}
	fp2 := fingerprintSchema(t, db)
	if fp2 != fp1 {
		t.Fatalf("STEP 2 失败：重复 -migrate 后 schema 变化：before=%+v after=%+v", fp1, fp2)
	}
	if rows := readGooseRows(t, db); gooseRowsString(rows) != "[0:true 1:true]" {
		t.Fatalf("STEP 2 失败：重复 -migrate 后 goose_db_version 变化: %s", gooseRowsString(rows))
	}
	if err := migrate.CheckV1Schema(ctx, db); err != nil {
		t.Fatalf("STEP 2 失败：重复 -migrate 后启动校验未通过: %v", err)
	}
	t.Logf("EVIDENCE ② 重复 -migrate 幂等：schema 指纹不变 %+v；goose 仍为 [0:true 1:true]；CheckV1Schema 通过", fp2)
}

// TestPublishMigrationRejectsOldDatabase 覆盖旧库/同号陷阱/非受管脏库执行 -migrate 必须失败，
// 并断言失败不改动 schema 与版本表（A4 复核建议 3、D7 plain CREATE TABLE 语义）。
func TestPublishMigrationRejectsOldDatabase(t *testing.T) {
	ctx := context.Background()

	t.Run("旧库 goose 0..11", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		versions := make([]gooseRow, 0, 12)
		for v := int64(0); v <= 11; v++ {
			versions = append(versions, gooseRow{Version: v, Applied: true})
		}
		seedGooseVersionTable(t, db, versions)
		seedOldPreV1Schema(t, db)
		beforeTables := schemaTables(t, db)
		beforeGoose := gooseRowsString(readGooseRows(t, db))

		err := migrate.RunPublishMigration(ctx, db, FS)
		if err == nil {
			t.Fatal("旧库（goose 0..11）执行 -migrate 必须失败，实际成功（会静默跳过 v1 迁移）")
		}
		if !strings.Contains(err.Error(), "max(version_id)=11") {
			t.Fatalf("错误应指出当前 max(version_id)=11，实际: %v", err)
		}
		if !strings.Contains(err.Error(), "旧库") || !strings.Contains(err.Error(), "-migrate") || !strings.Contains(err.Error(), "rebuild-db-v1.sh") {
			t.Fatalf("错误应给出旧库处置与 -migrate/rebuild-db-v1.sh 提示，实际: %v", err)
		}
		if got := schemaTables(t, db); !slices.Equal(got, beforeTables) {
			t.Fatalf("失败的 -migrate 不应改动 schema：before=%v after=%v", beforeTables, got)
		}
		if got := gooseRowsString(readGooseRows(t, db)); got != beforeGoose {
			t.Fatalf("失败的 -migrate 不应改动 goose_db_version：before=%s after=%s", beforeGoose, got)
		}
		if migrate.CheckV1Schema(ctx, db) == nil {
			t.Fatal("旧库启动校验必须拒绝，实际通过")
		}
		t.Logf("EVIDENCE ③ 旧库 0..11 被拒且未改库：err=%v", err)
	})

	t.Run("同号陷阱 goose 0..1 + 旧结构", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		seedSameNumberTrapSchema(t, db)
		beforeTables := schemaTables(t, db)

		err := migrate.RunPublishMigration(ctx, db, FS)
		if err == nil {
			t.Fatal("同号陷阱旧库（goose 0,1 但结构是旧库）执行 -migrate 必须失败，实际成功")
		}
		// 版本断言应通过、由结构签名拒绝：报错必须指出具体结构差异，而不是版本号。
		if !strings.Contains(err.Error(), "结构与 v1 基线不符") {
			t.Fatalf("错误应指出 v1 结构签名不符，实际: %v", err)
		}
		for _, want := range []string{"contest_calendar", "student_id_10", "term", "problem_name", "first_ac_at", "system_configs"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("结构差异清单应包含 %q，实际: %v", want, err)
			}
		}
		if got := schemaTables(t, db); !slices.Equal(got, beforeTables) {
			t.Fatalf("失败的 -migrate 不应改动 schema：before=%v after=%v", beforeTables, got)
		}
		if got := gooseRowsString(readGooseRows(t, db)); got != "[0:true 1:true]" {
			t.Fatalf("失败的 -migrate 不应改动 goose_db_version，实际 %s", got)
		}
		if migrate.CheckV1Schema(ctx, db) == nil {
			t.Fatal("同号陷阱旧库启动校验必须拒绝，实际通过")
		}
		t.Logf("EVIDENCE ④ 同号陷阱（goose=[0:true 1:true]，旧结构）被签名拒绝且未改库：err=%v", err)
	})

	t.Run("非受管旧库无版本表", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		seedOldPreV1Schema(t, db)
		beforeTables := schemaTables(t, db)

		err := migrate.RunPublishMigration(ctx, db, FS)
		if err == nil {
			t.Fatal("无 goose 版本表的非空旧库执行 -migrate 必须失败，实际成功")
		}
		if !strings.Contains(err.Error(), "非受管数据库") {
			t.Fatalf("错误应指出非受管数据库，实际: %v", err)
		}
		if got := schemaTables(t, db); !slices.Equal(got, beforeTables) {
			t.Fatalf("失败的 -migrate 不应改动 schema：before=%v after=%v", beforeTables, got)
		}
		t.Logf("EVIDENCE ⑤ 非受管非空库被拒且未改库：err=%v", err)
	})

	t.Run("受管空库但有业务表（脏库）", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		seedGooseVersionTable(t, db, []gooseRow{{Version: 0, Applied: true}})
		seedOldPreV1Schema(t, db)

		err := migrate.RunPublishMigration(ctx, db, FS)
		if err == nil {
			t.Fatal("版本表只有 0 哨兵但已有业务表的脏库执行 -migrate 必须失败，实际成功")
		}
		if !strings.Contains(err.Error(), "脏库") {
			t.Fatalf("错误应指出脏库/版本记录与结构不一致，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑥ 受管空库但有业务表的脏库被拒：err=%v", err)
	})
}

// TestCheckV1SchemaRejectsDrift 覆盖服务启动校验（CheckV1Schema）的正反例：
// 版本落后、版本超前、存在未应用行、签名不符、缺版本表都必须 fail-fast。
func TestCheckV1SchemaRejectsDrift(t *testing.T) {
	ctx := context.Background()

	t.Run("版本记录缺失（落后）", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		if err := migrate.RunPublishMigration(ctx, db, FS); err != nil {
			t.Fatalf("准备 v1 库失败: %v", err)
		}
		mustExec(t, db, "删除基线版本行（模拟版本落后）", "DELETE FROM goose_db_version WHERE version_id = 1")
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("goose 版本行缺失时启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "未迁移到 v1") || !strings.Contains(err.Error(), "-migrate") {
			t.Fatalf("错误应指出未迁移并给出 -migrate 提示，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑦ 版本落后被拒：err=%v", err)
	})

	t.Run("版本超前", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		if err := migrate.RunPublishMigration(ctx, db, FS); err != nil {
			t.Fatalf("准备 v1 库失败: %v", err)
		}
		mustExec(t, db, "写入未来版本行（模拟版本超前/旧库）", "INSERT INTO goose_db_version (version_id, is_applied) VALUES (2, TRUE)")
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("max(version_id)=2 时启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "max(version_id)=2") {
			t.Fatalf("错误应指出 max(version_id)=2，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑧ 版本超前被拒：err=%v", err)
	})

	t.Run("存在未应用行", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		if err := migrate.RunPublishMigration(ctx, db, FS); err != nil {
			t.Fatalf("准备 v1 库失败: %v", err)
		}
		mustExec(t, db, "写入未应用版本行", "INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, FALSE)")
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("存在未应用版本行时启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "版本状态不明") {
			t.Fatalf("错误应指出版本状态不明，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑨ 未应用行被拒：err=%v", err)
	})

	t.Run("签名不符（goose 0,1 但旧结构）", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		seedSameNumberTrapSchema(t, db)
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("同号陷阱旧结构启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "结构与 v1 基线不符") {
			t.Fatalf("错误应指出 v1 结构签名不符，实际: %v", err)
		}
		if !strings.Contains(err.Error(), "-migrate") || !strings.Contains(err.Error(), "rebuild-db-v1.sh") {
			t.Fatalf("错误必须带 -migrate 与 rebuild-db-v1.sh 提示，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑩ 签名不符被拒：err=%v", err)
	})

	t.Run("仅 classes.term 单项签名不符", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		// 版本记录与其它签名都按 v1 伪造，只有 classes.term 仍是旧列：
		// 证明签名判定逐项生效、不是「缺表」造成的误拒。
		seedGooseVersionTable(t, db, []gooseRow{{Version: 0, Applied: true}, {Version: 1, Applied: true}})
		mustExec(t, db, "伪造 v1 除 classes.term 外的签名", `CREATE TABLE contest_calendar (id BIGSERIAL PRIMARY KEY);
CREATE TABLE users (id BIGSERIAL PRIMARY KEY, student_id VARCHAR(10));
CREATE TABLE classes (id BIGSERIAL PRIMARY KEY, name VARCHAR(128) NOT NULL DEFAULT '', term VARCHAR(16) NOT NULL DEFAULT '');
CREATE TABLE submit_logs (id BIGSERIAL PRIMARY KEY, problem_name TEXT NOT NULL DEFAULT '');
CREATE TABLE user_solved_problems (user_id BIGINT NOT NULL DEFAULT 0, platform VARCHAR(16) NOT NULL DEFAULT '', problem_key VARCHAR(255) NOT NULL DEFAULT '', first_ac_time TIMESTAMPTZ NOT NULL DEFAULT NOW());
CREATE TABLE system_configs (key VARCHAR(128) PRIMARY KEY, value TEXT NOT NULL DEFAULT '')`)
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("仅 classes.term 不符时启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "classes 仍含 term 列") {
			t.Fatalf("错误应精确指出 classes.term，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑪ 单项签名不符（classes.term）被精确拒绝：err=%v", err)
	})

	t.Run("缺少版本表", func(t *testing.T) {
		db := openRehearsalDB(t)
		resetPublicSchema(t, db)
		err := migrate.CheckV1Schema(ctx, db)
		if err == nil {
			t.Fatal("空库启动校验必须拒绝，实际通过")
		}
		if !strings.Contains(err.Error(), "数据库未初始化") || !strings.Contains(err.Error(), "-migrate") {
			t.Fatalf("错误应指出数据库未初始化并给出 -migrate 提示，实际: %v", err)
		}
		t.Logf("EVIDENCE ⑫ 空库启动被拒：err=%v", err)
	})
}
