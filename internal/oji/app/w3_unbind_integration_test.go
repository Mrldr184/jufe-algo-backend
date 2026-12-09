//go:build integration

package app_test

// W3 第二批独立测试 · 解绑（08 §2.6-3；07 §3.5/§3.6；TEST-PLAN-W3B §3.4）。
//
// 覆盖 U1~U5：
//   U1 同事务清 ojdata 五类数据（submissions / solved_problems / platform_stats /
//      platform_daily_stats / contest_participations），且只动 (user, platform) 范围内的行；
//   U2 同事务删绑定 + sync_states + 插件授权/同步会话/运行/分页回执；
//   U3 重复解绑 → 404（幂等），不再触发清理、无副作用；
//   U4 purger 失败 → 整体回滚（含 purger 已在事务内执行的 DELETE）；
//   U5 越权/不存在 → 404 同形，且不触发清理。
//
// 装配说明：复用 w3_binding_integration_test.go 的 w3bOpen/计数/错误断言夹具；本文件只补
// 一个「可注入失败、且像真实 OJD 适配器一样从 ctx 取 ambient tx」的 DataPurger 测试替身。
// Go internal 规则不允许 OJI 侧直接 import internal/ojdata/internal/repo，真实适配器的
// 范围/幂等由 internal/ojdata/internal/repo/purger_integration_test.go 覆盖。
//
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每个用例自建 algo_test_* 库并 DROP。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

// w3uService rebuilds the binding use case over the SAME scratch database with a
// caller-supplied purger (w3bOpen hard-wires the recording fake used by B/R cases).
func w3uService(t *testing.T, env *w3bEnv, purger app.DataPurger) *app.Service {
	t.Helper()
	dsn := env.pool.Config().ConnConfig.ConnString()
	database, err := db.New(env.ctx, db.Config{URL: dsn},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(database.Close)
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return database.Querier(ctx)
	})
	// The bind-time enqueue (W7-R59) is not exercised here: this harness only unbinds.
	return app.NewService(accounts, database, env.clock, &w3bIDs{}, purger, nil)
}

// w3uPurger is the OJD purge port test double for the unbind transaction.
//
// It mirrors ojdata/internal/repo/purger.go statement for statement and, like the real
// adapter, resolves the ambient transaction from ctx instead of opening its own. That is
// what lets U4 prove the deletes themselves roll back: failAfter runs all five DELETEs
// inside the caller's transaction and only then returns an error.
type w3uPurger struct {
	pool      *pgxpool.Pool
	failAfter bool
	calls     int
	seen      []string
}

var w3uPurgeStatements = []string{
	"DELETE FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.solved_problems WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.platform_stats WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.platform_daily_stats WHERE user_id = $1 AND platform = $2",
	`DELETE FROM ojdata.contest_participations p USING ojdata.contests c
     WHERE p.contest_id = c.id AND p.user_id = $1 AND c.platform = $2`,
}

func (p *w3uPurger) PurgePlatformData(ctx context.Context, userID, platform string) error {
	p.calls++
	p.seen = append(p.seen, userID+"/"+platform)
	uid := uuid.MustParse(userID)
	exec := func(statement string) error {
		if ambient, ok := tx.FromContext(ctx); ok {
			_, err := ambient.Exec(ctx, statement, uid, platform)
			return err
		}
		_, err := p.pool.Exec(ctx, statement, uid, platform)
		return err
	}
	for _, statement := range w3uPurgeStatements {
		if err := exec(statement); err != nil {
			return err
		}
	}
	if p.failAfter {
		return errors.New("w3uPurger: 模拟清理失败（五条 DELETE 已在事务内执行）")
	}
	return nil
}

