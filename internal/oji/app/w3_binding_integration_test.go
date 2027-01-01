//go:build integration

package app_test

// W3 第二批独立测试 · 绑定 / 换绑（《用户与登录》；《数据长什么样》；TEST-PLAN-W3B §3.2）。
//
// 为什么必须真 PG：两条唯一性都是数据库约束（(user_id, platform) 与
// (platform, lower(username))），binding_version / pending_full_sync 也必须读回真实行；
// 用 fake 仓储只能测到 Go 分支，测不到约束与 SQL。
//
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每个用例自建 algo_test_* 库并在结束时
// DROP（testutil.NewTestDatabase），绝不触碰受保护库。
//
// 断言口径：错误先经 problem.FromError 映射再比较 HTTP 状态 + 业务码（与 httpapi 边界一致），
// 不猜实现细节；所有“没有落库/没有副作用”的结论都用 SQL count(*) 或行内容证明。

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

// w3bClock is the injected clock: every test asserts bound_at against it, never now().
type w3bClock struct{ now time.Time }

func (c *w3bClock) Now() time.Time                  { return c.now }
func (c *w3bClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// w3bIDs mints deterministic UUIDv7-shaped ids (race-safe for the concurrency case).
type w3bIDs struct{ seq atomic.Int64 }

func (g *w3bIDs) New() (uuid.UUID, error) {
	n := g.seq.Add(1)
	return uuid.Parse(fmt.Sprintf("0192f0c4-7a3b-7c4d-8e9f-%012x", n))
}

// w3bPurger records calls; cross-user unbind must never reach it.
type w3bPurger struct {
	calls int
	seen  []string
}

func (p *w3bPurger) PurgePlatformData(_ context.Context, userID, platform string) (int64, error) {
	p.calls++
	p.seen = append(p.seen, userID+"/"+platform)
	return 0, nil
}

// w3bBindSync is the bind-time enqueue fake (W7-R59). The real "business row + River job
// in one transaction" path is unit-tested with fake stores; these DB tests only need
// Create to enrol successfully and to observe which platforms were enrolled.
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

// countCalls is race-safe: the concurrent-create case calls EnqueueBind from two goroutines.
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

// w3bOpen builds a scratch database with the baseline schema and the real repo/tx.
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

	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return database.Querier(ctx)
	})
	clock := &w3bClock{now: w3bT0}
	purger := &w3bPurger{}
	bindSync := &w3bBindSync{}
	return &w3bEnv{
		ctx:      ctx,
		database: database,
		pool:     database.Pool(),
		service: app.NewService(accounts, database, clock, &w3bIDs{}, purger, bindSync,
			nil, logger),
		clock:    clock,
		purger:   purger,
		bindSync: bindSync,
	}
}

func w3bStudent(userID string) authz.Principal {
	return authz.Principal{UserID: userID, Role: authz.RoleStudent}
}

func w3bCreate(t *testing.T, env *w3bEnv, actor authz.Principal, platform, username string) app.BindingView {
	t.Helper()
	view, err := env.service.Create(env.ctx, actor, platform, username)
	if err != nil {
		t.Fatalf("Create(%s, %q) 失败: %v", platform, username, err)
	}
	return view
}

// w3bSeedPluginAccount writes a historical plugin-channel account row plus its sync
// state directly: direct account binding for plugin channels now answers 422, but legacy
// rows still exist and unbind / statistics / overview must handle them honestly.
func w3bSeedPluginAccount(t *testing.T, env *w3bEnv, userID, platform, username string) app.Account {
	t.Helper()
	id := uuid.New()
	w3bExec(t, env, `
		INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, $3, $4, 1, now())`,
		id, uuid.MustParse(userID), platform, username)
	w3bExec(t, env, `
		INSERT INTO oj.sync_states (user_id, platform, mode, status)
		VALUES ($1, $2, 'PLUGIN', 'IDLE')`,
		uuid.MustParse(userID), platform)
	return app.Account{ID: id.String(), UserID: userID, Platform: platform, Username: username, BindingVersion: 1}
}

