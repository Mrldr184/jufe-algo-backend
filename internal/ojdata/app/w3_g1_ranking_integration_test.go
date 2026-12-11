package app_test

// G1（M3）—— rankings 的 SQL 并列 tiebreak（user_id ASC）必须真正执行。
//
// 缺口根因：两条 keyset 用例走 fakeRankingRepo，SQL 的 ORDER BY 被改也不红。
// 本用例在真实 PostgreSQL 上造 3 个同分用户，用 LIMIT 1 连翻 3 页，断言
// 「拼接结果 == 全量顺序」且不重不漏；若 user_id ASC 被删，并列页序会漂移/重复。

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/test/testutil"
)

// openRankingFixture builds a migrated DB with three same-score students.
func openRankingFixture(t *testing.T) (*pgxpool.Pool, *app.RankingService) {
	t.Helper()
	testutil.RequirePostgres(t, "rankings tiebreak SQL")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	database, err := db.New(ctx, db.Config{URL: dsn}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("db facade: %v", err)
	}
	t.Cleanup(database.Close)
	return pool, app.NewRankingService(repo.New(pool), database, ids.New(clock.System{}), clock.System{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// TestG1RankingTiebreakIsStableAcrossPages 覆盖并列用户在 LIMIT 1 逐页翻页下
// 顺序稳定且不重不漏（真实 SQL 的 user_id ASC 生效）。
func TestG1RankingTiebreakIsStableAcrossPages(t *testing.T) {
	pool, service := openRankingFixture(t)
	ctx := context.Background()

	// 三个同分学生：各 3 道非力扣 AC → score 都是 3。
	userIDs := []string{
		"0192f0c4-7a3b-7c4d-8e9f-00000000b001",
		"0192f0c4-7a3b-7c4d-8e9f-00000000b002",
		"0192f0c4-7a3b-7c4d-8e9f-00000000b003",
	}
	for i, userID := range userIDs {
		if _, err := pool.Exec(ctx, `
			INSERT INTO iam.users (id, username, name, role, status, password_hash)
			VALUES ($1, $2, $3, 'STUDENT', 'ACTIVE', 'x')`,
			userID, "rank_"+string(rune('a'+i)), "Ranker"); err != nil {
			t.Fatalf("insert user %d: %v", i, err)
		}
		for solved := 0; solved < 3; solved++ {
			// 已解决题数现在只能来自 AC 流水（00005 删除了 solved_problems）。
			if _, err := pool.Exec(ctx, `
				INSERT INTO ojdata.submissions
					(id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
				VALUES ($1, $2, 'CODEFORCES', $3, $4, 'AC', now())`,
				uuid.New(), userID, "g1-"+string(rune('a'+i))+"-"+string(rune('a'+solved)),
				"P"+string(rune('A'+solved))); err != nil {
				t.Fatalf("insert AC submission %d/%d: %v", i, solved, err)
			}
		}
	}

	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("RefreshAll: %v", err)
	}

	// 服务端并列顺序以 SQL 的 u.id ASC 为准；这里用数据库自身排序取期望值。
	rows, err := pool.Query(ctx, `
		SELECT id::text FROM iam.users
		WHERE deleted_at IS NULL AND status='ACTIVE' AND role <> 'TEACHER' AND is_test = false
		ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("query expected order: %v", err)
	}
	defer rows.Close()
	var wantOrder []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		wantOrder = append(wantOrder, id)
	}
	if len(wantOrder) != len(userIDs) {
		t.Fatalf("eligible users = %d, want %d", len(wantOrder), len(userIDs))
	}

	var collected []app.RankingRow
	after := 0
	for page := 0; page < len(userIDs)+2; page++ {
		result, err := service.Get(ctx, app.Principal{UserID: userIDs[0], Role: "STUDENT"},
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 1, After: after})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(result.Items) == 0 {
			break
		}
		collected = append(collected, result.Items...)
		after = result.Items[len(result.Items)-1].Rank
	}
	if len(collected) != len(wantOrder) {
		t.Fatalf("collected %d rows across pages, want %d（不重不漏）", len(collected), len(wantOrder))
	}
	for i, id := range wantOrder {
		if collected[i].UserID != id {
			t.Fatalf("第 %d 行 user = %s, want %s（并列必须按 user_id ASC 稳定排序；"+
				"若顺序漂移说明 SQL 的 tiebreak 被删）", i, collected[i].UserID, id)
		}
		if collected[i].Rank != i+1 {
			t.Fatalf("第 %d 行 rank = %d, want %d", i, collected[i].Rank, i+1)
		}
	}
}
