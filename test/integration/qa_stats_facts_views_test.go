//go:build integration

package integration_test

// 独立验证（t5）：ADR-029 / 08 §1 的「只存事实、派生全用视图」口径。
//
// 覆盖 plan §9 的 L3 用例（真 PG）：
//   - 洛谷只有插件流水（没有快照）→ v_platform_totals 三数齐全；
//   - 力扣只有官方快照（没有流水）→ 三数齐全且满足 solved <= ac_submits <= submits；
//   - 快照写 0 不回退（视图对每个 (user, platform) 取 max）；
//   - 重复页 / 重放幂等；同题多次 AC 只算 1 题；
//   - v_solved_problems 的 first_ac_at = 最早 AC（不是「先入库的那次」）；
//   - 解绑清掉事实后视图无行（没有需要一起清的汇总副本）。
//
// 这里直接读两个视图，不经过 Go 读侧：口径的唯一真相是 SQL。
// 本机没有 PostgreSQL 时整包 skip（TestMain 需要 JUFE_TEST_POSTGRES_DSN）。

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jufe-algo/test/testutil"
)

// statsFactsConn returns a freshly migrated database (facts tables + the two views).
func statsFactsConn(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.MigrateDatabase(t, testutil.Binary(t), testutil.ModuleRoot(t), dsn)
	return testutil.Connect(t, dsn)
}

type totalsRow struct {
	solved    int64
	acSubmits int64
	submits   int64
}

// platformTotals reads one view row; ok=false means the view has no row at all.
func platformTotals(t *testing.T, conn *pgx.Conn, userID, platform string) (totalsRow, bool) {
	t.Helper()
	var row totalsRow
	err := conn.QueryRow(context.Background(), `
		SELECT solved, ac_submits, submits FROM ojdata.v_platform_totals
		WHERE user_id = $1::uuid AND platform = $2`, userID, platform).
		Scan(&row.solved, &row.acSubmits, &row.submits)
	if err != nil {
		if err == pgx.ErrNoRows {
			return totalsRow{}, false
		}
		t.Fatalf("read v_platform_totals(%s): %v", platform, err)
	}
	return row, true
}

// insertSubmission writes one fact row exactly like the ingest path does.
func insertSubmission(t *testing.T, conn *pgx.Conn, userID, platform, externalID, problemKey, verdict string, at time.Time) {
	t.Helper()
	_, err := conn.Exec(context.Background(), `
		INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3, $4, $4, $5, $6)
		ON CONFLICT (user_id, platform, external_submit_id) DO NOTHING`,
		userID, platform, externalID, problemKey, verdict, at)
	if err != nil {
		t.Fatalf("insert submission %s/%s: %v", platform, externalID, err)
	}
}

// insertSnapshot writes one official aggregate observation through the same upsert as
// the ingest path: different observed_at appends a new row; the same observed_at can
// only raise each column (per-column GREATEST), never regress the snapshot.
func insertSnapshot(t *testing.T, conn *pgx.Conn, userID, platform string, at time.Time, totalAC, acSubmits, totalSubmits int64) {
	t.Helper()
	_, err := conn.Exec(context.Background(), `
		INSERT INTO ojdata.platform_snapshots
			(user_id, platform, observed_at, total_ac, ac_submits, total_submits)
		VALUES ($1::uuid, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id, platform, observed_at) DO UPDATE SET
			total_ac = GREATEST(platform_snapshots.total_ac, EXCLUDED.total_ac),
			ac_submits = GREATEST(platform_snapshots.ac_submits, EXCLUDED.ac_submits),
			total_submits = GREATEST(platform_snapshots.total_submits, EXCLUDED.total_submits)`,
		userID, platform, at, totalAC, acSubmits, totalSubmits)
	if err != nil {
		t.Fatalf("insert snapshot %s: %v", platform, err)
	}
}

// newFactsUser mints a fresh user id per test: ojdata.submissions has no
// cross-schema FK (ADR-019), so facts can be written without an iam.users row.
func newFactsUser(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	var id string
	if err := conn.QueryRow(context.Background(), "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		t.Fatalf("mint user id: %v", err)
	}
	return id
}

