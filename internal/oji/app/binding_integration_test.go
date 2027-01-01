//go:build integration

package app_test

// 绑定 / 换绑（《用户与登录》；《数据长什么样》）：真 PG 证明唯一性约束与真实行。
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每例自建 algo_test_* 库并 DROP。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

const (
	w3bUserA       = "0192f0c4-7a3b-7c4d-8e9f-0000000f0001"
	w3bUserB       = "0192f0c4-7a3b-7c4d-8e9f-0000000f0002"
	w3bUserC       = "0192f0c4-7a3b-7c4d-8e9f-0000000f0003"
	w3bTeacher     = "0192f0c4-7a3b-7c4d-8e9f-0000000f0004"
	w3bMissingAcct = "0192f0c4-7a3b-7c4d-8e9f-0000000dead0"
)

var (
	w3bT0 = time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	w3bT1 = w3bT0.Add(90 * time.Minute)
)

type w3bClock struct{ now time.Time }

func (c *w3bClock) Now() time.Time                  { return c.now }
func (c *w3bClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type w3bIDs struct{ seq atomic.Int64 }

func (g *w3bIDs) New() (uuid.UUID, error) {
	n := g.seq.Add(1)
	return uuid.Parse(fmt.Sprintf("0192f0c4-7a3b-7c4d-8e9f-%012x", n))
}

type w3bPurger struct {
	calls int
	seen  []string
}

func (p *w3bPurger) PurgePlatformData(_ context.Context, userID, platform string) (int64, error) {
	p.calls++
	p.seen = append(p.seen, userID+"/"+platform)
	return 0, nil
}

type w3bBindSync struct {
	mu    sync.Mutex
	calls int
}

func (b *w3bBindSync) EnqueueBind(_ context.Context, userID, platform string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return true, nil
}

func (b *w3bBindSync) countCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

type w3bEnv struct {
	ctx      context.Context
	database *db.DB
	pool     *pgxpool.Pool
	service  *app.Service
	clock    *w3bClock
	purger   *w3bPurger
	bindSync *w3bBindSync
}

func w3bOpen(t *testing.T) *w3bEnv {
	t.Helper()
	testutil.RequirePostgres(t, "OJI 绑定/换绑（真 PostgreSQL）")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(database.Close)
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX { return database.Querier(ctx) })
	clock, purger, bindSync := &w3bClock{now: w3bT0}, &w3bPurger{}, &w3bBindSync{}
	return &w3bEnv{
		ctx: ctx, database: database, pool: database.Pool(),
		service:  app.NewService(accounts, database, clock, &w3bIDs{}, purger, bindSync, nil, logger),
		clock:    clock,
		purger:   purger,
		bindSync: bindSync,
	}
}

// w3bReopenService wires another Service over the same scratch database with caller
// supplied ports (used by unbind/rebind integration suites).
func w3bReopenService(t *testing.T, env *w3bEnv, purger app.DataPurger,
	enqueuer app.BindSyncEnqueuer, writer app.AuditWriter) *app.Service {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(env.ctx, db.Config{URL: env.pool.Config().ConnConfig.ConnString()}, logger)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(database.Close)
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX { return database.Querier(ctx) })
	return app.NewService(accounts, database, env.clock, &w3bIDs{}, purger, enqueuer, writer, logger)
}

func w3bStudent(userID string) authz.Principal {
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}
}

func w3bCreate(t *testing.T, env *w3bEnv, actor authz.Principal, platform, username string) app.BindingView {
	t.Helper()
	view, err := env.service.Create(env.ctx, actor, platform, username)
	if err != nil {
		t.Fatalf("Create(%s, %q): %v", platform, username, err)
	}
	return view
}

