package app_test

// W3 第二批 —— matrix 不落库（真实 PostgreSQL 行数断言，08 `1）。
//
// 断言方式：调用 Matrix 前后统计 ojdata 全部业务表的行数，必须**逐表不变**；
// 同时矩阵结果非空（证明计算真的读了数据，而不是"空跑所以没写"）。
// 未设 JUFE_TEST_POSTGRES_DSN 时 skip（PR 档无 DB）。

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

// ojdataTableCounts returns row counts for the ojdata business tables.
func ojdataTableCounts(t *testing.T, pool *pgxpool.Pool) map[string]int64 {
	t.Helper()
	tables := []string{
		"ojdata.submissions", "ojdata.solved_problems", "ojdata.platform_stats",
		"ojdata.platform_daily_stats", "ojdata.contests", "ojdata.contest_calendar",
		"ojdata.ranking_snapshots", "ojdata.ranking_entries", "ojdata.achievement_unlocks",
	}
	out := map[string]int64{}
	for _, table := range tables {
		var n int64
		if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

// TestMatrixDoesNotPersist 覆盖「调用前后 DB 行数不变」。
func TestMatrixDoesNotPersist(t *testing.T) {
	testutil.RequirePostgres(t, "matrix 不落库")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	defer pool.Close()

	// 夹具：一场比赛 + 两条带 contest_id 的提交（不同用户/题目）。
	var contestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at)
		VALUES (gen_random_uuid(), 'CODEFORCES', '1900', 'Round 1900', now() - interval '2 hours', now() - interval '1 hour')
		RETURNING id::text`).Scan(&contestID); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	for i, problem := range []string{"1900A", "1900B"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at, contest_id)
			VALUES (gen_random_uuid(), gen_random_uuid(), 'CODEFORCES', $1, $2, 'AC', now(), '1900')`,
			"sub-"+problem, problem); err != nil {
			t.Fatalf("insert submission %d: %v", i, err)
		}
	}

	before := ojdataTableCounts(t, pool)

	service := app.NewContestService(repo.New(pool), repo.New(pool), clock.System{})
	matrix, err := service.Matrix(ctx, app.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Role: "STUDENT"}, contestID)
	if err != nil {
		t.Fatalf("Matrix: %v", err)
	}
	if len(matrix.Problems) == 0 {
		t.Fatalf("matrix has no problem columns; fixture/read path is broken (空跑不能证明不落库)")
	}
	if matrix.OfficialRankAvailable {
		t.Errorf("official_rank_available = true, want false（无官方名次不得伪造）")
	}

	after := ojdataTableCounts(t, pool)
	for table, want := range before {
		if after[table] != want {
			t.Errorf("%s rows %d -> %d after Matrix；matrix 计算不得落库", table, want, after[table])
		}
	}
}