func assertOrdered(t *testing.T, label string, row totalsRow) {
	t.Helper()
	if row.solved > row.acSubmits || row.acSubmits > row.submits {
		t.Fatalf("%s 三数倒挂：solved=%d ac_submits=%d submits=%d（08 §3.3）",
			label, row.solved, row.acSubmits, row.submits)
	}
}

// TestStatsFactsOnlySchema proves the migration produced the fact-only shape: the
// two read views exist and the three derived tables are gone (nothing to refresh).
func TestStatsFactsOnlySchema(t *testing.T) {
	conn := statsFactsConn(t)
	ctx := context.Background()
	for _, view := range []string{"v_platform_totals", "v_solved_problems"} {
		var count int
		if err := conn.QueryRow(ctx,
			"SELECT count(*) FROM pg_views WHERE schemaname='ojdata' AND viewname=$1", view).Scan(&count); err != nil {
			t.Fatalf("probe view %s: %v", view, err)
		}
		if count != 1 {
			t.Fatalf("ojdata.%s missing: 读模型必须由视图现算（ADR-029）", view)
		}
	}
	for _, table := range []string{"platform_stats", "solved_problems", "platform_daily_stats"} {
		var count int
		if err := conn.QueryRow(ctx,
			"SELECT count(*) FROM pg_tables WHERE schemaname='ojdata' AND tablename=$1", table).Scan(&count); err != nil {
			t.Fatalf("probe table %s: %v", table, err)
		}
		if count != 0 {
			t.Fatalf("ojdata.%s still exists: 派生表必须删除（ADR-029）", table)
		}
	}
}

// TestStatsFactsOnlyLuoguFlowOnly covers 「洛谷只有流水 → 三数齐全」: the plugin
// path writes submissions only, and the view has to produce all three numbers
// without any aggregate row.
func TestStatsFactsOnlyLuoguFlowOnly(t *testing.T) {
	conn := statsFactsConn(t)
	userID := newFactsUser(t, conn)
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	insertSubmission(t, conn, userID, "LUOGU", "lg-1", "P1001", "AC", base)
	insertSubmission(t, conn, userID, "LUOGU", "lg-2", "P1002", "AC", base.Add(time.Minute))
	insertSubmission(t, conn, userID, "LUOGU", "lg-3", "P1002", "WRONG_ANSWER", base.Add(2*time.Minute))
	insertSubmission(t, conn, userID, "LUOGU", "lg-4", "P1001", "AC", base.Add(3*time.Minute)) // 同题重 AC

	row, ok := platformTotals(t, conn, userID, "LUOGU")
	if !ok {
		t.Fatalf("v_platform_totals has no LUOGU row: 插件平台只有流水，视图必须给三数")
	}
	// 手算：4 条流水，AC 行 3 条（lg-1/lg-2/lg-4），distinct AC 题 P1001/P1002 = 2。
	if row.solved != 2 || row.acSubmits != 3 || row.submits != 4 {
		t.Fatalf("LUOGU 三数 = %d/%d/%d，want 2/3/4（distinct AC 题/AC 行/全部行）",
			row.solved, row.acSubmits, row.submits)
	}
	assertOrdered(t, "LUOGU", row)

	// 解绑时按 (user, platform) 清事实：没有汇总副本需要一起清，视图自然无行。
	if _, err := conn.Exec(context.Background(),
		"DELETE FROM ojdata.submissions WHERE user_id = $1::uuid AND platform = 'LUOGU'", userID); err != nil {
		t.Fatalf("delete LUOGU facts: %v", err)
	}
	if _, ok := platformTotals(t, conn, userID, "LUOGU"); ok {
		t.Fatalf("解绑清事实后 v_platform_totals 仍有 LUOGU 行")
	}
}

