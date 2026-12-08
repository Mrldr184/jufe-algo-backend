//go:build integration

package e2e_test

// W4-13 e2e 夹具：一次性库 + 迁移 + 两条链路共用的账号/班级 + SQL 事实写入。
//
// 迁移必须用真实二进制而不是直接灌 00001_init.sql：serve 启动会执行
// migrate.CheckV1Schema（goose_db_version 恰 2 行 + v1 结构签名），只有正式迁移路径
// 才能让组合根通过校验——这也顺带证明了「发布时一次性迁移」的链路可用。
//
// 账号全部 ACTIVE + password_changed_at 非空：后者是强制改密网关的判据
// （password_changed_at IS NULL 的账号访问私有接口会被 403 挡住），夹具必须绕开它，
// 否则除了 seed 管理员以外的账号都无法在 e2e 里使用。

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/test/testutil"
)

// 夹具口令：只用于一次性测试库里的账号（ADR-017 要求 ≥10 位；Argon2id 与生产一致）。
const w4Password = "w4-e2e-Passw0rd-2026" //gitleaks:allow 测试夹具，非真实凭据

// ---------------------------------------------------------------------------
// 夹具：用户 / 班级 / 成员（两条链路共用；OJ 事实由各链路按需再写）
// ---------------------------------------------------------------------------

// w4Fixture 是固定夹具的 id 集合。名字前缀 w4_ 便于在失败日志里辨认。
type w4Fixture struct {
	teacher    string
	admin      string
	assistant  string
	studentOne string
	studentTwo string
	leader     string
	applicant  string

	classAdmin    string
	classElective string
}

// newW4Database 建一次性库并执行正式迁移（goose + River + v1 结构校验）。
//
// 迁移必须用真实二进制而不是直接灌 00001_init.sql：serve 启动会执行
// migrate.CheckV1Schema（goose_db_version 恰 2 行 + v1 结构签名），只有正式迁移路径
// 才能让组合根通过校验——这也顺带证明了「发布时一次性迁移」的链路可用。
func newW4Database(t *testing.T) (string, *pgx.Conn) {
	t.Helper()
	dsn := testutil.NewTestDatabase(t) // 无 DSN 时在此 skip（04 §9）
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	testutil.MigrateDatabase(t, bin, root, dsn)
	return dsn, testutil.Connect(t, dsn)
}

// seedW4Base 写入两条链路共用的账号与班级（08 §0.1 角色：教师/管理员/助教/学生）。
//
// 账号全部 ACTIVE + password_changed_at 非空：后者是强制改密网关的判据
// （password_changed_at IS NULL 的账号访问私有接口会被 403 挡住），夹具必须绕开它，
// 否则除了 seed 管理员以外的账号都无法在 e2e 里使用。
func seedW4Base(t *testing.T, conn *pgx.Conn) w4Fixture {
	t.Helper()
	hash, err := iamapp.Argon2idHasher{}.Hash(w4Password)
	if err != nil {
		t.Fatalf("hash fixture password: %v", err)
	}

	fx := w4Fixture{
		teacher: newW4UUID(t), admin: newW4UUID(t), assistant: newW4UUID(t),
		studentOne: newW4UUID(t), studentTwo: newW4UUID(t),
		leader: newW4UUID(t), applicant: newW4UUID(t),
		classAdmin: newW4UUID(t), classElective: newW4UUID(t),
	}

	users := []struct {
		id       string
		username string
		name     string
		role     string
	}{
		{fx.teacher, "w4_teacher", "W4 教师", "TEACHER"},
		{fx.admin, "w4_admin", "W4 管理员", "ADMIN"},
		{fx.assistant, "w4_assistant", "W4 助教", "ASSISTANT"},
		{fx.studentOne, "w4_student_one", "W4 学生甲", "STUDENT"},
		{fx.studentTwo, "w4_student_two", "W4 学生乙", "STUDENT"},
		{fx.leader, "w4_leader", "W4 组长", "STUDENT"},
		{fx.applicant, "w4_applicant", "W4 申请人", "STUDENT"},
	}
	for _, user := range users {
		w4Exec(t, conn, `
			INSERT INTO iam.users (id, username, name, role, status, password_hash, password_changed_at)
			VALUES ($1::uuid, $2, $3, $4, 'ACTIVE', $5, now())`,
			user.id, user.username, user.name, user.role, hash)
	}

	// 一个行政班（任务对象，成员=学生甲乙）+ 一个选班（助教范围判据）。
	// 助教「本人选班班」= 助教 memberships.elective_class_id 指向的班级；学生甲乙也在这个
	// 选班里，所以助教可以对他们做人工确认（08 §0.1 task.manual_check）。
	w4Exec(t, conn, `INSERT INTO org.classes (id, type, name, status) VALUES ($1::uuid, 'ADMIN', $2, 'ACTIVE')`,
		fx.classAdmin, "W4-E2E-软工2401")
	w4Exec(t, conn, `INSERT INTO org.classes (id, type, name, status) VALUES ($1::uuid, 'ELECTIVE', $2, 'ACTIVE')`,
		fx.classElective, "W4-E2E-算法选班")

	w4Exec(t, conn, `INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`,
		fx.studentOne, fx.classAdmin, fx.classElective)
	w4Exec(t, conn, `INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`,
		fx.studentTwo, fx.classAdmin, fx.classElective)
	w4Exec(t, conn, `INSERT INTO org.memberships (user_id, admin_class_id, elective_class_id) VALUES ($1::uuid, NULL, $2::uuid)`,
		fx.assistant, fx.classElective)

	return fx
}