func w3bRebind(t *testing.T, env *w3bEnv, actor authz.Principal, id, username string) app.BindingView {
	t.Helper()
	view, err := env.service.Rebind(env.ctx, actor, id, username)
	if err != nil {
		t.Fatalf("Rebind(%s, %q) 失败: %v", id, username, err)
	}
	return view
}

// w3bWantProblem asserts the HTTP-boundary mapping (status + code) of a use-case error.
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

// w3bWantUniqueViolation proves the database itself rejected the write (not an app pre-check).
func w3bWantUniqueViolation(t *testing.T, err error, wantIndex string) {
	t.Helper()
	if err == nil {
		t.Fatalf("重复行必须被数据库唯一约束 %q 拒绝，实际插入成功", wantIndex)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("期望 PostgreSQL 唯一约束错误，实际 %T: %v", err, err)
	}
	if pgErr.Code != "23505" {
		t.Fatalf("SQLSTATE = %s（%s），want 23505 unique_violation", pgErr.Code, pgErr.Message)
	}
	// 裸唯一索引与 UNIQUE 约束都会以 "unique constraint "<name>"" 出现在消息里；
	// ConstraintName 字段在不同 PG 版本/索引形态下不保证填充，故以消息为准、字段为辅。
	if !strings.Contains(pgErr.Message, wantIndex) {
		t.Fatalf("唯一冲突消息 %q 未包含索引/约束名 %q", pgErr.Message, wantIndex)
	}
	if pgErr.ConstraintName != "" && pgErr.ConstraintName != wantIndex {
		t.Fatalf("违反的约束 = %q，want %q", pgErr.ConstraintName, wantIndex)
	}
}

// w3bAssertUniqueIndex proves the spec's uniqueness fact is enforced by a unique index
// in the catalog (a UNIQUE table constraint also appears here as its backing index).
func w3bAssertUniqueIndex(t *testing.T, env *w3bEnv, indexName string) {
	t.Helper()
	var unique bool
	err := env.pool.QueryRow(env.ctx, `
		SELECT i.indisunique
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'oj' AND c.relname = $1`, indexName).Scan(&unique)
	if err != nil {
		t.Fatalf("唯一索引 %q 不存在或不可读: %v", indexName, err)
	}
	if !unique {
		t.Fatalf("索引 %q 不是唯一索引（indisunique=false）", indexName)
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
		uuid.MustParse(userID), platform).
		Scan(&row.Mode, &row.Status, &row.Checkpoint, &row.Pending)
	if err != nil {
		t.Fatalf("读取同步状态（%s/%s）失败: %v", userID, platform, err)
	}
	return row
}