// TestStatsFactsOnlyLeetcodeSnapshotOnly covers 「力扣只有快照 → 三数齐全且有序」:
// the aggregate columns must be clamped so an inconsistent upstream payload can
// never produce 「已解决 > 提交」.
func TestStatsFactsOnlyLeetcodeSnapshotOnly(t *testing.T) {
	conn := statsFactsConn(t)
	userID := newFactsUser(t, conn)
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// 官方返回 acTotal=12 / acSubmissions=12 / totalSubmissions=30。
	insertSnapshot(t, conn, userID, "LEETCODE", base, 12, 12, 30)
	row, ok := platformTotals(t, conn, userID, "LEETCODE")
	if !ok {
		t.Fatalf("v_platform_totals has no LEETCODE row: 快照平台只有快照，视图必须给三数")
	}
	if row.solved != 12 || row.acSubmits != 12 || row.submits != 30 {
		t.Fatalf("LEETCODE 三数 = %d/%d/%d，want 12/12/30", row.solved, row.acSubmits, row.submits)
	}
	assertOrdered(t, "LEETCODE", row)

	// 上游抖动：total_ac=5 但 ac_submits=7、total_submits=3（三个数自相矛盾）。
	// 视图必须夹取成 5/7/7，而不是把 5/7/3 原样透出。
	jitterUser := newFactsUser(t, conn)
	insertSnapshot(t, conn, jitterUser, "LEETCODE", base, 5, 7, 3)
	jitter, _ := platformTotals(t, conn, jitterUser, "LEETCODE")
	if jitter.solved != 5 || jitter.acSubmits != 7 || jitter.submits != 7 {
		t.Fatalf("夹取后 = %d/%d/%d，want 5/7/7（greatest 夹取）",
			jitter.solved, jitter.acSubmits, jitter.submits)
	}
	assertOrdered(t, "LEETCODE jitter", jitter)

	// 快照是追加型：第二次观测只允许把 max 抬高，取每一列的最大值。
	insertSnapshot(t, conn, userID, "LEETCODE", base.Add(time.Hour), 13, 9, 40)
	raised, _ := platformTotals(t, conn, userID, "LEETCODE")
	if raised.solved != 13 || raised.acSubmits != 13 || raised.submits != 40 {
		t.Fatalf("追加快照后 = %d/%d/%d，want 13/13/40（逐列 max + 夹取）",
			raised.solved, raised.acSubmits, raised.submits)
	}
	assertOrdered(t, "LEETCODE raised", raised)
}

// TestStatsFactsOnlySnapshotZeroDoesNotRegress covers 「快照写 0 不回退」: a failed
// scrape that returns zeros appends a row, and the view must keep the max.
func TestStatsFactsOnlySnapshotZeroDoesNotRegress(t *testing.T) {
	conn := statsFactsConn(t)
	userID := newFactsUser(t, conn)
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	insertSnapshot(t, conn, userID, "LEETCODE", base, 12, 12, 30)
	// 降级 / 抖动：晚一点的观测全是 0，不能把展示值打回 0。
	insertSnapshot(t, conn, userID, "LEETCODE", base.Add(time.Hour), 0, 0, 0)

	row, ok := platformTotals(t, conn, userID, "LEETCODE")
	if !ok {
		t.Fatalf("v_platform_totals has no LEETCODE row")
	}
	if row.solved != 12 || row.acSubmits != 12 || row.submits != 30 {
		t.Fatalf("写 0 之后 = %d/%d/%d，want 12/12/30（快照取 max，降级不回退）",
			row.solved, row.acSubmits, row.submits)
	}
}

