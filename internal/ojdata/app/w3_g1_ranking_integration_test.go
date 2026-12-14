package app_test

// G1（M3）—— rankings 的 SQL 并列 tiebreak（user_id ASC）必须真正执行。
//
// 缺口根因：两条 keyset 用例走 fakeRankingRepo，SQL 的 ORDER BY 被改也不红。
// 本用例在真实 PostgreSQL 上造 3 个同分用户，用 LIMIT 1 连翻 3 页，断言
// 「拼接结果 == 全量顺序」且不重不漏；若 user_id ASC 被删，并列页序会漂移/重复。

import (
	"context"
	"errors"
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
	"jufe-algo/internal/platform/problem"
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
	pinned := ""
	var cursor *app.RankingCursor
	for page := 0; page < len(userIDs)+2; page++ {
		result, err := service.Get(ctx, app.Principal{UserID: userIDs[0], Role: "STUDENT"},
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(result.Items) == 0 {
			break
		}
		if pinned == "" {
			pinned = result.SnapshotID
		} else if result.SnapshotID != pinned {
			t.Fatalf("第 %d 页读的是快照 %s，前几页是 %s（翻页必须钉住同一个快照）",
				page, result.SnapshotID, pinned)
		}
		collected = append(collected, result.Items...)
		cursor = &app.RankingCursor{SnapshotID: result.SnapshotID,
			AfterRank: result.Items[len(result.Items)-1].Rank}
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

// seedRankingStudent inserts one student plus n distinct AC problems (the solved
// count now comes from the submission stream, see 00005).
func seedRankingStudent(t *testing.T, pool *pgxpool.Pool, userID, username string, solved int) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO iam.users (id, username, name, role, status, password_hash)
		VALUES ($1, $2, 'Ranker', 'STUDENT', 'ACTIVE', 'x')`, userID, username); err != nil {
		t.Fatalf("insert user %s: %v", username, err)
	}
	for i := 0; i < solved; i++ {
		if _, err := pool.Exec(ctx, `
			INSERT INTO ojdata.submissions
				(id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
			VALUES ($1, $2, 'CODEFORCES', $3, $4, 'AC', now())`,
			uuid.New(), userID, username+"-"+string(rune('a'+i)), "P"+string(rune('A'+i))); err != nil {
			t.Fatalf("insert AC submission %s/%d: %v", username, i, err)
		}
	}
}

// TestG1RankingPaginationPinnedToSnapshot 覆盖「刷新出新快照后，旧游标仍读旧快照」。
//
// 跳项/重复的根因：每页都读最新快照，60s 刷新正好落在页边界上时，第 2 页会从新
// 快照的同一 rank 接着取，跨过边界的人要么重复、要么漏掉。游标钉住快照后，跨刷新的
// 翻页必须与原快照逐行一致，而首屏仍能看到新快照。
func TestG1RankingPaginationPinnedToSnapshot(t *testing.T) {
	pool, service := openRankingFixture(t)
	ctx := context.Background()
	principal := app.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-00000000c001", Role: "STUDENT"}

	// 四个分数互不相同的学生：u1 4 题 > u2 3 题 > u3 2 题 > u4 1 题。
	type student struct {
		id       string
		username string
		solved   int
	}
	students := []student{
		{"0192f0c4-7a3b-7c4d-8e9f-00000000c001", "pg_c1", 4},
		{"0192f0c4-7a3b-7c4d-8e9f-00000000c002", "pg_c2", 3},
		{"0192f0c4-7a3b-7c4d-8e9f-00000000c003", "pg_c3", 2},
		{"0192f0c4-7a3b-7c4d-8e9f-00000000c004", "pg_c4", 1},
	}
	for _, s := range students {
		seedRankingStudent(t, pool, s.id, s.username, s.solved)
	}
	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("RefreshAll: %v", err)
	}

	first, err := service.Get(ctx, principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Items) != 2 || first.Items[0].UserID != students[0].id || first.Items[1].UserID != students[1].id {
		t.Fatalf("first page = %v, want %s,%s", first.Items, students[0].id, students[1].id)
	}
	pinned := first.SnapshotID

	// u4 一口气刷 10 题：下一轮快照它会排到第一，原快照名次不变。
	if _, err := pool.Exec(ctx, `
		INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
		SELECT gen_random_uuid(), $1, 'CODEFORCES', 'pg_c4-extra-' || g, 'PX' || g, 'AC', now()
		FROM generate_series(1, 10) AS g`, students[3].id); err != nil {
		t.Fatalf("seed extra ACs: %v", err)
	}
	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("RefreshAll after change: %v", err)
	}

	second, err := service.Get(ctx, principal, app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
		Cursor: &app.RankingCursor{SnapshotID: pinned, AfterRank: first.Items[1].Rank}})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if second.SnapshotID != pinned {
		t.Fatalf("second page read snapshot %s, want %s（翻页必须钉住同一个快照）",
			second.SnapshotID, pinned)
	}
	if len(second.Items) != 2 || second.Items[0].UserID != students[2].id || second.Items[1].UserID != students[3].id {
		t.Fatalf("second page = %v, want %s,%s（不重不漏；重复说明边界漂移，漏掉说明跳项）",
			second.Items, students[2].id, students[3].id)
	}

	fresh, err := service.Get(ctx, principal, app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("fresh first page: %v", err)
	}
	if fresh.SnapshotID == pinned {
		t.Fatalf("首屏仍读旧快照 %s：刷新没有生效，本用例证明不了边界漂移", pinned)
	}
	if len(fresh.Items) == 0 || fresh.Items[0].UserID != students[3].id {
		t.Fatalf("新快照首行 = %v, want %s（u4 刷题后应排第一）", fresh.Items, students[3].id)
	}
}

// TestG1RankingStaleSnapshotCursorIsInvalid 覆盖「快照被清理后旧游标 400，而不是
// 悄悄改读最新快照」，并确认清空后首屏仍能同步重建（ADR-012 缓存丢失路径）。
func TestG1RankingStaleSnapshotCursorIsInvalid(t *testing.T) {
	pool, service := openRankingFixture(t)
	ctx := context.Background()
	principal := app.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-00000000d001", Role: "STUDENT"}

	seedRankingStudent(t, pool, "0192f0c4-7a3b-7c4d-8e9f-00000000d001", "pg_d1", 2)
	seedRankingStudent(t, pool, "0192f0c4-7a3b-7c4d-8e9f-00000000d002", "pg_d2", 1)
	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("RefreshAll: %v", err)
	}
	first, err := service.Get(ctx, principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 1})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	pinned := first.SnapshotID
	if _, err := pool.Exec(ctx, "DELETE FROM ojdata.ranking_snapshots WHERE id = $1", pinned); err != nil {
		t.Fatalf("drop snapshot: %v", err)
	}

	_, err = service.Get(ctx, principal, app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 1,
		Cursor: &app.RankingCursor{SnapshotID: pinned, AfterRank: 1}})
	var coded *problem.Error
	if !errors.As(err, &coded) || coded.Code != problem.InvalidArgument {
		t.Fatalf("stale snapshot cursor err = %v, want 400 INVALID_ARGUMENT", err)
	}

	rebuilt, err := service.Get(ctx, principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 1})
	if err != nil {
		t.Fatalf("rebuild after cleanup: %v", err)
	}
	if len(rebuilt.Items) != 1 || rebuilt.SnapshotID == pinned {
		t.Fatalf("首屏应在快照清空后同步重建，got snapshot %s items %v", rebuilt.SnapshotID, rebuilt.Items)
	}
}
