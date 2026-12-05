package migrate

// v1 发布迁移与启动 schema 校验（C0：15 决策 11 / §8，18 D9，A4 复核建议 3）。
//
// 背景：
//   - v1 是空库基线：migrations/ 只剩 0001_v1_baseline.sql，goose 只应用 version=1；
//   - 迁移只在发布窗口执行一次（jufe-algo -migrate），服务启动不再 RunUp，只校验 schema；
//   - 旧库已应用 version 1..11，与 v1 基线「同号」：只判断 version=1 是否存在会让 goose
//     对旧库静默 no-op（A4 复核建议 3），所以启动校验与 -migrate 前置断言都必须叠加 v1
//     结构签名，不能只看版本表。
//
// 版本口径（18 §7 A3 证据 / Lead 2026-12-05 裁决）：
//   goose_db_version 恰好 2 行：
//     (version_id=0, is_applied=true) 是 goose 建版本表时的哨兵行，不计入迁移数；
//     (version_id=1, is_applied=true) 是唯一已应用迁移；
//   不允许其它版本行、不允许未应用行（goose Down 会删行，因此「无未应用行」恒成立）。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// V1BaselineVersion 是 v1 空库基线在 goose_db_version 中唯一的已应用迁移版本号。
const V1BaselineVersion int64 = 1

// v1ExpectedGooseRows 是 v1 受管库 goose_db_version 的总行数（0 哨兵 + 1 基线）。
const v1ExpectedGooseRows = 2

// publishMigrateHint 是版本/签名校验失败时给运维的可操作提示。
// 只描述命令与文档位置，不包含密码、token 或 DSN（避免日志泄露）。
const publishMigrateHint = "服务启动不再自动执行迁移；请按 DEPLOYMENT.md「发布 / 回滚」在发布窗口先执行 ./jufe-algo -migrate（deploy/scripts/deploy-release.sh 会自动调用）；" +
	"若是旧库（已应用 1..11）不能原地升级，请用 deploy/scripts/rebuild-db-v1.sh 走「停服 → 旧库改名 algo_pre_v1 → 新建空库 → -migrate → 起服务」"

// gooseVersionRow 是 goose_db_version 的一行版本记录（不含自增 id）。
type gooseVersionRow struct {
	Version int64
	Applied bool
}

func (r gooseVersionRow) String() string {
	return fmt.Sprintf("(%d,%t)", r.Version, r.Applied)
}

func formatGooseVersionRows(rows []gooseVersionRow) string {
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		parts = append(parts, row.String())
	}
	if len(parts) == 0 {
		return "[]"
	}
	return "[" + strings.Join(parts, " ") + "]"
}

// v1SignatureProbe 是 v1 基线的结构签名（一次查询取回全部布尔事实）。
//
// 逐条依据（改动任何一条都必须同步调整迁移基线与 integration 用例）：
//  1. ContestCalendarExists：v1 唯一新增表 contest_calendar（15 §1/§4.4、18 §3/§4.11）；
//  2. UsersStudentIDExists：v1 把旧 student_id_7/student_id_10 双列改为单列 student_id(10 位)
//     + 生成列 student_id_7（15 §4.1、18 §4.1、决策 9）；
//  3. UsersStudentID10Absent：旧库存在 student_id_10（18 §4.1「删除 student_id_10」）；
//  4. ClassesTermAbsent：v1 删除学期维度，classes 无 term（15 §0 决策 4、§4.2；18 §4.2）；
//  5. SubmitLogsProblemNameExists / SubmitLogsProblemAbsent：v1 把 submit_logs.problem 改名
//     problem_name（18 §4.8「重命名：problem→problem_name」）；
//  6. SolvedFirstAcTimeExists / SolvedFirstAcAtAbsent：v1 把 user_solved_problems.first_ac_at
//     改名 first_ac_time（18 §4.9）；
//  7. SystemConfigsIDAbsent：v1 的 system_configs 以 key 为 PK、无 id 列（18 §4.13）。
//
// 以上都来自「旧库同号但结构不同」且低成本可探的事实，任一条不成立即拒绝启动/-migrate。
type v1SignatureProbe struct {
	ContestCalendarExists       bool
	UsersStudentIDExists        bool
	UsersStudentID10Absent      bool
	ClassesTermAbsent           bool
	SubmitLogsProblemNameExists bool
	SubmitLogsProblemAbsent     bool
	SolvedFirstAcTimeExists     bool
	SolvedFirstAcAtAbsent       bool
	SystemConfigsIDAbsent       bool
}

