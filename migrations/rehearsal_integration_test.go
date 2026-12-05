//go:build integration

package migrations

// A3：v1 基线空库全链演练（默认不进 CI，需要真实 PostgreSQL 16）。
//
// 运行方式（一次性容器，绝不指向生产库）：
//
//	docker run -d --name jufe-pg-v1-rehearsal -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=algo -p 127.0.0.1:15433:5432 postgres:16
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -tags=integration -run TestV1BaselineRehearsal -v ./migrations/
//
// 安全护栏：未设置 JUFE_TEST_POSTGRES_DSN 时 t.Skip；DSN 的 host:port 不是 127.0.0.1:15433
// 时 t.Fatal 硬拒（防误连生产 47.98.117.254）。测试开始会 DROP SCHEMA public CASCADE 并重建，
// 因此只允许指向一次性演练库。
//
// 覆盖 A 门禁硬性证据：
//   ① 空库 goose_db_version：version=0 哨兵 + version=1 基线（三条断言见下，Lead 2026-12-05 裁决）；
//   ② 36 张业务表齐全；
//   ③ 迁移重复执行无变化（schema 指纹 + goose 行不变）；
//   ④ Up→Down→Up 后表/索引/约束数量与名字指纹与首次一致；
//   ⑤ 生成列实测 2202506853→0256853、9 位学号被 CHECK 拒、重复学号被 UNIQUE 拒；
//   ⑥ 12+ 变更表最小 DML 冒烟（含部分唯一、复合 FK 级联、JSONB 读写）。

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"jufe-algo/app/common/data/migrate"

	"github.com/pressly/goose/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	rehearsalDSNEnv = "JUFE_TEST_POSTGRES_DSN"
	rehearsalHost   = "127.0.0.1"
	rehearsalPort   = "15433"
)

// checkRehearsalDSN 是演练库安全护栏：只允许本机一次性容器 127.0.0.1:15433（或 localhost:15433）。
// 生产库 47.98.117.254 以及任何其它 host/port 一律硬拒，避免误连。
func checkRehearsalDSN(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("解析 %s 失败: %w", rehearsalDSNEnv, err)
	}
	host, port := u.Hostname(), u.Port()
	if (host != rehearsalHost && host != "localhost") || port != rehearsalPort {
		return "", fmt.Errorf("安全拒绝：演练库只允许 %s:%s，当前 DSN 指向 %s:%s（禁止误连生产库）",
			rehearsalHost, rehearsalPort, host, port)
	}
	return dsn, nil
}

// openRehearsalDB 打开一次性演练库，带「只允许 127.0.0.1:15433」安全护栏。
func openRehearsalDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv(rehearsalDSNEnv)
	if dsn == "" {
		t.Skipf("%s 未设置，跳过 v1 基线空库全链演练", rehearsalDSNEnv)
	}
	if _, err := checkRehearsalDSN(dsn); err != nil {
		t.Fatalf("%v", err)
	}

	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("连接演练库失败: %v", err)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		t.Fatalf("获取 sql.DB 失败: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

// resetPublicSchema 清空一次性演练库（只允许在受护栏保护的 DSN 上调用）。
func resetPublicSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec("DROP SCHEMA IF EXISTS public CASCADE"); err != nil {
		t.Fatalf("清空 public schema 失败: %v", err)
	}
	if _, err := db.Exec("CREATE SCHEMA public"); err != nil {
		t.Fatalf("重建 public schema 失败: %v", err)
	}
}

