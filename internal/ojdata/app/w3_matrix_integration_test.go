package app_test

// W3 matrix aggregate reader — real PostgreSQL (L3).
//
// 断言：
//   - 站内聚合来自 ojdata.submissions（每题 AC 人数 + 每用户 AC 题数）；
//   - 展示字段来自 IAM/ORG Reader（OJD 不再 JOIN iam/org）；
//   - 缺失/软删用户的行消失；
//   - 读取前后 ojdata 全部业务表行数不变（不落库）；
//   - 未知比赛 -> ErrContestNotFound，空比赛返回空聚合。
//
// 未设 JUFE_TEST_POSTGRES_DSN 时 skip（PR 档无 DB）。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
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

func TestContestAggregateReaderIntegration(t *testing.T) {
	testutil.RequirePostgres(t, "contest aggregates")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	defer pool.Close()

	// 夹具：一场比赛 + 两条 AC + 一条 WA（三个用户，其中一个用户不在 IAM 投影里）。
	var contestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at)
		VALUES (gen_random_uuid(), 'CODEFORCES', '1900', 'Round 1900',
		        now() - interval '2 hours', now() - interval '1 hour')
		RETURNING id::text`).Scan(&contestID); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	submissions := []struct {
		user, submit, problem, verdict string
	}{
		{"0192f0c4-7a3b-7c4d-8e9f-000000000001", "s1", "1900-A", "AC"},
		{"0192f0c4-7a3b-7c4d-8e9f-000000000001", "s2", "1900-B", "AC"},
		{"0192f0c4-7a3b-7c4d-8e9f-000000000002", "s3", "1900-A", "AC"},
		{"0192f0c4-7a3b-7c4d-8e9f-000000000003", "s4", "1900-B", "AC"},
	}
	for _, submission := range submissions {
		if _, err := pool.Exec(ctx, `
			INSERT INTO ojdata.submissions
			    (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at, contest_id)
			VALUES (gen_random_uuid(), $1::uuid, 'CODEFORCES', $2, $3, $4, now(), '1900')`,
			submission.user, submission.submit, submission.problem, submission.verdict); err != nil {
			t.Fatalf("insert submission: %v", err)
		}
	}

	var emptyContestID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at)
		VALUES (gen_random_uuid(), 'ATCODER', 'abc999', 'Empty', now())
		RETURNING id::text`).Scan(&emptyContestID); err != nil {
		t.Fatalf("insert empty contest: %v", err)
	}

	before := ojdataTableCounts(t, pool)
	users := &fakeUserReader{users: []app.UserSummary{
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000001", Username: "alice", Name: "Alice"},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-000000000002", Username: "bob", Name: "Bob"},
	}}
	orgs := &fakeOrgReader{orgs: map[string]app.UserOrg{}}
	service := app.NewContestAggregateService(repo.New(pool), users, orgs)
	aggregates, err := service.GetContestAggregates(ctx, contestID)
	if err != nil {
		t.Fatalf("GetContestAggregates: %v", err)
	}
	if len(aggregates.Problems) != 2 {
		t.Fatalf("problems = %+v, want 2", aggregates.Problems)
	}
	if aggregates.Problems[0].ProblemKey != "1900-A" || aggregates.Problems[0].ACCount != 2 {
		t.Errorf("problem 1900-A = %+v, want 2 AC", aggregates.Problems[0])
	}
	if len(aggregates.Rows) != 2 {
		t.Fatalf("rows = %+v, want 2 (a user missing from the IAM projection disappears)", aggregates.Rows)
	}
	if aggregates.Rows[0].UserID != "0192f0c4-7a3b-7c4d-8e9f-000000000001" || aggregates.Rows[0].ACCount != 2 {
		t.Errorf("row 0 = %+v, want user 1 with 2 AC", aggregates.Rows[0])
	}
	if aggregates.Rows[0].Username != "alice" || aggregates.Rows[0].Name != "Alice" {
		t.Errorf("row 0 display = %+v", aggregates.Rows[0])
	}
	if aggregates.Rows[1].ACCount != 1 {
		t.Errorf("row 1 = %+v, want 1 AC", aggregates.Rows[1])
	}

	if _, err := service.GetContestAggregates(ctx, "0192f0c4-7a3b-7c4d-8e9f-0000000000ff"); !errors.Is(err, domain.ErrContestNotFound) {
		t.Fatalf("missing contest err = %v, want ErrContestNotFound", err)
	}

	empty, err := service.GetContestAggregates(ctx, emptyContestID)
	if err != nil {
		t.Fatalf("empty contest: %v", err)
	}
	if len(empty.Problems) != 0 || len(empty.Rows) != 0 {
		t.Fatalf("empty contest = %+v, want empty problems/rows", empty)
	}

	after := ojdataTableCounts(t, pool)
	for table, want := range before {
		// 空比赛夹具在读取前插入，所以它属于 before；读取本身不得改变任何行数。
		if after[table] != want {
			t.Errorf("%s rows %d -> %d after reads; the aggregate reader must not persist", table, want, after[table])
		}
	}
}