// B1（《用户与登录》）：同一 user 同一 platform 只能有一条绑定；重复必须 409，不能 500。
func TestBindingUserPlatformUnique(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)

	// 子用例共享同一个测试库：第一个落 CF，后两个各用一个新平台，最后统一核对总量。
	t.Run("create_and_db_constraint", func(t *testing.T) {
		first := w3bCreate(t, env, actor, "CODEFORCES", "b1_alpha")
		if first.Account.Platform != "CODEFORCES" || first.Account.Username != "b1_alpha" {
			t.Fatalf("首次绑定返回 platform/username = %s/%q，want CODEFORCES/b1_alpha",
				first.Account.Platform, first.Account.Username)
		}
		if first.Account.BindingVersion != 1 {
			t.Fatalf("首次绑定 binding_version = %d，want 1", first.Account.BindingVersion)
		}
		if !first.Account.BoundAt.Equal(w3bT0) {
			t.Fatalf("首次绑定 bound_at = %s，want 注入时钟 %s", first.Account.BoundAt, w3bT0)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'CODEFORCES'`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("(user, CODEFORCES) 绑定行数 = %d，want 1", got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("(user, CODEFORCES) sync_states 行数 = %d，want 1（创建绑定必须同事务建同步态）", got)
		}

		// 唯一性必须是数据库约束，不能只靠应用层先查后写。
		w3bAssertUniqueIndex(t, env, "uq_platform_accounts_user_platform")
		_, err := env.pool.Exec(env.ctx, `
			INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1, $2, 'CODEFORCES', 'b1_other', 1, now())`,
			uuid.New(), uuid.MustParse(w3bUserA))
		w3bWantUniqueViolation(t, err, "uq_platform_accounts_user_platform")
	})

	t.Run("concurrent_create", func(t *testing.T) {
		// 并发两次 Create：唯一键保证只有一行落库；输家必须是 409 ALREADY_EXISTS
		//（《权限与可见性》：409 重复资源用 ALREADY_EXISTS；OpenAPI POST /api/oj-accounts 声明 409）。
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
		if successes != 1 {
			t.Fatalf("并发 Create 成功次数 = %d，want 1（(user,platform) 活跃唯一）", successes)
		}
		if winner.Account.Platform != "NOWCODER" || winner.Account.Username != "1001" {
			t.Fatalf("并发成功返回 platform/username = %s/%q，want NOWCODER/1001",
				winner.Account.Platform, winner.Account.Username)
		}
		if row := w3bLoadAccount(t, env, winner.Account.ID); row.Platform != "NOWCODER" ||
			row.Username != "1001" || row.Version != 1 {
			t.Fatalf("并发成功后库内行 = %+v，want NOWCODER/1001/v1", row)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'NOWCODER'`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("并发后 (user, NOWCODER) 绑定行数 = %d，want 1", got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'NOWCODER'`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("并发后 (user, NOWCODER) sync_states 行数 = %d，want 1", got)
		}
	})

	t.Run("sequential_duplicate", func(t *testing.T) {
		// 串行重复（同 user+platform、不同 username）也必须 409，不能把数据库唯一冲突
		// 当成 500 INTERNAL 漏出去。这里用第三个 SERVER 平台 LEETCODE，避免与前一个
		// 子用例成功写入的 NOWCODER/1001 冲突（三个子用例各占一个可用平台）。
		w3bCreate(t, env, actor, "LEETCODE", "seq_lc_1001")
		_, err := env.service.Create(env.ctx, actor, "LEETCODE", "seq_lc_1002")
		w3bWantProblem(t, err, 409, problem.AlreadyExists)
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'LEETCODE'`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("重复 Create 后 (user, LEETCODE) 绑定行数 = %d，want 1", got)
		}
	})

	t.Run("no_partial_rows", func(t *testing.T) {
		// 任何失败尝试都不允许留下残行：CF + NOWCODER + LEETCODE 恰好 3 条。
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
			uuid.MustParse(w3bUserA)); got != 3 {
			t.Fatalf("(user) 绑定总行数 = %d，want 3", got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.sync_states WHERE user_id = $1`,
			uuid.MustParse(w3bUserA)); got != 3 {
			t.Fatalf("(user) sync_states 总行数 = %d，want 3", got)
		}
	})
}

// B2（《用户与登录》 / 《数据长什么样》）：platform + lower(username) 全局唯一，按平台隔离。
func TestBindingPlatformUsernameUnique(t *testing.T) {
	env := w3bOpen(t)
	alice := w3bStudent(w3bUserA)
	bob := w3bStudent(w3bUserB)

	w3bCreate(t, env, alice, "CODEFORCES", "B2_Alice")

	// 不同 user 绑同名（大小写变体）→ 409，且 bob 零落库。
	_, err := env.service.Create(env.ctx, bob, "CODEFORCES", "b2_alice")
	payload := w3bWantProblem(t, err, 409, problem.AlreadyExists)
	if payload.Detail == "" {
		t.Fatalf("409 必须带面向用户的 detail")
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 0 {
		t.Fatalf("冲突后 bob 绑定行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 0 {
		t.Fatalf("冲突后 bob sync_states 行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE platform = 'CODEFORCES' AND lower(username) = 'b2_alice'`); got != 1 {
		t.Fatalf("(CODEFORCES, lower(b2_alice)) 绑定行数 = %d，want 1", got)
	}

	// 数据库层大小写不敏感唯一：函数索引存在，且直接插第三条大小写变体必须被拒绝。
	w3bAssertUniqueIndex(t, env, "uq_platform_accounts_platform_username")
	_, err = env.pool.Exec(env.ctx, `
		INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, 'CODEFORCES', 'B2_ALICE', 1, now())`,
		uuid.New(), uuid.MustParse(w3bUserC))
	w3bWantUniqueViolation(t, err, "uq_platform_accounts_platform_username")

	// 边界：唯一性按平台隔离，同名可以出现在另一个平台。
	w3bCreate(t, env, bob, "LEETCODE", "b2_alice")
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'LEETCODE'`,
		uuid.MustParse(w3bUserB)); got != 1 {
		t.Fatalf("(bob, LEETCODE) 绑定行数 = %d，want 1（唯一性按平台隔离）", got)
	}
}

// B3（《用户与登录》）：教师拒绝绑定，403 且零落库。
func TestBindingTeacherForbidden(t *testing.T) {
	env := w3bOpen(t)
	teacher := authz.Principal{UserID: w3bTeacher, Role: authz.RoleTeacher}

	for _, platform := range []string{"CODEFORCES", "LUOGU"} {
		_, err := env.service.Create(env.ctx, teacher, platform, "b3_teacher")
		payload := w3bWantProblem(t, err, 403, problem.PermissionDenied)
		if payload.Detail == "" {
			t.Fatalf("%s 教师绑定 403 必须带 detail", platform)
		}
	}

	// 零落库：账号表与同步态表都必须为空。
	if got := w3bCount(t, env, `SELECT count(*) FROM oj.platform_accounts`); got != 0 {
		t.Fatalf("教师绑定被拒后 platform_accounts 行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env, `SELECT count(*) FROM oj.sync_states`); got != 0 {
		t.Fatalf("教师绑定被拒后 sync_states 行数 = %d，want 0", got)
	}

	// 读路径同样不伪造绑定（OpenAPI：教师列表恒为空）。
	views, err := env.service.List(env.ctx, teacher)
	if err != nil {
		t.Fatalf("教师 List 失败: %v", err)
	}
	if len(views) != 0 {
		t.Fatalf("教师 List 返回 %d 条，want 0", len(views))
	}
}

// B4（《权限与可见性》）：越权一律 404，与不存在同形；不得触发清理或改动数据。
func TestBindingCrossUserIs404(t *testing.T) {
	env := w3bOpen(t)
	owner := w3bStudent(w3bUserA)
	other := w3bStudent(w3bUserB)
	created := w3bCreate(t, env, owner, "CODEFORCES", "b4_owner")
	accountID := created.Account.ID

	// 同一操作分别用「别人的 id」和「不存在的 id」调用，状态码/业务码/detail 必须同形。
	type probe struct {
		name string
		call func(id string) error
	}
	probes := []probe{
		{name: "SyncState", call: func(id string) error {
			_, err := env.service.SyncState(env.ctx, other, id)
			return err
		}},
		{name: "Rebind", call: func(id string) error {
			_, err := env.service.Rebind(env.ctx, other, id, "b4_hijack")
			return err
		}},
		{name: "Unbind", call: func(id string) error {
			return env.service.Unbind(env.ctx, other, id)
		}},
	}
	for _, p := range probes {
		crossUser := w3bWantProblem(t, p.call(accountID), 404, problem.NotFound)
		missing := w3bWantProblem(t, p.call(w3bMissingAcct), 404, problem.NotFound)
		if crossUser.Detail != missing.Detail {
			t.Fatalf("%s 越权与不存在的 detail 不同形：%q vs %q",
				p.name, crossUser.Detail, missing.Detail)
		}
	}

	// 越权/不存在的解绑绝不能触发 OJD 清理（先鉴权、后清理）。
	if env.purger.calls != 0 {
		t.Fatalf("越权/不存在的解绑触发了 purger %d 次（%v），want 0",
			env.purger.calls, env.purger.seen)
	}
	// 原绑定与同步态原样保留，other 没有任何落库。
	if row := w3bLoadAccount(t, env, accountID); row.Username != "b4_owner" || row.Version != 1 {
		t.Fatalf("越权调用后 owner 绑定被改动: %+v", row)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("越权调用后 owner sync_states 行数 = %d，want 1", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 0 {
		t.Fatalf("other 绑定行数 = %d，want 0", got)
	}
}

// B5（《用户与登录》 / 《数据长什么样》）：服务端平台创建绑定同时建 sync_states（IDLE，
// pending_full_sync=true + BIND 入队）；插件平台直接绑定返回 422 且零落库。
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
		username := tc.username
		before := env.bindSync.countCalls()
		view := w3bCreate(t, env, actor, tc.platform, username)
		if view.Account.Platform != tc.platform || view.Account.Username != username {
			t.Fatalf("%s 绑定返回 platform/username = %s/%q，want %s/%q",
				tc.platform, view.Account.Platform, view.Account.Username, tc.platform, username)
		}
		if view.Account.BindingVersion != 1 {
			t.Fatalf("%s binding_version = %d，want 1", tc.platform, view.Account.BindingVersion)
		}
		if !view.Account.BoundAt.Equal(w3bT0) {
			t.Fatalf("%s bound_at = %s，want 注入时钟 %s", tc.platform, view.Account.BoundAt, w3bT0)
		}
		if view.State.Mode != tc.wantMode {
			t.Fatalf("%s 返回 mode = %q，want %q", tc.platform, view.State.Mode, tc.wantMode)
		}
		if got := env.bindSync.countCalls() - before; got != 1 {
			t.Fatalf("%s EnqueueBind 调用 %d 次，want 1（服务端抓取平台入队）", tc.platform, got)
		}
		if view.State.Status != "IDLE" || !view.State.PendingFullSync {
			t.Fatalf("%s 返回 status/pending = %q/%v，want IDLE/true",
				tc.platform, view.State.Status, view.State.PendingFullSync)
		}
		row := w3bLoadSync(t, env, w3bUserA, tc.platform)
		if row.Mode != tc.wantMode || row.Status != "IDLE" || !row.Pending || row.Checkpoint != "" {
			t.Fatalf("%s 库内 sync_states = %+v，want mode=%s/status=IDLE/pending=true/checkpoint=''",
				tc.platform, row, tc.wantMode)
		}
	}

	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != len(cases) {
		t.Fatalf("绑定行数 = %d，want %d", got, len(cases))
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != len(cases) {
		t.Fatalf("sync_states 行数 = %d，want %d（每个绑定一条）", got, len(cases))
	}

	// 插件渠道只能通过插件授权绑定：直接账号绑定 422，且不落账号/同步态、不入队。
	for _, platform := range []string{"ATCODER", "LUOGU", "QOJ"} {
		before := env.bindSync.countCalls()
		_, err := env.service.Create(env.ctx, actor, platform, "b5_plugin")
		w3bWantProblem(t, err, 422, problem.Unprocessable)
		if got := env.bindSync.countCalls() - before; got != 0 {
			t.Fatalf("%s 422 不得入队：%d", platform, got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = $2`,
			uuid.MustParse(w3bUserA), platform); got != 0 {
			t.Fatalf("%s 422 后 platform_accounts 行数 = %d，want 0", platform, got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = $2`,
			uuid.MustParse(w3bUserA), platform); got != 0 {
			t.Fatalf("%s 422 后 sync_states 行数 = %d，want 0", platform, got)
		}
	}
}

// R1（《用户与登录》）：换绑 binding_version+1，username/bound_at 更新，绑定仍是同一行。
func TestRebindBumpsVersion(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actor, "CODEFORCES", "r1_old")
	accountID := created.Account.ID

	env.clock.now = w3bT1
	updated := w3bRebind(t, env, actor, accountID, "r1_new")
	if updated.Account.ID != accountID {
		t.Fatalf("换绑返回 id = %s，want 同一绑定 %s", updated.Account.ID, accountID)
	}
	if updated.Account.Username != "r1_new" {
		t.Fatalf("换绑返回 username = %q，want r1_new", updated.Account.Username)
	}
	if updated.Account.BindingVersion != 2 {
		t.Fatalf("换绑返回 binding_version = %d，want 2", updated.Account.BindingVersion)
	}
	if !updated.Account.BoundAt.Equal(w3bT1) {
		t.Fatalf("换绑返回 bound_at = %s，want 注入时钟 %s", updated.Account.BoundAt, w3bT1)
	}
	if updated.State.Mode != "SERVER" || updated.State.Status != "IDLE" {
		t.Fatalf("换绑返回 sync state = %s/%s，want SERVER/IDLE",
			updated.State.Mode, updated.State.Status)
	}

	row := w3bLoadAccount(t, env, accountID)
	if row.Username != "r1_new" || row.Version != 2 || !row.BoundAt.Equal(w3bT1) {
		t.Fatalf("库内绑定行 = %+v，want username=r1_new/version=2/bound_at=%s", row, w3bT1)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("换绑后绑定行数 = %d，want 1（更新不是新建）", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("换绑后 sync_states 行数 = %d，want 1（换绑不删同步态）", got)
	}

	// 第二次换绑继续 +1，版本单调递增而不是停在 2。
	env.clock.now = w3bT1.Add(time.Hour)
	again := w3bRebind(t, env, actor, accountID, "r1_newer")
	if again.Account.BindingVersion != 3 {
		t.Fatalf("第二次换绑 binding_version = %d，want 3", again.Account.BindingVersion)
	}
}

// R2（《用户与登录》）：服务端可抓平台换绑后 pending_full_sync=true。
func TestRebindSetsPendingFullSync(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actor, "CODEFORCES", "r2_old")
	accountID := created.Account.ID

	// 预置已有同步进度：换绑必须主动置全量重抓标记，而不是靠初始 IDLE 状态碰巧为 true。
	w3bExec(t, env, `
		UPDATE oj.sync_states
		SET checkpoint = 'cp-old', status = 'SUCCEEDED', last_fetched_count = 7, consecutive_failure = 2
		WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3bUserA))

	env.clock.now = w3bT1
	updated := w3bRebind(t, env, actor, accountID, "r2_new")
	if updated.Account.BindingVersion != 2 {
		t.Fatalf("换绑返回 binding_version = %d，want 2", updated.Account.BindingVersion)
	}
	if !updated.State.PendingFullSync {
		t.Fatalf("CF 换绑后返回 pending_full_sync = false，want true（《用户与登录》）")
	}
	row := w3bLoadSync(t, env, w3bUserA, "CODEFORCES")
	if !row.Pending {
		t.Fatalf("CF 换绑后库内 pending_full_sync = false，want true")
	}
	if row.Mode != "SERVER" {
		t.Fatalf("CF 换绑后 mode = %q，want SERVER", row.Mode)
	}

	// 再次换绑仍为 true（标记幂等，不因第二次换绑回落）。
	env.clock.now = w3bT1.Add(time.Hour)
	updated = w3bRebind(t, env, actor, accountID, "r2_newer")
	if !updated.State.PendingFullSync {
		t.Fatalf("第二次换绑后返回 pending_full_sync = false，want true")
	}
	if row = w3bLoadSync(t, env, w3bUserA, "CODEFORCES"); !row.Pending {
		t.Fatalf("第二次换绑后库内 pending_full_sync = false，want true")
	}
}