const (
	// gooseVersionTableExistsSQL 用 to_regclass 探测版本表是否存在（不依赖 information_schema 行数）。
	gooseVersionTableExistsSQL = "SELECT to_regclass('public." + GooseVersionTable + "') IS NOT NULL"
	// readGooseVersionRowsSQL 读取全部版本行；按 id 排序保持与 goose 写入顺序一致（便于报错时人读）。
	readGooseVersionRowsSQL = "SELECT version_id, is_applied FROM " + GooseVersionTable + " ORDER BY id"
	// listPublicTablesSQL 列出 public schema 的基表（用于「非受管非空库」判定，最多打印 20 张）。
	listPublicTablesSQL = `SELECT table_name
  FROM information_schema.tables
 WHERE table_schema = 'public'
   AND table_type = 'BASE TABLE'
 ORDER BY table_name
 LIMIT 20`
	// v1SignatureProbeSQL 一次取回 v1SignatureProbe 的全部布尔事实，避免多次往返。
	v1SignatureProbeSQL = `SELECT
  to_regclass('public.contest_calendar') IS NOT NULL,
  EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id'),
  NOT EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id_10'),
  NOT EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'classes' AND column_name = 'term'),
  EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'submit_logs' AND column_name = 'problem_name'),
  NOT EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'submit_logs' AND column_name = 'problem'),
  EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'user_solved_problems' AND column_name = 'first_ac_time'),
  NOT EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'user_solved_problems' AND column_name = 'first_ac_at'),
  NOT EXISTS (SELECT 1 FROM information_schema.columns
           WHERE table_schema = 'public' AND table_name = 'system_configs' AND column_name = 'id')`
)

// CheckV1Schema 校验当前数据库是否为「已发布迁移到 v1 基线」的受管库：
//  1. goose_db_version 存在；
//  2. 版本记录恰好是 0 哨兵 + version=1 且无其它行（含旧库 1..11 拒绝）；
//  3. v1 结构签名成立（见 v1SignatureProbe）。
//
// 服务启动时调用本函数而不是 RunUp；不通过必须 fail-fast（禁止启动期自动迁移）。
func CheckV1Schema(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return errors.New("migrate: nil *sql.DB")
	}
	return inspectV1Schema(ctx, sqlDB)
}

// RunPublishMigration 是发布窗口的一次性迁移入口（cmd/server -migrate 调用）：
//   - 前置断言（RunUp 内部）只允许空库 / 受管空库 / 已恰为 v1 的库，旧库明确报错；
//   - 执行全部 up 迁移（空库即建 36 表基线）；
//   - 迁移后再次校验版本 + 签名，失败时命令行退出码非 0，发布脚本随之中止。
//
// 本函数不启动 HTTP / Redis / worker，仓库内只有 cmd/server 的 -migrate 分支调用它。
func RunPublishMigration(ctx context.Context, sqlDB *sql.DB, fsys fs.FS) error {
	if err := RunUp(ctx, sqlDB, fsys); err != nil {
		return err
	}
	if err := CheckV1Schema(ctx, sqlDB); err != nil {
		return fmt.Errorf("migrate: 发布迁移执行后 schema 校验失败: %w", err)
	}
	return nil
}

// inspectV1Schema 是 CheckV1Schema 的内部实现（也供 RunPublishMigration 复用）。
func inspectV1Schema(ctx context.Context, sqlDB *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	exists, rows, err := readGooseVersionRows(ctx, sqlDB)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("数据库未初始化：public schema 缺少 %s 版本表（schema 不是 v1 基线）。%s", GooseVersionTable, publishMigrateHint)
	}
	if err := evaluateGooseVersionRows(rows); err != nil {
		return err
	}
	probe, err := probeV1Signature(ctx, sqlDB)
	if err != nil {
		return err
	}
	return evaluateV1Signature(probe)
}