// newW4UUID 生成 UUIDv7（与生产主键形态一致；DB 不校验版本，但保持真实）。
func newW4UUID(t *testing.T) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatalf("uuid v7: %v", err)
	}
	return id.String()
}

// ---------------------------------------------------------------------------
// SQL 夹具与事实查询
// ---------------------------------------------------------------------------

func w4Exec(t *testing.T, conn *pgx.Conn, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := conn.Exec(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// w4DBCount 读取 count(*)（DB 事实，而不是接口自证）。
func w4DBCount(t *testing.T, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var value int64
	if err := conn.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return int(value)
}

// w4CareerACFromDB 按 08 §1 career_ac 口径直接读事实表（用于交叉验证排行榜分数）：
// 非力扣 solved 行数 + GREATEST(力扣 platform_stats.total_ac, 力扣 solved 行数)。
func w4CareerACFromDB(t *testing.T, conn *pgx.Conn, userID string) int {
	t.Helper()
	return w4DBCount(t, conn, `
		SELECT
		    (SELECT count(*) FROM ojdata.solved_problems WHERE user_id = $1::uuid AND platform <> 'LEETCODE')
		  + GREATEST(
		      COALESCE((SELECT max(total_ac) FROM ojdata.platform_stats
		                WHERE user_id = $1::uuid AND platform = 'LEETCODE'), 0),
		      (SELECT count(*) FROM ojdata.solved_problems
		       WHERE user_id = $1::uuid AND platform = 'LEETCODE')
		    )`, userID)
}

func w4InsertSolved(t *testing.T, conn *pgx.Conn, userID, platform, key string, firstAC time.Time) {
	t.Helper()
	w4Exec(t, conn, `
		INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
		VALUES ($1::uuid, $2, $3, '', $4)
		ON CONFLICT (user_id, platform, problem_key) DO NOTHING`,
		userID, platform, key, firstAC.UTC())
}

func w4InsertSubmission(t *testing.T, conn *pgx.Conn, userID, platform, externalID, key, verdict string, at time.Time) {
	t.Helper()
	w4Exec(t, conn, `
		INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)`,
		newW4UUID(t), userID, platform, externalID, key, verdict, at.UTC())
}

func w4InsertPlatformStat(t *testing.T, conn *pgx.Conn, userID, platform string, totalAC int) {
	t.Helper()
	w4Exec(t, conn, `
		INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits)
		VALUES ($1::uuid, $2, $3, 0, 0)
		ON CONFLICT (user_id, platform) DO UPDATE SET total_ac = EXCLUDED.total_ac`,
		userID, platform, totalAC)
}

// w4WeekStart 返回 Asia/Shanghai 本周一 00:00 的时刻（08 §1 week_ac 窗口左端）。
func w4WeekStart(now time.Time) time.Time {
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	local := now.In(shanghai)
	weekday := int(local.Weekday())
	if weekday == 0 {
		weekday = 7 // 周日属于上一周
	}
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, shanghai).
		AddDate(0, 0, -(weekday - 1))
}

// w4RecentThisWeek 取一个「刚才」但仍在上海本周窗口内的提交时间；
// 仅在周一 00:00 后几秒内才可能落到窗口外，调用方据此推导期望值。
func w4RecentThisWeek(now time.Time) time.Time {
	candidate := now.Add(-5 * time.Second)
	if !candidate.After(w4WeekStart(now)) {
		candidate = w4WeekStart(now).Add(time.Second)
	}
	return candidate.UTC().Truncate(time.Second)
}