// R3（《用户与登录》）：插件渠道的历史账号行只读；换绑返回 422 且不改行、不动断点。
func TestRebindRejectsPluginHistoryAccount(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)

	for _, platform := range []string{"LUOGU", "QOJ"} {
		accountID := uuid.New()
		w3bExec(t, env, `
			INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1, $2, $3, 'r3_old', 1, now())`,
			accountID, uuid.MustParse(w3bUserA), platform)
		w3bExec(t, env, `
			INSERT INTO oj.sync_states (user_id, platform, mode, status, checkpoint)
			VALUES ($1, $2, 'PLUGIN', 'IDLE', 'plugin-cp')`,
			uuid.MustParse(w3bUserA), platform)

		_, err := env.service.Rebind(env.ctx, actor, accountID.String(), "r3_new")
		w3bWantProblem(t, err, 422, problem.Unprocessable)
		row := w3bLoadAccount(t, env, accountID.String())
		if row.Username != "r3_old" || row.Version != 1 {
			t.Fatalf("%s 插件历史账号被换绑改动：%+v", platform, row)
		}
		state := w3bLoadSync(t, env, w3bUserA, platform)
		if state.Mode != "PLUGIN" || state.Pending || state.Checkpoint != "plugin-cp" {
			t.Fatalf("%s 插件历史账号 sync_state 被改动：%+v", platform, state)
		}
	}
}

