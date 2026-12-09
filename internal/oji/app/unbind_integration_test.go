//go:build integration

package app_test

// deleteOJAccount 集成测试（W3 / 08 §2.6-3）：
//   · 解绑在一个事务里先清 OJD 五类数据，再删绑定与 sync_states；
//   · 幂等：第二次解绑 404（ErrAccountNotFound）；
//   · 原子性：清理失败则绑定与 OJD 数据都保留。
//
// 说明：OJD 的 PlatformDataPurger 实现（internal/ojdata/internal/repo）受 Go internal
// 规则限制不能从 OJI 侧 import，因此这里用一个同名同 SQL 的测试实现（五条 DELETE 与
// ojdata/internal/repo/purger.go 逐条对应）；真实适配器由 OJD 自己的
// purger_integration_test.go 覆盖。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

type seqIDs struct{}

func (seqIDs) New() (uuid.UUID, error) { return uuid.NewV7() }

// sqlPurger mirrors ojdata/internal/repo/purger.go statement for statement.
type sqlPurger struct {
	pool *pgxpool.Pool
	fail bool
}

func (p sqlPurger) PurgePlatformData(ctx context.Context, userID, platform string) error {
	if p.fail {
		return errors.New("purge failed (test double)")
	}
	uid := uuid.MustParse(userID)
	statements := []string{
		"DELETE FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
		"DELETE FROM ojdata.solved_problems WHERE user_id = $1 AND platform = $2",
		"DELETE FROM ojdata.platform_stats WHERE user_id = $1 AND platform = $2",
		"DELETE FROM ojdata.platform_daily_stats WHERE user_id = $1 AND platform = $2",
		"DELETE FROM ojdata.contest_participations p USING ojdata.contests c" +
			" WHERE p.contest_id = c.id AND p.user_id = $1 AND c.platform = $2",
	}
	for _, statement := range statements {
		if _, err := p.pool.Exec(ctx, statement, uid, platform); err != nil {
			return err
		}
	}
	return nil
}

// integrationStack builds a scratch database (algo_test_*) with the baseline schema.
func integrationStack(t *testing.T) (*db.DB, *pgxpool.Pool) {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJI unbind")
	dsn := testutil.NewTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)
	raw, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql"))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := database.Pool().Exec(ctx, string(raw)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return database, database.Pool()
}

// seedBinding inserts one platform account + sync state + the five OJD datasets.
func seedBinding(t *testing.T, pool *pgxpool.Pool, userID, platform string) string {
	t.Helper()
	ctx := context.Background()
	accountID := uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at) VALUES ($1,$2,$3,'it-user',1,now())",
		accountID, uuid.MustParse(userID), platform); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO oj.sync_states (user_id, platform, mode, status) VALUES ($1,$2,'SERVER','IDLE')",
		uuid.MustParse(userID), platform); err != nil {
		t.Fatalf("insert sync state: %v", err)
	}
	seedOJD(t, pool, userID, platform)
	return accountID.String()
}

// seedOJD inserts the five OJD datasets the purge must delete.
func seedOJD(t *testing.T, pool *pgxpool.Pool, userID, platform string) {
	t.Helper()
	ctx := context.Background()
	uid := uuid.MustParse(userID)
	contestID := uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at) VALUES ($1,$2,$3,'IT',now(),now())",
		contestID, platform, "it-"+contestID.String()); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	statements := []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at) VALUES ($1,$2,$3,$4,'1-A','A','AC','Go',now())",
			[]any{uuid.New(), uid, platform, uuid.NewString()}},
		{"INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at) VALUES ($1,$2,'1-A','A',now())",
			[]any{uid, platform}},
		{"INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits) VALUES ($1,$2,1,1,1)",
			[]any{uid, platform}},
		{"INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits) VALUES ($1,$2,current_date,1)",
			[]any{uid, platform}},
		{"INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count) VALUES ($1,$2,1,1)",
			[]any{contestID, uid}},
	}
	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed ojdata: %v", err)
		}
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// TestIntegrationUnbindPurgesOJDAndBinding is the acceptance test for deleteOJAccount.
func TestIntegrationUnbindPurgesOJDAndBinding(t *testing.T) {
	database, pool := integrationStack(t)
	ctx := context.Background()
	userID := uuid.NewString()
	actor := authz.Principal{UserID: userID, Role: authz.RoleStudent}
	accountID := seedBinding(t, pool, userID, "CODEFORCES")

	accounts := repo.NewAccountRepo(func(context.Context) ojirepodb.DBTX { return pool })
	// The bind-time enqueue (W7-R59) is not exercised here: this test only unbinds.
	service := app.NewService(accounts, database, fixedClock{now: time.Now()}, seqIDs{},
		sqlPurger{pool: pool}, nil)
	if err := service.Unbind(ctx, actor, accountID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}

	uid := uuid.MustParse(userID)
	if n := count(t, pool, "SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1", uid); n != 0 {
		t.Fatalf("platform_accounts = %d, want 0", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM oj.sync_states WHERE user_id = $1", uid); n != 0 {
		t.Fatalf("sync_states = %d, want 0", n)
	}
	for _, table := range []string{"submissions", "solved_problems", "platform_stats", "platform_daily_stats"} {
		if n := count(t, pool, "SELECT count(*) FROM ojdata."+table+" WHERE user_id = $1", uid); n != 0 {
			t.Fatalf("ojdata.%s = %d, want 0 (five-class purge)", table, n)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM ojdata.contest_participations WHERE user_id = $1", uid); n != 0 {
		t.Fatalf("contest_participations = %d, want 0", n)
	}

	// Idempotent: the second call finds nothing and answers 404.
	if err := service.Unbind(ctx, actor, accountID); !errors.Is(err, app.ErrAccountNotFound) {
		t.Fatalf("second Unbind = %v, want ErrAccountNotFound", err)
	}
}

// TestIntegrationUnbindIsAtomicWhenPurgeFails proves nothing is half-deleted.
func TestIntegrationUnbindIsAtomicWhenPurgeFails(t *testing.T) {
	database, pool := integrationStack(t)
	ctx := context.Background()
	userID := uuid.NewString()
	actor := authz.Principal{UserID: userID, Role: authz.RoleStudent}
	accountID := seedBinding(t, pool, userID, "ATCODER")

	accounts := repo.NewAccountRepo(func(context.Context) ojirepodb.DBTX { return pool })
	service := app.NewService(accounts, database, fixedClock{now: time.Now()}, seqIDs{},
		sqlPurger{pool: pool, fail: true}, nil)
	if err := service.Unbind(ctx, actor, accountID); err == nil {
		t.Fatal("Unbind must fail when the purge fails")
	}

	uid := uuid.MustParse(userID)
	if n := count(t, pool, "SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1", uid); n != 1 {
		t.Fatalf("platform_accounts = %d, want 1 (rollback)", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM oj.sync_states WHERE user_id = $1", uid); n != 1 {
		t.Fatalf("sync_states = %d, want 1 (rollback)", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM ojdata.submissions WHERE user_id = $1", uid); n != 1 {
		t.Fatalf("submissions = %d, want 1 (nothing purged)", n)
	}
}