func w3bSeedPluginAccount(t *testing.T, env *w3bEnv, userID, platform, username string) app.Account {
	t.Helper()
	id := uuid.New()
	w3bExec(t, env, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, $3, $4, 1, now())`, id, uuid.MustParse(userID), platform, username)
	w3bExec(t, env, `INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1, $2, 'PLUGIN', 'IDLE')`, uuid.MustParse(userID), platform)
	return app.Account{ID: id.String(), UserID: userID, Platform: platform, Username: username, BindingVersion: 1}
}

func w3bRebind(t *testing.T, env *w3bEnv, actor authz.Principal, id, username string) app.BindingView {
	t.Helper()
	view, err := env.service.Rebind(env.ctx, actor, id, username)
	if err != nil {
		t.Fatalf("Rebind(%s, %q): %v", id, username, err)
	}
	return view
}

func w3bWantProblem(t *testing.T, err error, wantStatus int, wantCode string) problem.Problem {
	t.Helper()
	if err == nil {
		t.Fatalf("期望 %d/%s 错误，实际成功", wantStatus, wantCode)
	}
	payload := problem.FromError(err)
	if payload.Status != wantStatus || payload.Code != wantCode {
		t.Fatalf("错误映射为 %d/%s（detail=%q，原始错误 %T: %v），want %d/%s",
			payload.Status, payload.Code, payload.Detail, err, err, wantStatus, wantCode)
	}
	return payload
}

func w3bWantUniqueViolation(t *testing.T, err error, wantIndex string) {
	t.Helper()
	if err == nil {
		t.Fatalf("重复行必须被唯一约束 %q 拒绝", wantIndex)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("期望 23505 unique_violation，实际 %T: %v", err, err)
	}
	if !strings.Contains(pgErr.Message, wantIndex) {
		t.Fatalf("唯一冲突消息 %q 未包含 %q", pgErr.Message, wantIndex)
	}
	if pgErr.ConstraintName != "" && pgErr.ConstraintName != wantIndex {
		t.Fatalf("违反的约束 = %q，want %q", pgErr.ConstraintName, wantIndex)
	}
}

func w3bAssertUniqueIndex(t *testing.T, env *w3bEnv, indexName string) {
	t.Helper()
	var unique bool
	err := env.pool.QueryRow(env.ctx, `
		SELECT i.indisunique FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'oj' AND c.relname = $1`, indexName).Scan(&unique)
	if err != nil {
		t.Fatalf("唯一索引 %q 不存在或不可读: %v", indexName, err)
	}
	if !unique {
		t.Fatalf("索引 %q 不是唯一索引", indexName)
	}
}

func w3bCount(t *testing.T, env *w3bEnv, query string, args ...any) int {
	t.Helper()
	var n int
	if err := env.pool.QueryRow(env.ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("计数查询失败（%s）: %v", query, err)
	}
	return n
}

func w3bCountAccount(t *testing.T, env *w3bEnv, userID, platform string) int {
	t.Helper()
	return w3bCount(t, env, `SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform)
}

func w3bCountState(t *testing.T, env *w3bEnv, userID, platform string) int {
	t.Helper()
	return w3bCount(t, env, `SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform)
}

func w3bCountUserAccounts(t *testing.T, env *w3bEnv, userID string) int {
	t.Helper()
	return w3bCount(t, env, `SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`, uuid.MustParse(userID))
}

func w3bCountUserStates(t *testing.T, env *w3bEnv, userID string) int {
	t.Helper()
	return w3bCount(t, env, `SELECT count(*) FROM oj.sync_states WHERE user_id = $1`, uuid.MustParse(userID))
}

func w3bExec(t *testing.T, env *w3bEnv, query string, args ...any) {
	t.Helper()
	if _, err := env.pool.Exec(env.ctx, query, args...); err != nil {
		t.Fatalf("执行 SQL 失败（%s）: %v", query, err)
	}
}

type w3bAccountRow struct {
	UserID   string
	Platform string
	Username string
	Version  int
	BoundAt  time.Time
}

func w3bLoadAccount(t *testing.T, env *w3bEnv, id string) w3bAccountRow {
	t.Helper()
	var row w3bAccountRow
	err := env.pool.QueryRow(env.ctx, `
		SELECT user_id::text, platform, username, binding_version, bound_at
		FROM oj.platform_accounts WHERE id = $1`, uuid.MustParse(id)).
		Scan(&row.UserID, &row.Platform, &row.Username, &row.Version, &row.BoundAt)
	if err != nil {
		t.Fatalf("读取绑定 %s 失败: %v", id, err)
	}
	return row
}

type w3bSyncRow struct {
	Mode       string
	Status     string
	Checkpoint string
	Pending    bool
}

func w3bLoadSync(t *testing.T, env *w3bEnv, userID, platform string) w3bSyncRow {
	t.Helper()
	var row w3bSyncRow
	err := env.pool.QueryRow(env.ctx, `
		SELECT mode, status, checkpoint, pending_full_sync
		FROM oj.sync_states WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform).Scan(&row.Mode, &row.Status, &row.Checkpoint, &row.Pending)
	if err != nil {
		t.Fatalf("读取同步状态（%s/%s）失败: %v", userID, platform, err)
	}
	return row
}

