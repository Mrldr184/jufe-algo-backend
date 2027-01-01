//go:build integration

package app_test

// 解绑（《用户与登录》；《数据长什么样》）：同事务清 ojdata 事实与绑定/同步态/插件表；
// 重复解绑 404 幂等；purger 失败整体回滚；越权/不存在 404 同形且不触发清理。

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

func w3uService(t *testing.T, env *w3bEnv, purger app.DataPurger) *app.Service {
	t.Helper()
	return w3bReopenService(t, env, purger, nil, nil)
}

type w3uPurger struct {
	pool      *pgxpool.Pool
	failAfter bool
	calls     int
	seen      []string
}

var w3uPurgeStatements = []string{
	"DELETE FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.platform_snapshots WHERE user_id = $1 AND platform = $2",
	`DELETE FROM ojdata.contest_participations p USING ojdata.contests c
     WHERE p.contest_id = c.id AND p.user_id = $1 AND c.platform = $2`,
}

func (p *w3uPurger) PurgePlatformData(ctx context.Context, userID, platform string) (int64, error) {
	p.calls++
	p.seen = append(p.seen, userID+"/"+platform)
	uid := uuid.MustParse(userID)
	exec := func(statement string) (int64, error) {
		if ambient, ok := tx.FromContext(ctx); ok {
			tag, err := ambient.Exec(ctx, statement, uid, platform)
			return tag.RowsAffected(), err
		}
		tag, err := p.pool.Exec(ctx, statement, uid, platform)
		return tag.RowsAffected(), err
	}
	var submissions int64
	for index, statement := range w3uPurgeStatements {
		affected, err := exec(statement)
		if err != nil {
			return 0, err
		}
		if index == 0 {
			submissions = affected
		}
	}
	if p.failAfter {
		return 0, errors.New("w3uPurger: 模拟清理失败")
	}
	return submissions, nil
}