// TestStatsFactsOnlyReplayIsIdempotent covers 「重复页/重放幂等」 + 「同题多次 AC
// 只算 1 题」: the plugin may deliver the same page twice and a problem may be
// accepted more than once; neither may inflate any of the three numbers.
func TestStatsFactsOnlyReplayIsIdempotent(t *testing.T) {
	conn := statsFactsConn(t)
	userID := newFactsUser(t, conn)
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	page := []struct {
		externalID string
		problemKey string
		verdict    string
	}{
		{"q-1", "QOJ-1", "AC"},
		{"q-2", "QOJ-2", "AC"},
		{"q-3", "QOJ-1", "WRONG_ANSWER"},
	}
	writePage := func() {
		for i, item := range page {
			insertSubmission(t, conn, userID, "QOJ", item.externalID, item.problemKey, item.verdict,
				base.Add(time.Duration(i)*time.Minute))
		}
	}
	writePage() // 首报
	first, _ := platformTotals(t, conn, userID, "QOJ")
	writePage() // 同一页重复投递
	writePage() // 再重放一次

	var rows int64
	if err := conn.QueryRow(context.Background(),
		"SELECT count(*) FROM ojdata.submissions WHERE user_id = $1::uuid", userID).Scan(&rows); err != nil {
		t.Fatalf("count submissions: %v", err)
	}
	if rows != 3 {
		t.Fatalf("重放后 submissions 行数 = %d，want 3（(user,platform,external_id) 唯一）", rows)
	}
	row, _ := platformTotals(t, conn, userID, "QOJ")
	// 幂等的证据是「重放前后三数完全相同」，而不是靠期望值凑低。
	if row != first {
		t.Fatalf("重放改变了三数：首报 %+v -> 重放后 %+v（重复页必须幂等）", first, row)
	}
	// 手算：3 条流水，2 条 AC 行（q-1/q-2），distinct AC 题 QOJ-1/QOJ-2 = 2。
	if row.solved != 2 || row.acSubmits != 2 || row.submits != 3 {
		t.Fatalf("重放后三数 = %d/%d/%d，want 2/2/3（重复页不翻倍）",
			row.solved, row.acSubmits, row.submits)
	}

	// 同题多次 AC：再加两条 AC 行，solved 不动、ac_submits 增加。
	insertSubmission(t, conn, userID, "QOJ", "q-4", "QOJ-1", "AC", base.Add(4*time.Minute))
	insertSubmission(t, conn, userID, "QOJ", "q-5", "QOJ-1", "AC", base.Add(5*time.Minute))
	again, _ := platformTotals(t, conn, userID, "QOJ")
	// 手算：5 条流水，4 条 AC 行，distinct AC 题仍是 QOJ-1/QOJ-2 = 2。
	if again.solved != 2 || again.acSubmits != 4 || again.submits != 5 {
		t.Fatalf("同题多 AC 后 = %d/%d/%d，want 2/4/5（distinct 题不变、AC 行增加）",
			again.solved, again.acSubmits, again.submits)
	}
	assertOrdered(t, "QOJ", again)
}

// TestStatsFactsOnlySolvedViewTakesEarliestAC covers 「同题多次 AC 只算 1 题」的明细
// 侧：first_ac_at 是真「最早 AC 时间」，不是「先存进库的那次」。
func TestStatsFactsOnlySolvedViewTakesEarliestAC(t *testing.T) {
	conn := statsFactsConn(t)
	userID := newFactsUser(t, conn)
	early := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	late := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 先写入晚的那次 AC，再写入早的那次（乱序分页），视图必须取最早。
	insertSubmission(t, conn, userID, "CODEFORCES", "cf-late", "1845-A", "AC", late)
	insertSubmission(t, conn, userID, "CODEFORCES", "cf-early", "1845-A", "AC", early)
	insertSubmission(t, conn, userID, "CODEFORCES", "cf-wa", "1845-B", "WRONG_ANSWER", early)

	var rows, distinct int
	var firstAC time.Time
	if err := conn.QueryRow(context.Background(), `
		SELECT count(*), count(DISTINCT problem_key), min(first_ac_at)
		FROM ojdata.v_solved_problems WHERE user_id = $1::uuid`, userID).
		Scan(&rows, &distinct, &firstAC); err != nil {
		t.Fatalf("read v_solved_problems: %v", err)
	}
	if rows != 1 || distinct != 1 {
		t.Fatalf("v_solved_problems 行数 = %d（distinct %d），want 1/1（同题多次 AC 只算 1 题）", rows, distinct)
	}
	if !firstAC.Equal(early) {
		t.Fatalf("first_ac_at = %s，want %s（最早 AC，不是先入库的那次）", firstAC, early)
	}
}