func TestBindingUserPlatformUnique(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)

	t.Run("create_and_db_constraint", func(t *testing.T) {
		first := w3bCreate(t, env, actor, "CODEFORCES", "b1_alpha")
		if first.Account.Platform != "CODEFORCES" || first.Account.Username != "b1_alpha" ||
			first.Account.BindingVersion != 1 || !first.Account.BoundAt.Equal(w3bT0) {
			t.Fatalf("首次绑定返回 = %+v, want CODEFORCES/b1_alpha/v1/boundAt T0", first.Account)
		}
		if got := w3bCountAccount(t, env, w3bUserA, "CODEFORCES"); got != 1 {
			t.Fatalf("(user, CODEFORCES) 绑定行数 = %d, want 1", got)
		}
		if got := w3bCountState(t, env, w3bUserA, "CODEFORCES"); got != 1 {
			t.Fatalf("(user, CODEFORCES) sync_states 行数 = %d, want 1", got)
		}
		w3bAssertUniqueIndex(t, env, "uq_platform_accounts_user_platform")
		_, err := env.pool.Exec(env.ctx, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1, $2, 'CODEFORCES', 'b1_other', 1, now())`, uuid.New(), uuid.MustParse(w3bUserA))
		w3bWantUniqueViolation(t, err, "uq_platform_accounts_user_platform")
	})

	t.Run("concurrent_create", func(t *testing.T) {
		type createResult struct {
			view app.BindingView
			err  error
		}
		results := make([]createResult, 2)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range results {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				results[idx].view, results[idx].err = env.service.Create(env.ctx, actor, "NOWCODER", "1001")
			}(i)
		}
		close(start)
		wg.Wait()
		successes := 0
		var winner app.BindingView
		for i := range results {
			if results[i].err == nil {
				successes++
				winner = results[i].view
				continue
			}
			w3bWantProblem(t, results[i].err, 409, problem.AlreadyExists)
		}
		if successes != 1 || winner.Account.Platform != "NOWCODER" || winner.Account.Username != "1001" {
			t.Fatalf("并发 Create successes=%d winner=%+v, want 1 NOWCODER/1001", successes, winner.Account)
		}
		if row := w3bLoadAccount(t, env, winner.Account.ID); row.Platform != "NOWCODER" || row.Username != "1001" || row.Version != 1 {
			t.Fatalf("库内行 = %+v, want NOWCODER/1001/v1", row)
		}
		if w3bCountAccount(t, env, w3bUserA, "NOWCODER") != 1 || w3bCountState(t, env, w3bUserA, "NOWCODER") != 1 {
			t.Fatal("并发后 (user, NOWCODER) 绑定/sync_states 行数必须各为 1")
		}
	})

	t.Run("sequential_duplicate", func(t *testing.T) {
		w3bCreate(t, env, actor, "LEETCODE", "seq_lc_1001")
		_, err := env.service.Create(env.ctx, actor, "LEETCODE", "seq_lc_1002")
		w3bWantProblem(t, err, 409, problem.AlreadyExists)
		if got := w3bCountAccount(t, env, w3bUserA, "LEETCODE"); got != 1 {
			t.Fatalf("重复 Create 后 (user, LEETCODE) 绑定行数 = %d, want 1", got)
		}
	})

	t.Run("no_partial_rows", func(t *testing.T) {
		if w3bCountUserAccounts(t, env, w3bUserA) != 3 || w3bCountUserStates(t, env, w3bUserA) != 3 {
			t.Fatalf("(user) 账号/同步态行数 = %d/%d, want 3/3",
				w3bCountUserAccounts(t, env, w3bUserA), w3bCountUserStates(t, env, w3bUserA))
		}
	})
}

func TestBindingPlatformUsernameUnique(t *testing.T) {
	env := w3bOpen(t)
	alice, bob := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	w3bCreate(t, env, alice, "CODEFORCES", "B2_Alice")

	_, err := env.service.Create(env.ctx, bob, "CODEFORCES", "b2_alice")
	if payload := w3bWantProblem(t, err, 409, problem.AlreadyExists); payload.Detail == "" {
		t.Fatal("409 必须带面向用户的 detail")
	}
	if w3bCountUserAccounts(t, env, w3bUserB) != 0 || w3bCountUserStates(t, env, w3bUserB) != 0 {
		t.Fatal("冲突后 bob 不得落库")
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE platform = 'CODEFORCES' AND lower(username) = 'b2_alice'`); got != 1 {
		t.Fatalf("(CODEFORCES, lower(b2_alice)) 绑定行数 = %d, want 1", got)
	}
	w3bAssertUniqueIndex(t, env, "uq_platform_accounts_platform_username")
	_, err = env.pool.Exec(env.ctx, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'CODEFORCES', 'B2_ALICE', 1, now())`, uuid.New(), uuid.MustParse(w3bUserC))
	w3bWantUniqueViolation(t, err, "uq_platform_accounts_platform_username")

	// 边界：唯一性按平台隔离，同名可以出现在另一个平台。
	w3bCreate(t, env, bob, "LEETCODE", "b2_alice")
	if got := w3bCountAccount(t, env, w3bUserB, "LEETCODE"); got != 1 {
		t.Fatalf("(bob, LEETCODE) 绑定行数 = %d, want 1", got)
	}
}

func TestBindingTeacherForbidden(t *testing.T) {
	env := w3bOpen(t)
	teacher := authz.Principal{UserID: w3bTeacher, Role: authz.RoleTeacher}
	for _, platform := range []string{"CODEFORCES", "LUOGU"} {
		_, err := env.service.Create(env.ctx, teacher, platform, "b3_teacher")
		if payload := w3bWantProblem(t, err, 403, problem.PermissionDenied); payload.Detail == "" {
			t.Fatalf("%s 教师绑定 403 必须带 detail", platform)
		}
	}
	if w3bCount(t, env, `SELECT count(*) FROM oj.platform_accounts`) != 0 ||
		w3bCount(t, env, `SELECT count(*) FROM oj.sync_states`) != 0 {
		t.Fatal("教师绑定被拒后必须零落库")
	}
	views, err := env.service.List(env.ctx, teacher)
	if err != nil || len(views) != 0 {
		t.Fatalf("教师 List = %d err=%v, want 0/nil", len(views), err)
	}
}

func TestBindingCrossUserIs404(t *testing.T) {
	env := w3bOpen(t)
	owner, other := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	created := w3bCreate(t, env, owner, "CODEFORCES", "b4_owner")
	accountID := created.Account.ID
	probes := []struct {
		name string
		call func(id string) error
	}{
		{name: "SyncState", call: func(id string) error {
			_, err := env.service.SyncState(env.ctx, other, id)
			return err
		}},
		{name: "Rebind", call: func(id string) error {
			_, err := env.service.Rebind(env.ctx, other, id, "b4_hijack")
			return err
		}},
		{name: "Unbind", call: func(id string) error { return env.service.Unbind(env.ctx, other, id) }},
	}
	for _, p := range probes {
		crossUser := w3bWantProblem(t, p.call(accountID), 404, problem.NotFound)
		missing := w3bWantProblem(t, p.call(w3bMissingAcct), 404, problem.NotFound)
		if crossUser.Detail != missing.Detail {
			t.Fatalf("%s 越权与不存在 detail 不同形：%q vs %q", p.name, crossUser.Detail, missing.Detail)
		}
	}
	if env.purger.calls != 0 {
		t.Fatalf("越权/不存在的解绑触发 purger %d 次，want 0", env.purger.calls)
	}
	if row := w3bLoadAccount(t, env, accountID); row.Username != "b4_owner" || row.Version != 1 {
		t.Fatalf("越权调用后 owner 绑定被改动: %+v", row)
	}
	if w3bCountState(t, env, w3bUserA, "CODEFORCES") != 1 || w3bCountUserAccounts(t, env, w3bUserB) != 0 {
		t.Fatal("越权调用不得改动 owner 同步态或其他用户绑定")
	}
}

func TestBindingCreatesSyncState(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	cases := []struct {
		platform    string
		username    string
		wantMode    string
		wantPending bool
	}{
		{"CODEFORCES", "b5_codeforces", "SERVER", true},
		{"NOWCODER", "1001", "SERVER", true},
		{"LEETCODE", "b5_leetcode", "SERVER", true},
	}
	for _, tc := range cases {
		before := env.bindSync.countCalls()
		view := w3bCreate(t, env, actor, tc.platform, tc.username)
		if view.Account.Platform != tc.platform || view.Account.Username != tc.username ||
			view.Account.BindingVersion != 1 || !view.Account.BoundAt.Equal(w3bT0) ||
			view.State.Mode != tc.wantMode || env.bindSync.countCalls()-before != 1 ||
			view.State.Status != "IDLE" || !view.State.PendingFullSync {
			t.Fatalf("%s create view = %+v enqueue=%d, want server/idle/pending", tc.platform, view, env.bindSync.countCalls()-before)
		}
		row := w3bLoadSync(t, env, w3bUserA, tc.platform)
		if row.Mode != tc.wantMode || row.Status != "IDLE" || !row.Pending || row.Checkpoint != "" {
			t.Fatalf("%s 库内 sync_states = %+v, want mode=%s/IDLE/pending/empty checkpoint", tc.platform, row, tc.wantMode)
		}
	}
	if w3bCountUserAccounts(t, env, w3bUserA) != len(cases) || w3bCountUserStates(t, env, w3bUserA) != len(cases) {
		t.Fatal("每个服务端绑定必须各落一条账号与同步态")
	}
	for _, platform := range []string{"ATCODER", "LUOGU", "QOJ"} {
		before := env.bindSync.countCalls()
		_, err := env.service.Create(env.ctx, actor, platform, "b5_plugin")
		w3bWantProblem(t, err, 422, problem.Unprocessable)
		if env.bindSync.countCalls()-before != 0 || w3bCountAccount(t, env, w3bUserA, platform) != 0 ||
			w3bCountState(t, env, w3bUserA, platform) != 0 {
			t.Fatalf("%s 422 不得落库/入队", platform)
		}
	}
}

func TestRebindBumpsVersion(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actor, "CODEFORCES", "r1_old")
	accountID := created.Account.ID
	env.clock.now = w3bT1
	updated := w3bRebind(t, env, actor, accountID, "r1_new")
	if updated.Account.ID != accountID || updated.Account.Username != "r1_new" ||
		updated.Account.BindingVersion != 2 || !updated.Account.BoundAt.Equal(w3bT1) ||
		updated.State.Mode != "SERVER" || updated.State.Status != "IDLE" {
		t.Fatalf("rebind view = %+v, want same id r1_new/v2/T1 SERVER IDLE", updated)
	}
	if row := w3bLoadAccount(t, env, accountID); row.Username != "r1_new" || row.Version != 2 || !row.BoundAt.Equal(w3bT1) {
		t.Fatalf("库内绑定行 = %+v, want r1_new/v2/T1", row)
	}
	if w3bCountAccount(t, env, w3bUserA, "CODEFORCES") != 1 || w3bCountState(t, env, w3bUserA, "CODEFORCES") != 1 {
		t.Fatal("换绑后绑定行与同步态行数必须各为 1")
	}
	env.clock.now = w3bT1.Add(time.Hour)
	if again := w3bRebind(t, env, actor, accountID, "r1_newer"); again.Account.BindingVersion != 3 {
		t.Fatalf("第二次换绑 version = %d, want 3", again.Account.BindingVersion)
	}
}

func TestRebindSetsPendingFullSync(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actor, "CODEFORCES", "r2_old")
	accountID := created.Account.ID
	w3bExec(t, env, `UPDATE oj.sync_states
		SET checkpoint = 'cp-old', status = 'SUCCEEDED', last_fetched_count = 7, consecutive_failure = 2
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3bUserA))
	env.clock.now = w3bT1
	updated := w3bRebind(t, env, actor, accountID, "r2_new")
	if updated.Account.BindingVersion != 2 || !updated.State.PendingFullSync {
		t.Fatalf("rebind view = %+v, want v2 + pending", updated)
	}
	if row := w3bLoadSync(t, env, w3bUserA, "CODEFORCES"); !row.Pending || row.Mode != "SERVER" {
		t.Fatalf("CF 换绑后 sync row = %+v, want pending SERVER", row)
	}
	env.clock.now = w3bT1.Add(time.Hour)
	if updated = w3bRebind(t, env, actor, accountID, "r2_newer"); !updated.State.PendingFullSync {
		t.Fatal("第二次换绑后 pending_full_sync 必须仍为 true")
	}
	if row := w3bLoadSync(t, env, w3bUserA, "CODEFORCES"); !row.Pending {
		t.Fatal("第二次换绑后库内 pending_full_sync 必须仍为 true")
	}
}