// R4（《用户与登录》）：换绑到别人的名字 → 409 且双方不变；换回自己的旧名 → 成功且不产生第二行。
func TestRebindConflictAndSelf(t *testing.T) {
	env := w3bOpen(t)
	alice := w3bStudent(w3bUserA)
	bob := w3bStudent(w3bUserB)
	aliceView := w3bCreate(t, env, alice, "CODEFORCES", "r4_shared")
	bobView := w3bCreate(t, env, bob, "CODEFORCES", "r4_other")

	// 冲突：bob 换到 alice 的名字（大小写变体）→ 409，双方行都不变。
	_, err := env.service.Rebind(env.ctx, bob, bobView.Account.ID, "R4_SHARED")
	w3bWantProblem(t, err, 409, problem.AlreadyExists)
	if row := w3bLoadAccount(t, env, aliceView.Account.ID); row.Username != "r4_shared" || row.Version != 1 {
		t.Fatalf("冲突后 alice 绑定被改动: %+v", row)
	}
	if row := w3bLoadAccount(t, env, bobView.Account.ID); row.Username != "r4_other" || row.Version != 1 {
		t.Fatalf("冲突后 bob 绑定被改动: %+v（409 不得更新任何字段）", row)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("冲突后 alice 绑定行数 = %d，want 1", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 1 {
		t.Fatalf("冲突后 bob 绑定行数 = %d，want 1", got)
	}

	// 改走再换回自己的旧名：不与自己冲突，且仍是同一行。
	env.clock.now = w3bT1
	renamed := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_renamed")
	if renamed.Account.BindingVersion != 2 {
		t.Fatalf("首次改名 binding_version = %d，want 2", renamed.Account.BindingVersion)
	}
	back := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_shared")
	if back.Account.Username != "r4_shared" || back.Account.BindingVersion != 3 {
		t.Fatalf("换回旧名后 username/version = %q/%d，want r4_shared/3",
			back.Account.Username, back.Account.BindingVersion)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("换回旧名后 alice 绑定行数 = %d，want 1", got)
	}

	// 重复提交当前名字：成功（不 409），版本按 R1 继续 +1，仍不产生第二行。
	repeat := w3bRebind(t, env, alice, aliceView.Account.ID, "r4_shared")
	if repeat.Account.Username != "r4_shared" || repeat.Account.BindingVersion != 4 {
		t.Fatalf("重复换绑后 username/version = %q/%d，want r4_shared/4（每次换绑 +1）",
			repeat.Account.Username, repeat.Account.BindingVersion)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("重复换绑后 alice 绑定行数 = %d，want 1", got)
	}
}