func queryStrings(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(query, args...)
	if err != nil {
		t.Fatalf("查询失败 %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0, 64)
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("扫描失败 %q: %v", query, err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历失败 %q: %v", query, err)
	}
	return out
}

func mustQueryInt(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("查询整数失败 %q: %v", query, err)
	}
	return n
}

func hashNames(names []string) string {
	sum := sha256.Sum256([]byte(strings.Join(names, "\n")))
	return hex.EncodeToString(sum[:])
}

// schemaFingerprint 是 Up→Down→Up 对称性比较用的 schema 指纹（名字集合 + 数量 + hash）。
type schemaFingerprint struct {
	Tables         int
	Indexes        int
	Constraints    int
	TableHash      string
	IndexHash      string
	ConstraintHash string
}

func fingerprintSchema(t *testing.T, db *sql.DB) schemaFingerprint {
	t.Helper()
	tables := queryStrings(t, db, "SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version' ORDER BY 1")
	indexes := queryStrings(t, db, "SELECT indexname FROM pg_indexes WHERE schemaname = 'public' ORDER BY 1")
	constraints := queryStrings(t, db, "SELECT conname FROM pg_constraint WHERE connamespace = 'public'::regnamespace ORDER BY 1")
	return schemaFingerprint{
		Tables:         len(tables),
		Indexes:        len(indexes),
		Constraints:    len(constraints),
		TableHash:      hashNames(tables),
		IndexHash:      hashNames(indexes),
		ConstraintHash: hashNames(constraints),
	}
}

type gooseRow struct {
	Version int64
	Applied bool
}

func readGooseRows(t *testing.T, db *sql.DB) []gooseRow {
	t.Helper()
	rows, err := db.Query("SELECT version_id, is_applied FROM goose_db_version ORDER BY id")
	if err != nil {
		t.Fatalf("读取 goose_db_version 失败: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]gooseRow, 0, 2)
	for rows.Next() {
		var r gooseRow
		if err := rows.Scan(&r.Version, &r.Applied); err != nil {
			t.Fatalf("扫描 goose_db_version 失败: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历 goose_db_version 失败: %v", err)
	}
	return out
}

func gooseRowsString(rows []gooseRow) string {
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		parts = append(parts, fmt.Sprintf("%d:%t", r.Version, r.Applied))
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func assertGooseBaselineState(t *testing.T, db *sql.DB) {
	t.Helper()
	rows := readGooseRows(t, db)
	if len(rows) != 2 {
		t.Fatalf("goose_db_version 应有 2 行（version=0 哨兵 + version=1 基线），实际 %d：%s", len(rows), gooseRowsString(rows))
	}
	if rows[0].Version != 0 || !rows[0].Applied {
		t.Fatalf("goose_db_version 第一行应为 (version=0, applied=true) 哨兵，实际 %s", gooseRowsString(rows))
	}
	if rows[1].Version != 1 || !rows[1].Applied {
		t.Fatalf("goose_db_version 第二行应为 (version=1, applied=true) 基线，实际 %s", gooseRowsString(rows))
	}
	// Lead 裁决的三条断言（0 行不是迁移，是 goose 建表哨兵）。
	if got := mustQueryInt(t, db, "SELECT count(*) FROM goose_db_version WHERE version_id = 1 AND is_applied = TRUE"); got != 1 {
		t.Fatalf("断言 a 失败：version_id=1 且 applied 的行数应为 1，实际 %d", got)
	}
	var maxVersion int64
	if err := db.QueryRow("SELECT max(version_id) FROM goose_db_version").Scan(&maxVersion); err != nil {
		t.Fatalf("读取 max(version_id) 失败: %v", err)
	}
	if maxVersion != 1 {
		t.Fatalf("断言 b 失败：max(version_id) 应为 1，实际 %d", maxVersion)
	}
	if got := mustQueryInt(t, db, "SELECT count(*) FROM goose_db_version"); got != 2 {
		t.Fatalf("断言 c 失败：goose_db_version 总行数应为 2（0 哨兵 + 1 基线），实际 %d", got)
	}
	t.Logf("EVIDENCE ① goose_db_version rows=%s；version_id=1 applied=1；max(version_id)=1；总行数=2（0 为 goose 建表哨兵，非迁移）", gooseRowsString(rows))
}

func assertBusinessTableInventory(t *testing.T, db *sql.DB) {
	t.Helper()
	got := queryStrings(t, db, "SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version' ORDER BY 1")
	want := slices.Clone(expectedTables)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("业务表清单不符（%d vs %d）：got=%v want=%v", len(got), len(want), got, want)
	}
	if len(got) != 36 {
		t.Fatalf("业务表数量应为 36，实际 %d", len(got))
	}
	t.Logf("EVIDENCE ② public schema 业务表=%d 张（goose_db_version 另计）", len(got))
}

// mustExec 执行 DML；失败即终止并打印 SQL。
func mustExec(t *testing.T, db *sql.DB, label, query string, args ...any) sql.Result {
	t.Helper()
	res, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("%s 失败: %v\nSQL: %s", label, err, query)
	}
	return res
}

// mustInsertReturningID 执行 INSERT ... RETURNING id 并返回新 id。
func mustInsertReturningID(t *testing.T, db *sql.DB, label, query string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(query, args...).Scan(&id); err != nil {
		t.Fatalf("%s 失败: %v\nSQL: %s", label, err, query)
	}
	return id
}

// TestV1BaselineRehearsal 是 A3 门禁的全链演练主测试。
func TestV1BaselineRehearsal(t *testing.T) {
	ctx := context.Background()
	db := openRehearsalDB(t)
	resetPublicSchema(t, db)

	if n := mustQueryInt(t, db, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'"); n != 0 {
		t.Fatalf("STEP 0 失败：演练库 public schema 应为空，实际 %d 张表", n)
	}
	t.Log("STEP 0 空库就绪：public schema 0 张表")

	// ---------- STEP 1：空库首次 Up ----------
	if err := migrate.RunUp(ctx, db, FS); err != nil {
		t.Fatalf("STEP 1 失败：空库执行 v1 基线迁移报错: %v", err)
	}
	assertGooseBaselineState(t, db)
	assertBusinessTableInventory(t, db)
	fp1 := fingerprintSchema(t, db)
	t.Logf("STEP 1 首次 Up 完成：goose=[0:true 1:true]；tables=%d indexes=%d constraints=%d；fingerprint=%+v",
		fp1.Tables, fp1.Indexes, fp1.Constraints, fp1)
	if fp1.Tables != 36 {
		t.Fatalf("STEP 1 业务表数量应为 36，实际 %d", fp1.Tables)
	}

	// ---------- STEP 2：重复执行 Up（幂等） ----------
	if err := migrate.RunUp(ctx, db, FS); err != nil {
		t.Fatalf("STEP 2 失败：重复执行迁移报错: %v", err)
	}
	fp2 := fingerprintSchema(t, db)
	if fp2 != fp1 {
		t.Fatalf("STEP 2 失败：重复执行迁移后 schema 发生变化：before=%+v after=%+v", fp1, fp2)
	}
	if rows := readGooseRows(t, db); gooseRowsString(rows) != "[0:true 1:true]" {
		t.Fatalf("STEP 2 失败：重复执行后 goose_db_version 变化: %s", gooseRowsString(rows))
	}
	t.Logf("EVIDENCE ④重复执行无变化：schema 指纹一致 %+v；goose 行仍为 [0:true 1:true]", fp2)

	// ---------- STEP 3：Down 回滚到 0 ----------
	provider, err := goose.NewProvider(goose.DialectPostgres, db, FS, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatalf("STEP 3 失败：构造 goose provider 失败: %v", err)
	}
	results, err := provider.DownTo(ctx, 0)
	if err != nil {
		t.Fatalf("STEP 3 失败：DownTo(0) 报错: %v", err)
	}
	if len(results) != 1 || results[0].Source.Version != 1 {
		t.Fatalf("STEP 3 失败：DownTo(0) 应只回滚 version=1 一条，实际 %d 条", len(results))
	}
	if n := mustQueryInt(t, db, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'"); n != 0 {
		t.Fatalf("STEP 3 失败：Down 后业务表应为 0，实际 %d", n)
	}
	if n := mustQueryInt(t, db, "SELECT count(*) FROM pg_indexes WHERE schemaname = 'public' AND tablename <> 'goose_db_version'"); n != 0 {
		t.Fatalf("STEP 3 失败：Down 后业务索引应为 0，实际 %d", n)
	}
	if rows := readGooseRows(t, db); gooseRowsString(rows) != "[0:true]" {
		t.Fatalf("STEP 3 失败：Down 后 goose_db_version 应只剩 0 哨兵，实际 %s", gooseRowsString(rows))
	}
	t.Log("STEP 3 Down 完成：业务表=0、索引=0、goose=[0:true]")

	// ---------- STEP 4：再次 Up（Up→Down→Up 对称） ----------
	if err := migrate.RunUp(ctx, db, FS); err != nil {
		t.Fatalf("STEP 4 失败：Down 后再次 Up 报错: %v", err)
	}
	fp4 := fingerprintSchema(t, db)
	if fp4 != fp1 {
		t.Fatalf("STEP 4 失败：Up→Down→Up 后 schema 与首次不一致：first=%+v again=%+v", fp1, fp4)
	}
	assertGooseBaselineState(t, db)
	assertBusinessTableInventory(t, db)
	t.Logf("EVIDENCE ⑤Up→Down→Up 对称：tables/indexes/constraints=%d/%d/%d，指纹与首次完全一致", fp4.Tables, fp4.Indexes, fp4.Constraints)

	// ---------- STEP 5：生成列 + 三条拒绝用例 ----------
	adminClassID := mustInsertReturningID(t, db, "创建行政班",
		"INSERT INTO classes (type, name, college, major) VALUES ('admin', '软件工程231班', '计算机学院', '软件工程') RETURNING id")
	electiveClassID := mustInsertReturningID(t, db, "创建选班班",
		"INSERT INTO classes (type, name) VALUES ('elective', '算法竞赛1班') RETURNING id")

	adminID := mustInsertReturningID(t, db, "创建管理员（无学号 NULL）",
		"INSERT INTO users (username, password, name, role_id) VALUES ('jufe_admin', 'x', '管理员', 2) RETURNING id")
	teacherID := mustInsertReturningID(t, db, "创建教师（无学号 NULL）",
		"INSERT INTO users (username, password, name, role_id) VALUES ('teacher01', 'x', '教师', 3) RETURNING id")
	studentID := mustInsertReturningID(t, db, "创建学生（10 位学号）",
		"INSERT INTO users (username, password, name, role_id, student_id, class_id, elective_class_id) VALUES ('2306010101', 'x', '张三', 0, '2202506853', $1, $2) RETURNING id",
		adminClassID, electiveClassID)

	// 生成列实测（users.student_id_7 = 0256853，CHAR(7)，长度 7）。
	var generated, classID, electiveID int64
	var generatedLen int
	var generatedText string
	if err := db.QueryRow("SELECT id, student_id_7, length(student_id_7), class_id, elective_class_id FROM users WHERE id = $1", studentID).
		Scan(&generated, &generatedText, &generatedLen, &classID, &electiveID); err != nil {
		t.Fatalf("STEP 5 失败：读取 users.student_id_7 失败: %v", err)
	}
	if generatedText != "0256853" || generatedLen != 7 {
		t.Fatalf("STEP 5 失败：生成列期望 0256853(7)，实际 %q(len=%d)", generatedText, generatedLen)
	}
	if classID != adminClassID || electiveID != electiveClassID {
		t.Fatalf("STEP 5 失败：班级外键未写入 admin=%d elective=%d", classID, electiveID)
	}
	if n := mustQueryInt(t, db, "SELECT count(*) FROM users WHERE student_id IS NULL AND id IN ($1, $2)", adminID, teacherID); n != 2 {
		t.Fatalf("STEP 5 失败：学号可空时多行 NULL 应允许（管理员+教师=2），实际 %d", n)
	}
	t.Logf("EVIDENCE ⑤生成列实测：2202506853 -> %q（length=%d），班级外键 admin=%d elective=%d；多行 NULL 学号允许（2 行）", generatedText, generatedLen, classID, electiveID)

	// 拒绝用例 1：9 位学号被 CHECK 拒绝。
	_, err = db.Exec("INSERT INTO users (username, password, student_id) VALUES ('bad9', 'x', '220250685')")
	if err == nil || !strings.Contains(err.Error(), "ck_users_student_id_format") {
		t.Fatalf("STEP 5 拒绝用例 1 失败：9 位学号应被 ck_users_student_id_format 拒绝，实际 err=%v", err)
	}
	t.Logf("EVIDENCE ⑤拒绝用例 1：9 位学号被 CHECK 拒绝，err=%v", err)

	// 拒绝用例 2：重复 10 位学号被部分唯一索引拒绝。
	_, err = db.Exec("INSERT INTO users (username, password, student_id) VALUES ('dup', 'x', '2202506853')")
	if err == nil || !strings.Contains(err.Error(), "uq_users_student_id") {
		t.Fatalf("STEP 5 拒绝用例 2 失败：重复学号应被 uq_users_student_id 拒绝，实际 err=%v", err)
	}
	t.Logf("EVIDENCE ⑤拒绝用例 2：重复学号被 UNIQUE 拒绝，err=%v", err)

	// ---------- STEP 6：12+ 变更表最小 DML 冒烟 ----------
	// 6.1 roster_batches + roster_entries（kind/source_row/errors/committed_at/生成列）。
	batchID := mustInsertReturningID(t, db, "创建名单批次",
		"INSERT INTO roster_batches (kind, file_name, file_size_bytes, file_sha256, total_rows, added_rows, status) VALUES ('admin', 'roster.csv', 128, $1, 1, 1, 'previewed') RETURNING id",
		strings.Repeat("a", 64))
	entryID := mustInsertReturningID(t, db, "创建名单条目",
		"INSERT INTO roster_entries (kind, batch_id, row_no, student_id, name, class_name, source_row) VALUES ('admin', $1, 2, '2202506853', '张三', '软件工程231班', '{\"学号\":\"2202506853\",\"姓名\":\"张三\"}'::jsonb) RETURNING id",
		batchID)
	var entryGenerated string
	var entryErrors string
	if err := db.QueryRow("SELECT student_id_7, errors::text FROM roster_entries WHERE id = $1", entryID).Scan(&entryGenerated, &entryErrors); err != nil {
		t.Fatalf("STEP 6 失败：读取 roster_entries 生成列/errors 失败: %v", err)
	}
	if entryGenerated != "0256853" {
		t.Fatalf("STEP 6 失败：roster_entries.student_id_7 期望 0256853，实际 %q", entryGenerated)
	}
	if entryErrors != "[]" {
		t.Fatalf("STEP 6 失败：roster_entries.errors 默认值应为 []，实际 %q", entryErrors)
	}
	mustExec(t, db, "提交名单批次",
		"UPDATE roster_batches SET status = 'committed', committed_at = NOW() WHERE id = $1", batchID)
	t.Logf("EVIDENCE ⑥-1 roster_batches/roster_entries OK：batch=%d entry=%d 生成列=%q errors=%q", batchID, entryID, entryGenerated, entryErrors)

	// 6.2 platforms + spider_sync_statuses（复合 FK；删平台级联删同步状态）。
	platformID := mustInsertReturningID(t, db, "创建 OJ 绑定",
		"INSERT INTO platforms (user_id, platform, username, binding_version, bound_at) VALUES ($1, 'LuoGu', 'zhangsan', 1, NOW()) RETURNING id", studentID)
	mustExec(t, db, "创建同步状态",
		"INSERT INTO spider_sync_statuses (user_id, platform, mode, status, head_submit_id, pending_full_sync) VALUES ($1, 'LuoGu', 'plugin', 'idle', '100', TRUE)", studentID)
	mustExec(t, db, "删除 OJ 绑定（应级联删同步状态）", "DELETE FROM platforms WHERE id = $1", platformID)
	if n := mustQueryInt(t, db, "SELECT count(*) FROM spider_sync_statuses WHERE user_id = $1 AND platform = 'LuoGu'", studentID); n != 0 {
		t.Fatalf("STEP 6 失败：删除 platforms 后 spider_sync_statuses 应级联清空，实际残留 %d", n)
	}
	t.Log("EVIDENCE ⑥-2 platforms/spider_sync_statuses OK：复合 FK + ON DELETE CASCADE 实测通过")

	// 6.3 spider_refresh_jobs（活跃任务部分唯一 + 状态机字段）。
	jobID := mustInsertReturningID(t, db, "创建刷新任务",
		"INSERT INTO spider_refresh_jobs (user_id, platform, kind, source, requested_by, status, attempts) VALUES ($1, '', 'manual', 'admin', $2, 'queued', 0) RETURNING id", studentID, adminID)
	_, err = db.Exec("INSERT INTO spider_refresh_jobs (user_id, platform, kind, status) VALUES ($1, '', 'manual', 'queued')", studentID)
	if err == nil || !strings.Contains(err.Error(), "uq_spider_jobs_active") {
		t.Fatalf("STEP 6 失败：同用户同平台同 kind 第二条活跃任务应被 uq_spider_jobs_active 拒绝，实际 err=%v", err)
	}
	mustExec(t, db, "更新任务状态", "UPDATE spider_refresh_jobs SET status = 'success', finished_at = NOW() WHERE id = $1", jobID)
	mustExec(t, db, "终态后再次建同 key 任务", "INSERT INTO spider_refresh_jobs (user_id, platform, kind, status) VALUES ($1, '', 'manual', 'queued')", studentID)
	t.Logf("EVIDENCE ⑥-3 spider_refresh_jobs OK：活跃部分唯一拒绝重复 queued；终态后可再建（job=%d）", jobID)

	// 6.4 submit_logs（新列名 contest_id/problem_name/language/raw_status）。
	mustExec(t, db, "写入提交记录",
		"INSERT INTO submit_logs (user_id, platform, submit_id, contest_id, problem_key, problem_name, verdict, language, raw_status, time) VALUES ($1, 'CodeForces', 'S1', 'cf-1001', '1000A', 'A+B', 'AC', 'GNU C++17', 'Accepted', '2026-12-05T10:00:00Z')", studentID)
	_, err = db.Exec("INSERT INTO submit_logs (user_id, platform, submit_id, contest_id, problem_key, problem_name, verdict, time) VALUES ($1, 'CodeForces', 'S1', '', '1000A', 'A+B', 'WA', '2026-12-05T10:01:00Z')", studentID)
	if err == nil || !strings.Contains(err.Error(), "uq_submit_logs_user_platform_submit") {
		t.Fatalf("STEP 6 失败：重复 (user,platform,submit_id) 应被唯一约束拒绝，实际 err=%v", err)
	}
	var problemName, language string
	if err := db.QueryRow("SELECT problem_name, language FROM submit_logs WHERE user_id = $1 AND platform = 'CodeForces' AND submit_id = 'S1'", studentID).Scan(&problemName, &language); err != nil {
		t.Fatalf("STEP 6 失败：读取 submit_logs 新列失败: %v", err)
	}
	t.Logf("EVIDENCE ⑥-4 submit_logs OK：新列 problem_name=%q language=%q；重复提交被 UNIQUE 拒绝", problemName, language)

	// 6.5 user_solved_problems（first_ac_time 改名）+ user_platform_daily_stats（submits/ac_submits/ac_count）。
	mustExec(t, db, "写入去重过题",
		"INSERT INTO user_solved_problems (user_id, platform, problem_key, problem_name, first_ac_time) VALUES ($1, 'CodeForces', '1000A', 'A+B', '2026-12-05T10:00:00Z')", studentID)
	mustExec(t, db, "写入每日汇总",
		"INSERT INTO user_platform_daily_stats (user_id, platform, stat_date, submits, ac_submits, ac_count) VALUES ($1, 'CodeForces', '2026-12-05', 3, 2, 1)", studentID)
	var submits, acSubmits, acCount int
	if err := db.QueryRow("SELECT submits, ac_submits, ac_count FROM user_platform_daily_stats WHERE user_id = $1 AND platform = 'CodeForces' AND stat_date = '2026-12-05'", studentID).
		Scan(&submits, &acSubmits, &acCount); err != nil {
		t.Fatalf("STEP 6 失败：读取 user_platform_daily_stats 失败: %v", err)
	}
	if submits != 3 || acSubmits != 2 || acCount != 1 {
		t.Fatalf("STEP 6 失败：daily stats 计数不符 got=%d/%d/%d", submits, acSubmits, acCount)
	}
	t.Logf("EVIDENCE ⑥-5 user_solved_problems/user_platform_daily_stats OK：submits/ac_submits/ac_count=%d/%d/%d", submits, acSubmits, acCount)

	// 6.6 contest_calendar（新表：UNIQUE + end_at>=start_at + raw JSONB）。
	calendarID := mustInsertReturningID(t, db, "写入赛历",
		"INSERT INTO contest_calendar (platform, platform_contest_id, title, url, start_at, duration_seconds, end_at, rule_type, kind, source, raw) VALUES ('CodeForces', 'cf-1001', 'Codeforces Round 1001', 'https://codeforces.com/contest/1001', '2026-12-06T10:00:00Z', 7200, '2026-12-06T12:00:00Z', 'CF', 'weekly', 'api', '{\"round\":1001}'::jsonb) RETURNING id")
	_, err = db.Exec("INSERT INTO contest_calendar (platform, platform_contest_id, start_at, end_at) VALUES ('CodeForces', 'cf-1001', '2026-12-06T10:00:00Z', '2026-12-06T12:00:00Z')")
	if err == nil || !strings.Contains(err.Error(), "uq_contest_calendar_platform_external") {
		t.Fatalf("STEP 6 失败：重复 (platform,platform_contest_id) 应被拒绝，实际 err=%v", err)
	}
	_, err = db.Exec("INSERT INTO contest_calendar (platform, platform_contest_id, start_at, end_at) VALUES ('AtCoder', 'abc-1', '2026-12-06T12:00:00Z', '2026-12-06T10:00:00Z')")
	if err == nil || !strings.Contains(err.Error(), "ck_contest_calendar_end_after_start") {
		t.Fatalf("STEP 6 失败：end_at < start_at 应被 ck_contest_calendar_end_after_start 拒绝，实际 err=%v", err)
	}
	var rawRound string
	if err := db.QueryRow("SELECT raw->>'round' FROM contest_calendar WHERE id = $1", calendarID).Scan(&rawRound); err != nil {
		t.Fatalf("STEP 6 失败：读取 contest_calendar.raw 失败: %v", err)
	}
	t.Logf("EVIDENCE ⑥-6 contest_calendar OK：id=%d raw->>'round'=%q；UNIQUE 与 end_at>=start_at 均实测", calendarID, rawRound)

	// 6.7 operation_logs（detail JSONB）+ system_configs（key 主键、无 id、UPSERT）。
	oplogID := mustInsertReturningID(t, db, "写入操作日志",
		"INSERT INTO operation_logs (service, action, operator_id, operator_role, target_type, target_id, detail) VALUES ('user', 'admin.roster.commit', $1, 2, 'roster_batch', $2, '{\"kind\":\"admin\",\"added\":1}'::jsonb) RETURNING id", adminID, batchID)
	var detailKind string
	if err := db.QueryRow("SELECT detail->>'kind' FROM operation_logs WHERE id = $1", oplogID).Scan(&detailKind); err != nil {
		t.Fatalf("STEP 6 失败：读取 operation_logs.detail 失败: %v", err)
	}
	if detailKind != "admin" {
		t.Fatalf("STEP 6 失败：operation_logs.detail JSONB 读回不符: %q", detailKind)
	}
	mustExec(t, db, "写入系统配置",
		"INSERT INTO system_configs (key, value, updated_by) VALUES ('register.invite_code.teacher', 'INV-2026', $1) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by", adminID)
	mustExec(t, db, "UPSERT 系统配置",
		"INSERT INTO system_configs (key, value, updated_by) VALUES ('register.invite_code.teacher', 'INV-2027', $1) ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by", adminID)
	var configValue string
	if err := db.QueryRow("SELECT value FROM system_configs WHERE key = 'register.invite_code.teacher'").Scan(&configValue); err != nil {
		t.Fatalf("STEP 6 失败：读取 system_configs 失败: %v", err)
	}
	if configValue != "INV-2027" {
		t.Fatalf("STEP 6 失败：system_configs UPSERT 期望 INV-2027，实际 %q", configValue)
	}
	t.Logf("EVIDENCE ⑥-7 operation_logs(detail jsonb) + system_configs(key PK UPSERT) OK：detail.kind=%q config=%q", detailKind, configValue)

	// 收尾：再确认一次 36 表清单与最终 goose 状态（DML 不应影响 schema）。
	assertBusinessTableInventory(t, db)
	assertGooseBaselineState(t, db)
	t.Log("PASS v1 基线空库全链演练全部通过（①~⑥）")
}

// TestRehearsalDSNGuard 验证安全护栏：只接受 127.0.0.1:15433 / localhost:15433，生产库硬拒。
func TestRehearsalDSNGuard(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		wantErr bool
	}{
		{"本机演练库", "postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable", false},
		{"localhost 演练库", "postgres://postgres:postgres@localhost:15433/algo?sslmode=disable", false},
		{"生产库", "postgres://u:p@47.98.117.254:5432/algo?sslmode=disable", true},
		{"本机错端口", "postgres://u:p@127.0.0.1:5432/algo?sslmode=disable", true},
		{"无法解析", "://bad-dsn", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := checkRehearsalDSN(tc.dsn)
			if tc.wantErr && err == nil {
				t.Fatalf("DSN %q 应被安全护栏拒绝，实际通过", tc.dsn)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("DSN %q 应通过安全护栏，实际报错: %v", tc.dsn, err)
			}
		})
	}
}