func TestRebindRejectsPluginHistoryAccount(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	for _, platform := range []string{"LUOGU", "QOJ"} {
		accountID := uuid.New()
		w3bExec(t, env, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1, $2, $3, 'r3_old', 1, now())`, accountID, uuid.MustParse(w3bUserA), platform)
		w3bExec(t, env, `INSERT INTO oj.sync_states (user_id, platform, mode, status, checkpoint)
			VALUES ($1, $2, 'PLUGIN', 'IDLE', 'plugin-cp')`, uuid.MustParse(w3bUserA), platform)
		_, err := env.service.Rebind(env.ctx, actor, accountID.String(), "r3_new")
		w3bWantProblem(t, err, 422, problem.Unprocessable)
		if row := w3bLoadAccount(t, env, accountID.String()); row.Username != "r3_old" || row.Version != 1 {
			t.Fatalf("%s 插件历史账号被换绑改动：%+v", platform, row)
		}
		if state := w3bLoadSync(t, env, w3bUserA, platform); state.Mode != "PLUGIN" || state.Pending || state.Checkpoint != "plugin-cp" {
			t.Fatalf("%s 插件历史账号 sync_state 被改动：%+v", platform, state)
		}
	}
}

func TestRebindConflictAndSelf(t *testing.T) {
	env := w3bOpen(t)
	alice, bob := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	aliceView := w3bCreate(t, env, alice, "CODEFORCES", "r4_shared")
	bobView := w3bCreate(t, env, bob, "CODEFORCES", "r4_other")
	_, err := env.service.Rebind(env.ctx, bob, bobView.Account.ID, "R4_SHARED")
	w3bWantProblem(t, err, 409, problem.AlreadyExists)
	if row := w3bLoadAccount(t, env, aliceView.Account.ID); row.Username != "r4_shared" || row.Version != 1 {
		t.Fatalf("冲突后 alice 绑定被改动: %+v", row)
	}
	if row := w3bLoadAccount(t, env, bobView.Account.ID); row.Username != "r4_other" || row.Version != 1 {
		t.Fatalf("冲突后 bob 绑定被改动: %+v", row)
	}
	if w3bCountUserAccounts(t, env, w3bUserA) != 1 || w3bCountUserAccounts(t, env, w3bUserB) != 1 {
		t.Fatal("冲突后双方绑定行数必须各为 1")
	}
	env.clock.now = w3bT1
	if renamed := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_renamed"); renamed.Account.BindingVersion != 2 {
		t.Fatalf("首次改名 version = %d, want 2", renamed.Account.BindingVersion)
	}
	back := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_shared")
	if back.Account.Username != "r4_shared" || back.Account.BindingVersion != 3 || w3bCountUserAccounts(t, env, w3bUserA) != 1 {
		t.Fatalf("换回旧名 = %+v, want r4_shared/v3 single row", back.Account)
	}
	repeat := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_shared")
	if repeat.Account.Username != "r4_shared" || repeat.Account.BindingVersion != 4 || w3bCountUserAccounts(t, env, w3bUserA) != 1 {
		t.Fatalf("重复换绑 = %+v, want r4_shared/v4 single row", repeat.Account)
	}
}