// w3uOJDCounts returns the five OJD dataset counts of one (user, platform) pair.
func w3uOJDCounts(t *testing.T, env *w3bEnv, userID, platform string) map[string]int {
	t.Helper()
	uid := uuid.MustParse(userID)
	queries := map[string]string{
		"submissions":    "SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
		"solved":         "SELECT count(*) FROM ojdata.solved_problems WHERE user_id = $1 AND platform = $2",
		"stats":          "SELECT count(*) FROM ojdata.platform_stats WHERE user_id = $1 AND platform = $2",
		"daily":          "SELECT count(*) FROM ojdata.platform_daily_stats WHERE user_id = $1 AND platform = $2",
		"participations": "SELECT count(*) FROM ojdata.contest_participations p JOIN ojdata.contests c ON c.id = p.contest_id WHERE p.user_id = $1 AND c.platform = $2",
	}
	counts := make(map[string]int, len(queries))
	for name, query := range queries {
		var n int
		if err := env.pool.QueryRow(env.ctx, query, uid, platform).Scan(&n); err != nil {
			t.Fatalf("统计 ojdata.%s 失败: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

// w3uPluginCounts returns the four plugin-table counts of one (user, platform) pair.
func w3uPluginCounts(t *testing.T, env *w3bEnv, userID, platform string) map[string]int {
	t.Helper()
	uid := uuid.MustParse(userID)
	queries := map[string]string{
		"authorizations": "SELECT count(*) FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2",
		"sessions":       "SELECT count(*) FROM oj.plugin_sync_sessions WHERE user_id = $1 AND platform = $2",
		"runs":           "SELECT count(*) FROM oj.plugin_sync_runs WHERE user_id = $1 AND platform = $2",
		"pages":          "SELECT count(*) FROM oj.plugin_sync_pages p JOIN oj.plugin_sync_runs r ON r.id = p.run_id WHERE r.user_id = $1 AND r.platform = $2",
	}
	counts := make(map[string]int, len(queries))
	for name, query := range queries {
		var n int
		if err := env.pool.QueryRow(env.ctx, query, uid, platform).Scan(&n); err != nil {
			t.Fatalf("统计 oj.plugin_* %s 失败: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

// w3uSeedContest inserts one contest row and returns its id.
func w3uSeedContest(t *testing.T, env *w3bEnv, platform string) string {
	t.Helper()
	contestID := uuid.NewString()
	w3bExec(t, env, `INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at)
        VALUES ($1, $2, $3, 'W3U', now(), now())`,
		uuid.MustParse(contestID), platform, "w3u-"+contestID)
	return contestID
}

// w3uSeedOJD inserts one row in each of the five datasets the purge must delete.
func w3uSeedOJD(t *testing.T, env *w3bEnv, userID, platform, contestID string) {
	t.Helper()
	uid := uuid.MustParse(userID)
	w3bExec(t, env, `INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
        VALUES ($1, $2, $3, $4, 'u-1', 'U1', 'AC', 'Go', now())`,
		uuid.New(), uid, platform, "w3u-"+uuid.NewString())
	w3bExec(t, env, `INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
        VALUES ($1, $2, 'u-1', 'U1', now())`, uid, platform)
	w3bExec(t, env, `INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits)
        VALUES ($1, $2, 1, 1, 1)`, uid, platform)
	w3bExec(t, env, `INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits)
        VALUES ($1, $2, current_date, 1)`, uid, platform)
	w3bExec(t, env, `INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
        VALUES ($1, $2, 1, 1, 1)`, uuid.MustParse(contestID), uid)
}

// w3uSeedPlugin inserts one authorization + session + run + page for (user, platform).
// run.id = session.id per 07 §3.5 so a future delete-by-run-id cannot silently pass.
func w3uSeedPlugin(t *testing.T, env *w3bEnv, userID, platform string) {
	t.Helper()
	authID := uuid.NewString()
	sessionID := uuid.NewString()
	suffix := uuid.NewString()
	uid := uuid.MustParse(userID)
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
            (id, user_id, platform, status, token_hash, scope, expires_at)
        VALUES ($1, $2, $3, 'ACTIVE', $4, 'oj.sync', now() + interval '90 days')`,
		uuid.MustParse(authID), uid, platform, "w3u-token-"+suffix)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_sessions
            (id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, expires_at)
        VALUES ($1, $2, $3, $4, $5, $6, 'ACTIVE', 0, 20, now() + interval '30 minutes')`,
		uuid.MustParse(sessionID), uuid.MustParse(authID), uid, platform,
		"w3u-session-"+suffix, "w3u-request-"+suffix)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status)
        VALUES ($1, $2, $3, $4, 'RUNNING')`,
		uuid.MustParse(sessionID), uuid.MustParse(authID), uid, platform)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest, records_count)
        VALUES ($1, 0, 0, $2, 20)`,
		uuid.MustParse(sessionID), "w3u-digest-"+suffix)
}

// U1（08 §2.6-3 / 07 §3.6）：解绑在同一事务里清 ojdata 五类数据，且只清目标 (user, platform)。
func TestUnbindPurgesFiveDatasets(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA := w3bStudent(w3bUserA)
	actorB := w3bStudent(w3bUserB)

	cfA := w3bCreate(t, env, actorA, "CODEFORCES", "u1_a_cf")
	w3bCreate(t, env, actorA, "ATCODER", "u1_a_at")
	w3bCreate(t, env, actorB, "CODEFORCES", "u1_b_cf")

	cfContest := w3uSeedContest(t, env, "CODEFORCES")
	atContest := w3uSeedContest(t, env, "ATCODER")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", cfContest)
	w3uSeedOJD(t, env, w3bUserA, "ATCODER", atContest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", cfContest)

	if err := service.Unbind(env.ctx, actorA, cfA.Account.ID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != w3bUserA+"/CODEFORCES" {
		t.Fatalf("purger calls/args = %d/%v，want 1 次且仅 (userA, CODEFORCES)", purger.calls, purger.seen)
	}

	// 目标 (userA, CODEFORCES)：五类数据全清。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "CODEFORCES") {
		if n != 0 {
			t.Fatalf("解绑后 ojdata %s（userA/CF）= %d，want 0（五类数据必须清空）", name, n)
		}
	}
	// 同 user 另一平台：一行不动（平台范围）。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "ATCODER") {
		if n != 1 {
			t.Fatalf("解绑 userA/CF 后 ojdata %s（userA/AT）= %d，want 1（平台范围外不得清理）", name, n)
		}
	}
	// 另一 user 同平台：一行不动（用户范围）。
	for name, n := range w3uOJDCounts(t, env, w3bUserB, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("解绑 userA/CF 后 ojdata %s（userB/CF）= %d，want 1（其他用户不得清理）", name, n)
		}
	}

	// 绑定/同步态：只删目标绑定，其他绑定保留。
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 0 {
		t.Fatalf("解绑后 userA/CF 绑定行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 0 {
		t.Fatalf("解绑后 userA/CF sync_states 行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("解绑 userA/CF 后 userA 绑定行数 = %d，want 1（ATCODER 保留）", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 1 {
		t.Fatalf("解绑 userA/CF 后 userB 绑定行数 = %d，want 1", got)
	}
}

// U2（08 §2.6-3 / 07 §3.5）：同事务删绑定、sync_states 与插件授权/会话/运行/回执。
func TestUnbindDeletesAccountState(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA := w3bStudent(w3bUserA)
	actorB := w3bStudent(w3bUserB)

	created := w3bCreate(t, env, actorA, "LUOGU", "u2_a_luogu")
	w3bCreate(t, env, actorA, "QOJ", "u2_a_qoj")
	w3bCreate(t, env, actorB, "LUOGU", "u2_b_luogu")

	luoguContest := w3uSeedContest(t, env, "LUOGU")
	w3uSeedOJD(t, env, w3bUserA, "LUOGU", luoguContest)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")
	w3uSeedPlugin(t, env, w3bUserA, "QOJ")
	w3uSeedPlugin(t, env, w3bUserB, "LUOGU")

	if err := service.Unbind(env.ctx, actorA, created.Account.ID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d，want 1", purger.calls)
	}

	t.Run("account_sync_state_ojdata", func(t *testing.T) {
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'LUOGU'`,
			uuid.MustParse(w3bUserA)); got != 0 {
			t.Fatalf("解绑后 userA/LUOGU 绑定行数 = %d，want 0", got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'LUOGU'`,
			uuid.MustParse(w3bUserA)); got != 0 {
			t.Fatalf("解绑后 userA/LUOGU sync_states 行数 = %d，want 0", got)
		}
		for name, n := range w3uOJDCounts(t, env, w3bUserA, "LUOGU") {
			if n != 0 {
				t.Fatalf("解绑后 ojdata %s（userA/LUOGU）= %d，want 0", name, n)
			}
		}
	})

	t.Run("plugin_tables", func(t *testing.T) {
		for name, n := range w3uPluginCounts(t, env, w3bUserA, "LUOGU") {
			if n != 0 {
				t.Fatalf("解绑后 oj.plugin_* %s（userA/LUOGU）= %d，want 0"+
					"（08 §2.6-3：插件授权/会话/运行/分页回执同事务清理）", name, n)
			}
		}
	})

	t.Run("scope_untouched", func(t *testing.T) {
		// 同 user 另一插件平台、另一 user 同平台都必须保留。
		for name, n := range w3uPluginCounts(t, env, w3bUserA, "QOJ") {
			if n != 1 {
				t.Fatalf("解绑 userA/LUOGU 后 oj.plugin_* %s（userA/QOJ）= %d，want 1（平台范围外不得清理）", name, n)
			}
		}
		for name, n := range w3uPluginCounts(t, env, w3bUserB, "LUOGU") {
			if n != 1 {
				t.Fatalf("解绑 userA/LUOGU 后 oj.plugin_* %s（userB/LUOGU）= %d，want 1（其他用户不得清理）", name, n)
			}
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
			uuid.MustParse(w3bUserA)); got != 1 {
			t.Fatalf("解绑 userA/LUOGU 后 userA 绑定行数 = %d，want 1（QOJ 保留）", got)
		}
		if got := w3bCount(t, env,
			`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
			uuid.MustParse(w3bUserB)); got != 1 {
			t.Fatalf("解绑 userA/LUOGU 后 userB 绑定行数 = %d，want 1", got)
		}
	})
}

// U3（08 §2.6-3）：重复解绑 → 404 幂等，不再清理、无副作用。
func TestUnbindIsIdempotent(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA := w3bStudent(w3bUserA)
	actorB := w3bStudent(w3bUserB)

	created := w3bCreate(t, env, actorA, "CODEFORCES", "u3_owner")
	w3bCreate(t, env, actorB, "CODEFORCES", "u3_control")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", contest)

	if err := service.Unbind(env.ctx, actorA, created.Account.ID); err != nil {
		t.Fatalf("首次 Unbind: %v", err)
	}
	if purger.calls != 1 {
		t.Fatalf("首次解绑后 purger calls = %d，want 1", purger.calls)
	}

	// 第二次：绑定已不存在 → 404（不是 500），且不得再进清理事务。
	payload := w3bWantProblem(t, service.Unbind(env.ctx, actorA, created.Account.ID), 404, problem.NotFound)
	if payload.Detail == "" {
		t.Fatalf("重复解绑 404 必须带 detail")
	}
	if purger.calls != 1 {
		t.Fatalf("重复解绑后 purger calls = %d，want 1（404 必须在清理前返回）", purger.calls)
	}

	// 无副作用：目标五类数据、绑定、同步态仍为 0。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "CODEFORCES") {
		if n != 0 {
			t.Fatalf("重复解绑后 ojdata %s（userA/CF）= %d，want 0", name, n)
		}
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 0 {
		t.Fatalf("重复解绑后 userA/CF 绑定行数 = %d，want 0", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 0 {
		t.Fatalf("重复解绑后 userA/CF sync_states 行数 = %d，want 0", got)
	}
	// 对照 user 不受影响。
	for name, n := range w3uOJDCounts(t, env, w3bUserB, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("重复解绑后 ojdata %s（userB/CF）= %d，want 1", name, n)
		}
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 1 {
		t.Fatalf("重复解绑后 userB 绑定行数 = %d，want 1", got)
	}
}

// U4（08 §2.6-3）：清理失败整体回滚，不能删了一半。
func TestUnbindRollsBackOnPurgerFailure(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool, failAfter: true}
	service := w3uService(t, env, purger)
	actor := w3bStudent(w3bUserA)

	created := w3bCreate(t, env, actor, "CODEFORCES", "u4_owner")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	before := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	if len(before) != 5 {
		t.Fatalf("夹具不完整：五类数据只统计到 %d 类", len(before))
	}
	for name, n := range before {
		if n != 1 {
			t.Fatalf("夹具不完整：ojdata %s = %d，want 1", name, n)
		}
	}

	err := service.Unbind(env.ctx, actor, created.Account.ID)
	if err == nil {
		t.Fatalf("purger 失败时 Unbind 必须返回错误")
	}
	if payload := problem.FromError(err); payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("清理失败的 HTTP 映射 = %d/%s，want 5xx（detail=%q）",
			payload.Status, payload.Code, payload.Detail)
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d，want 1", purger.calls)
	}

	// 绑定与同步态必须回滚。
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("回滚后 userA/CF 绑定行数 = %d，want 1", got)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("回滚后 userA/CF sync_states 行数 = %d，want 1", got)
	}
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "u4_owner" || row.Version != 1 {
		t.Fatalf("回滚后绑定行被改动: %+v", row)
	}
	// purger 已在事务内执行了五条 DELETE：整体回滚后逐表计数必须与解绑前一致。
	after := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	for name, want := range before {
		if after[name] != want {
			t.Fatalf("回滚后 ojdata %s = %d，want %d（purger 已执行的 DELETE 也必须回滚）",
				name, after[name], want)
		}
	}
}

// U5（08 §0.1 / §2.6-3）：解绑他人/不存在 → 404 同形，且不触发清理。
func TestUnbindCrossUserIs404(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	actorB := w3bStudent(w3bUserB)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "u5_owner")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)

	crossUser := w3bWantProblem(t, env.service.Unbind(env.ctx, actorB, created.Account.ID), 404, problem.NotFound)
	missing := w3bWantProblem(t, env.service.Unbind(env.ctx, actorB, w3bMissingAcct), 404, problem.NotFound)
	if crossUser.Detail != missing.Detail {
		t.Fatalf("越权与不存在的 detail 不同形：%q vs %q", crossUser.Detail, missing.Detail)
	}
	if env.purger.calls != 0 {
		t.Fatalf("越权/不存在的解绑触发 purger %d 次（%v），want 0", env.purger.calls, env.purger.seen)
	}

	// 数据零副作用：owner 的绑定、同步态、五类数据原样保留；other 没有任何落库。
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "u5_owner" || row.Version != 1 {
		t.Fatalf("越权解绑后 owner 绑定被改动: %+v", row)
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.sync_states WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("越权解绑后 owner sync_states 行数 = %d，want 1", got)
	}
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("越权解绑后 owner ojdata %s = %d，want 1", name, n)
		}
	}
	if got := w3bCount(t, env,
		`SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1`,
		uuid.MustParse(w3bUserB)); got != 0 {
		t.Fatalf("越权解绑后 other 绑定行数 = %d，want 0", got)
	}
}