// readGooseVersionRows 返回版本表是否存在及其全部版本行。
func readGooseVersionRows(ctx context.Context, sqlDB *sql.DB) (bool, []gooseVersionRow, error) {
	var exists bool
	if err := sqlDB.QueryRowContext(ctx, gooseVersionTableExistsSQL).Scan(&exists); err != nil {
		return false, nil, fmt.Errorf("migrate: 探测 %s 是否存在: %w", GooseVersionTable, err)
	}
	if !exists {
		return false, nil, nil
	}
	rows, err := sqlDB.QueryContext(ctx, readGooseVersionRowsSQL)
	if err != nil {
		return true, nil, fmt.Errorf("migrate: 读取 %s: %w", GooseVersionTable, err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]gooseVersionRow, 0, v1ExpectedGooseRows)
	for rows.Next() {
		var row gooseVersionRow
		if err := rows.Scan(&row.Version, &row.Applied); err != nil {
			return true, nil, fmt.Errorf("migrate: 扫描 %s: %w", GooseVersionTable, err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return true, nil, fmt.Errorf("migrate: 遍历 %s: %w", GooseVersionTable, err)
	}
	return true, out, nil
}

// probeV1Signature 读取 v1 结构签名事实（SQL 见 v1SignatureProbeSQL）。
func probeV1Signature(ctx context.Context, sqlDB *sql.DB) (v1SignatureProbe, error) {
	var probe v1SignatureProbe
	if err := sqlDB.QueryRowContext(ctx, v1SignatureProbeSQL).Scan(
		&probe.ContestCalendarExists,
		&probe.UsersStudentIDExists,
		&probe.UsersStudentID10Absent,
		&probe.ClassesTermAbsent,
		&probe.SubmitLogsProblemNameExists,
		&probe.SubmitLogsProblemAbsent,
		&probe.SolvedFirstAcTimeExists,
		&probe.SolvedFirstAcAtAbsent,
		&probe.SystemConfigsIDAbsent,
	); err != nil {
		return v1SignatureProbe{}, fmt.Errorf("migrate: 读取 v1 结构签名: %w", err)
	}
	return probe, nil
}

// evaluateGooseVersionRows 是版本断言的纯函数（单测覆盖正反例）：
//   - 总行数恰 2；首行为 (0,true) 哨兵；
//   - applied 且 version_id>0 恰 1 行，且等于 version=1；
//   - max(version_id)=1（旧库 1..11 在此拒绝，早于签名探测）；
//   - 无未应用行。
func evaluateGooseVersionRows(rows []gooseVersionRow) error {
	appliedNonZero := make([]int64, 0, len(rows))
	hasAppliedZero := false
	unapplied := 0
	maxVersion := int64(-1)
	for _, row := range rows {
		if row.Version > maxVersion {
			maxVersion = row.Version
		}
		if !row.Applied {
			unapplied++
			continue
		}
		if row.Version == 0 {
			hasAppliedZero = true
			continue
		}
		appliedNonZero = append(appliedNonZero, row.Version)
	}

	if maxVersion > V1BaselineVersion {
		return fmt.Errorf(
			"数据库 schema 版本不符：%s 出现 max(version_id)=%d（版本行 %s），期望 v1 基线 max(version_id)=1。"+
				"旧库（已应用 1..11）的 version=1 与 v1 基线同号，goose 会静默跳过，禁止原地迁移。%s",
			GooseVersionTable, maxVersion, formatGooseVersionRows(rows), publishMigrateHint,
		)
	}
	if !hasAppliedZero || len(appliedNonZero) != 1 || appliedNonZero[0] != V1BaselineVersion {
		return fmt.Errorf(
			"数据库 schema 未迁移到 v1 基线：%s 版本行 %s，期望恰为 [(0,true) (1,true)]（0 是 goose 哨兵行，不计入迁移数）。%s",
			GooseVersionTable, formatGooseVersionRows(rows), publishMigrateHint,
		)
	}
	if unapplied > 0 {
		return fmt.Errorf(
			"数据库版本状态不明：%s 存在 %d 行未应用（is_applied=false）版本记录，版本行 %s。%s",
			GooseVersionTable, unapplied, formatGooseVersionRows(rows), publishMigrateHint,
		)
	}
	if len(rows) != v1ExpectedGooseRows {
		return fmt.Errorf(
			"数据库版本记录不干净：%s 共 %d 行（%s），期望恰 2 行 [(0,true) (1,true)]。%s",
			GooseVersionTable, len(rows), formatGooseVersionRows(rows), publishMigrateHint,
		)
	}
	return nil
}

// evaluateV1Signature 是 v1 结构签名的纯函数（单测覆盖正反例）。
// 任一条不成立都说明「版本号碰巧对上但结构是旧库/脏库」，必须拒绝。
func evaluateV1Signature(probe v1SignatureProbe) error {
	problems := make([]string, 0, 6)
	if !probe.ContestCalendarExists {
		problems = append(problems, "缺少 contest_calendar 表（v1 唯一新增表）")
	}
	if !probe.UsersStudentIDExists || !probe.UsersStudentID10Absent {
		problems = append(problems, "users 学号列不是 v1 形状（需 student_id 存在且 student_id_10 已删除）")
	}
	if !probe.ClassesTermAbsent {
		problems = append(problems, "classes 仍含 term 列（v1 已删除学期维度）")
	}
	if !probe.SubmitLogsProblemNameExists || !probe.SubmitLogsProblemAbsent {
		problems = append(problems, "submit_logs 仍用旧列 problem（v1 已改名 problem_name）")
	}
	if !probe.SolvedFirstAcTimeExists || !probe.SolvedFirstAcAtAbsent {
		problems = append(problems, "user_solved_problems 仍用旧列 first_ac_at（v1 已改名 first_ac_time）")
	}
	if !probe.SystemConfigsIDAbsent {
		problems = append(problems, "system_configs 仍有 id 列（v1 以 key 为 PK）")
	}
	if len(problems) > 0 {
		return fmt.Errorf("数据库结构与 v1 基线不符：%s。%s", strings.Join(problems, "；"), publishMigrateHint)
	}
	return nil
}

// listPublicTables 返回 public schema 的基表名（不含参数过滤，调用方自行排除版本表）。
func listPublicTables(ctx context.Context, sqlDB *sql.DB) ([]string, error) {
	rows, err := sqlDB.QueryContext(ctx, listPublicTablesSQL)
	if err != nil {
		return nil, fmt.Errorf("migrate: 列出 public schema 表: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]string, 0, 8)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("migrate: 扫描 public schema 表名: %w", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: 遍历 public schema 表名: %w", err)
	}
	return out, nil
}