func w3uCounts(t *testing.T, env *w3bEnv, userID, platform string, queries map[string]string) map[string]int {
	t.Helper()
	uid := uuid.MustParse(userID)
	counts := make(map[string]int, len(queries))
	for name, query := range queries {
		var n int
		if err := env.pool.QueryRow(env.ctx, query, uid, platform).Scan(&n); err != nil {
			t.Fatalf("统计 %s 失败: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

func w3uOJDCounts(t *testing.T, env *w3bEnv, userID, platform string) map[string]int {
	t.Helper()
	return w3uCounts(t, env, userID, platform, map[string]string{
		"submissions":    "SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
		"snapshots":      "SELECT count(*) FROM ojdata.platform_snapshots WHERE user_id = $1 AND platform = $2",
		"participations": "SELECT count(*) FROM ojdata.contest_participations p JOIN ojdata.contests c ON c.id = p.contest_id WHERE p.user_id = $1 AND c.platform = $2",
	})
}

func w3uPluginCounts(t *testing.T, env *w3bEnv, userID, platform string) map[string]int {
	t.Helper()
	return w3uCounts(t, env, userID, platform, map[string]string{
		"authorizations": "SELECT count(*) FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2",
		"sessions":       "SELECT count(*) FROM oj.plugin_sync_sessions WHERE user_id = $1 AND platform = $2",
		"runs":           "SELECT count(*) FROM oj.plugin_sync_runs WHERE user_id = $1 AND platform = $2",
		"pages":          "SELECT count(*) FROM oj.plugin_sync_pages p JOIN oj.plugin_sync_runs r ON r.id = p.run_id WHERE r.user_id = $1 AND r.platform = $2",
	})
}

func w3uWantCounts(t *testing.T, label, userID, platform string, counts map[string]int, want int) {
	t.Helper()
	for name, n := range counts {
		if n != want {
			t.Fatalf("%s %s（%s/%s）= %d, want %d", label, name, userID, platform, n, want)
		}
	}
}

func w3uSeedContest(t *testing.T, env *w3bEnv, platform string) string {
	t.Helper()
	contestID := uuid.NewString()
	w3bExec(t, env, `INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at)
        VALUES ($1, $2, $3, 'W3U', now(), now())`, uuid.MustParse(contestID), platform, "w3u-"+contestID)
	return contestID
}

func w3uSeedOJD(t *testing.T, env *w3bEnv, userID, platform, contestID string) {
	t.Helper()
	uid := uuid.MustParse(userID)
	w3bExec(t, env, `INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
        VALUES ($1, $2, $3, $4, 'u-1', 'U1', 'AC', 'Go', now())`,
		uuid.New(), uid, platform, "w3u-"+uuid.NewString())
	w3bExec(t, env, `INSERT INTO ojdata.platform_snapshots (user_id, platform, observed_at, total_ac, ac_submits, total_submits)
        VALUES ($1, $2, now(), 1, 1, 1)`, uid, platform)
	w3bExec(t, env, `INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
        VALUES ($1, $2, 1, 1, 1)`, uuid.MustParse(contestID), uid)
}

func w3uSeedPlugin(t *testing.T, env *w3bEnv, userID, platform string) {
	t.Helper()
	authID, sessionID, suffix := uuid.NewString(), uuid.NewString(), uuid.NewString()
	uid := uuid.MustParse(userID)
	w3bExec(t, env, `INSERT INTO oj.plugin_authorizations
            (id, user_id, platform, status, token_hash, scope, expires_at)
        VALUES ($1, $2, $3, 'ACTIVE', $4, 'oj.sync', now() + interval '90 days')`,
		uuid.MustParse(authID), uid, platform, "w3u-token-"+suffix)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_sessions
            (id, authorization_id, user_id, platform, token_hash, request_id_hash, status, expected_page, per_page, expires_at)
        VALUES ($1, $2, $3, $4, $5, $6, 'ACTIVE', 0, 20, now() + interval '30 minutes')`,
		uuid.MustParse(sessionID), uuid.MustParse(authID), uid, platform, "w3u-session-"+suffix, "w3u-request-"+suffix)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_runs (id, authorization_id, user_id, platform, status)
        VALUES ($1, $2, $3, $4, 'RUNNING')`, uuid.MustParse(sessionID), uuid.MustParse(authID), uid, platform)
	w3bExec(t, env, `INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest, records_count)
        VALUES ($1, 0, 0, $2, 20)`, uuid.MustParse(sessionID), "w3u-digest-"+suffix)
}

func TestUnbindPurgesOJDData(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA, actorB := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	cfA := w3bCreate(t, env, actorA, "CODEFORCES", "u1_a_cf")
	w3bSeedPluginAccount(t, env, w3bUserA, "ATCODER", "u1_a_at")
	w3bCreate(t, env, actorB, "CODEFORCES", "u1_b_cf")
	cfContest, atContest := w3uSeedContest(t, env, "CODEFORCES"), w3uSeedContest(t, env, "ATCODER")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", cfContest)
	w3uSeedOJD(t, env, w3bUserA, "ATCODER", atContest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", cfContest)

	if err := service.Unbind(env.ctx, actorA, cfA.Account.ID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != w3bUserA+"/CODEFORCES" {
		t.Fatalf("purger calls/args = %d/%v, want only (userA, CODEFORCES)", purger.calls, purger.seen)
	}
	w3uWantCounts(t, "解绑后 ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 0)
	w3uWantCounts(t, "解绑后 ojdata", w3bUserA, "ATCODER", w3uOJDCounts(t, env, w3bUserA, "ATCODER"), 1)
	w3uWantCounts(t, "解绑后 ojdata", w3bUserB, "CODEFORCES", w3uOJDCounts(t, env, w3bUserB, "CODEFORCES"), 1)
	if w3bCountAccount(t, env, w3bUserA, "CODEFORCES") != 0 || w3bCountState(t, env, w3bUserA, "CODEFORCES") != 0 ||
		w3bCountUserAccounts(t, env, w3bUserA) != 1 || w3bCountUserAccounts(t, env, w3bUserB) != 1 {
		t.Fatal("解绑后目标绑定/同步态必须清空，其他绑定保留")
	}
}

func TestUnbindDeletesAccountState(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA, actorB := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	created := w3bSeedPluginAccount(t, env, w3bUserA, "LUOGU", "u2_a_luogu")
	w3bSeedPluginAccount(t, env, w3bUserA, "QOJ", "u2_a_qoj")
	w3bSeedPluginAccount(t, env, actorB.UserID, "LUOGU", "u2_b_luogu")
	luoguContest := w3uSeedContest(t, env, "LUOGU")
	w3uSeedOJD(t, env, w3bUserA, "LUOGU", luoguContest)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")
	w3uSeedPlugin(t, env, w3bUserA, "QOJ")
	w3uSeedPlugin(t, env, w3bUserB, "LUOGU")

	if err := service.Unbind(env.ctx, actorA, created.ID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d, want 1", purger.calls)
	}
	if w3bCountAccount(t, env, w3bUserA, "LUOGU") != 0 || w3bCountState(t, env, w3bUserA, "LUOGU") != 0 {
		t.Fatal("解绑后 userA/LUOGU 账号与同步态必须清空")
	}
	w3uWantCounts(t, "解绑后 ojdata", w3bUserA, "LUOGU", w3uOJDCounts(t, env, w3bUserA, "LUOGU"), 0)
	w3uWantCounts(t, "解绑后 oj.plugin_*", w3bUserA, "LUOGU", w3uPluginCounts(t, env, w3bUserA, "LUOGU"), 0)
	w3uWantCounts(t, "解绑后 oj.plugin_*", w3bUserA, "QOJ", w3uPluginCounts(t, env, w3bUserA, "QOJ"), 1)
	w3uWantCounts(t, "解绑后 oj.plugin_*", w3bUserB, "LUOGU", w3uPluginCounts(t, env, w3bUserB, "LUOGU"), 1)
	if w3bCountUserAccounts(t, env, w3bUserA) != 1 || w3bCountUserAccounts(t, env, w3bUserB) != 1 {
		t.Fatal("平台范围外与其他用户的绑定必须保留")
	}
}

func TestUnbindIsIdempotent(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actorA, actorB := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "u3_owner")
	w3bCreate(t, env, actorB, "CODEFORCES", "u3_control")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", contest)
	if err := service.Unbind(env.ctx, actorA, created.Account.ID); err != nil || purger.calls != 1 {
		t.Fatalf("首次 Unbind err=%v calls=%d, want nil/1", err, purger.calls)
	}
	payload := w3bWantProblem(t, service.Unbind(env.ctx, actorA, created.Account.ID), 404, problem.NotFound)
	if payload.Detail == "" || purger.calls != 1 {
		t.Fatalf("重复解绑 detail=%q calls=%d, want non-empty detail and purger still 1", payload.Detail, purger.calls)
	}
	w3uWantCounts(t, "重复解绑后 ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 0)
	if w3bCountAccount(t, env, w3bUserA, "CODEFORCES") != 0 || w3bCountState(t, env, w3bUserA, "CODEFORCES") != 0 {
		t.Fatal("重复解绑后目标绑定/同步态应为 0")
	}
	w3uWantCounts(t, "重复解绑后 ojdata", w3bUserB, "CODEFORCES", w3uOJDCounts(t, env, w3bUserB, "CODEFORCES"), 1)
	if w3bCountUserAccounts(t, env, w3bUserB) != 1 {
		t.Fatal("对照 user 绑定必须保留")
	}
}

func TestUnbindRollsBackOnPurgerFailure(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool, failAfter: true}
	service := w3uService(t, env, purger)
	actor := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actor, "CODEFORCES", "u4_owner")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	before := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	w3uWantCounts(t, "夹具 ojdata", w3bUserA, "CODEFORCES", before, 1)
	err := service.Unbind(env.ctx, actor, created.Account.ID)
	if err == nil {
		t.Fatal("purger 失败时 Unbind 必须返回错误")
	}
	if payload := problem.FromError(err); payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("清理失败映射 = %d/%s, want 5xx", payload.Status, payload.Code)
	}
	if purger.calls != 1 || w3bCountAccount(t, env, w3bUserA, "CODEFORCES") != 1 ||
		w3bCountState(t, env, w3bUserA, "CODEFORCES") != 1 {
		t.Fatal("回滚后绑定/同步态必须保留")
	}
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "u4_owner" || row.Version != 1 {
		t.Fatalf("回滚后绑定行被改动: %+v", row)
	}
	after := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	for name, want := range before {
		if after[name] != want {
			t.Fatalf("回滚后 ojdata %s = %d, want %d", name, after[name], want)
		}
	}
}

func TestUnbindCrossUserIs404(t *testing.T) {
	env := w3bOpen(t)
	actorA, actorB := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "u5_owner")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	crossUser := w3bWantProblem(t, env.service.Unbind(env.ctx, actorB, created.Account.ID), 404, problem.NotFound)
	missing := w3bWantProblem(t, env.service.Unbind(env.ctx, actorB, w3bMissingAcct), 404, problem.NotFound)
	if crossUser.Detail != missing.Detail || env.purger.calls != 0 {
		t.Fatalf("detail cross/missing=%q/%q purger=%d, want same and 0", crossUser.Detail, missing.Detail, env.purger.calls)
	}
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "u5_owner" || row.Version != 1 {
		t.Fatalf("越权解绑后 owner 绑定被改动: %+v", row)
	}
	if w3bCountState(t, env, w3bUserA, "CODEFORCES") != 1 || w3bCountUserAccounts(t, env, w3bUserB) != 0 {
		t.Fatal("越权解绑不得改动任何落库状态")
	}
	w3uWantCounts(t, "越权解绑后 ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 1)
}
