//go:build integration

package app_test

// W3 第二批独立测试 · 异号换绑清理（08 §2.6-2；07 §3.5/§3.6）。
//
// 口径（与 L2 对应，这里用真 PG 证明范围与事务）：
//   R1 换成不同 handle：同一事务按 (user, platform) 清 OJD 3 类事实；
//      其它平台 / 其它用户 / 插件授权/会话/运行/回执一行不动；审计记录删除条数；
//      随后 binding_version+1、pending_full_sync=true、BIND 补投一次；
//   R2 换成同一 handle：刷新，不动事实；仍版本+1、全量重抓、审计 deleted_submissions=0；
//   R3 purger 在事务里先 DELETE 再报错：整体回滚（DELETE 也要回滚），handle/版本/审计/
//      补投都不留痕。
//
// 装配说明：复用 w3_binding_integration_test.go 的 w3bOpen/计数/断言夹具与
// w3_unbind_integration_test.go 的 w3uPurger（从 ctx 取 ambient tx，与真实 OJD
// 适配器同形）；本文件只补一个可注入 audit writer 与 enqueuer 的 service 构造。
//
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每个用例自建 algo_test_* 库并 DROP。

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
)

// w3rService rebuilds the binding use case over the SAME scratch database with caller
// supplied purger / enqueuer / audit writer (w3bOpen hard-wires the recording fakes).
func w3rService(t *testing.T, env *w3bEnv, purger app.DataPurger,
	enqueuer app.BindSyncEnqueuer, writer app.AuditWriter) *app.Service {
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
	return app.NewService(accounts, database, env.clock, &w3bIDs{}, purger, enqueuer, writer, nil)
}

// w3rSyncState reads the checkpoint/pending_full_sync of one binding.
func w3rSyncState(t *testing.T, env *w3bEnv, userID, platform string) (checkpoint string, pending bool) {
	t.Helper()
	var got string
	var pendingFull bool
	if err := env.pool.QueryRow(env.ctx, `
		SELECT checkpoint, pending_full_sync FROM oj.sync_states
		WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform).Scan(&got, &pendingFull); err != nil {
		t.Fatalf("读取 sync state 失败: %v", err)
	}
	return got, pendingFull
}

// w3rPrepareSync makes the rebind enrolment observable: checkpoint has a value and
// pending_full_sync is false beforehand.
func w3rPrepareSync(t *testing.T, env *w3bEnv, userID, platform, checkpoint string) {
	t.Helper()
	w3bExec(t, env, `
		UPDATE oj.sync_states SET checkpoint = $3, pending_full_sync = false
		WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform, checkpoint)
}

// R1（08 §2.6-2）：异号换绑清旧账号事实，且只清 (user, platform)。
func TestIntegrationRebindDifferentHandlePurgesOldFacts(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	actorB := w3bStudent(w3bUserB)
	cfA := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_old")
	w3bCreate(t, env, actorA, "ATCODER", "w3r_at")
	w3bCreate(t, env, actorB, "CODEFORCES", "w3r_other")

	cfContest := w3uSeedContest(t, env, "CODEFORCES")
	atContest := w3uSeedContest(t, env, "ATCODER")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", cfContest)
	// 第二条提交：审计的 deleted_submissions 必须是真实删除条数，而不是「有就报 1」。
	w3bExec(t, env, `INSERT INTO ojdata.submissions
		(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
		VALUES ($1, $2, 'CODEFORCES', $3, 'u-2', 'U2', 'AC', 'Go', now())`,
		uuid.New(), uuid.MustParse(w3bUserA), "w3r-extra-"+uuid.NewString())
	w3uSeedOJD(t, env, w3bUserA, "ATCODER", atContest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", cfContest)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")

	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "cf-checkpoint")
	purger := &w3uPurger{pool: env.pool}
	bindSync := &w3bBindSync{}
	writer := &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)

	view, err := service.Rebind(env.ctx, actorA, cfA.Account.ID, "w3r_new")
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != w3bUserA+"/CODEFORCES" {
		t.Fatalf("purger calls/args = %d/%v，want 1 次且仅 (userA, CODEFORCES)", purger.calls, purger.seen)
	}
	if bindSync.countCalls() != 1 {
		t.Fatalf("BIND 入队次数 = %d，want 1（新 handle 立即全量重抓）", bindSync.countCalls())
	}

	// 目标 (userA, CODEFORCES)：3 类事实全清。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "CODEFORCES") {
		if n != 0 {
			t.Fatalf("换绑后 ojdata %s（userA/CF）= %d，want 0", name, n)
		}
	}
	// 同 user 另一平台 / 另一 user 同平台：一行不动。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "ATCODER") {
		if n != 1 {
			t.Fatalf("换绑 userA/CF 后 ojdata %s（userA/AT）= %d，want 1（平台范围外不得清理）", name, n)
		}
	}
	for name, n := range w3uOJDCounts(t, env, w3bUserB, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("换绑 userA/CF 后 ojdata %s（userB/CF）= %d，want 1（其他用户不得清理）", name, n)
		}
	}
	// 插件四表不动（换绑不清插件授权/会话/运行/回执，08 §2.6-2/3）。
	for name, n := range w3uPluginCounts(t, env, w3bUserA, "LUOGU") {
		if n != 1 {
			t.Fatalf("换绑后 oj.plugin_* %s（userA/LUOGU）= %d，want 1（换绑不清插件数据）", name, n)
		}
	}

	// 绑定行与同步态：handle/版本推进；checkpoint 清空、pending_full_sync=true。
	if row := w3bLoadAccount(t, env, cfA.Account.ID); row.Username != "w3r_new" || row.Version != 2 {
		t.Fatalf("换绑后绑定行 = %+v，want username=w3r_new/version=2", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "" || !pending {
		t.Fatalf("换绑后 sync state = checkpoint %q/pending %v，want \"\"/true", checkpoint, pending)
	}
	if view.Account.Username != "w3r_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("Rebind view = %+v，want w3r_new/version=2", view.Account)
	}

	// 审计：一条换绑行，deleted_submissions 是真实删除的提交条数。
	// 归属字段（actor/request_id）由 L2 audit_test.go 钉住；这里只断言与本用例相关的
	// target + detail，避免把另一个用例的 actor 常量绑进来。
	entry := writer.single(t)
	if entry.Action != "oj.binding.rebind" || entry.TargetType != "oj_account" ||
		entry.TargetID != cfA.Account.ID {
		t.Fatalf("审计 target = %s/%s/%s，want oj.binding.rebind/oj_account/%s",
			entry.Action, entry.TargetType, entry.TargetID, cfA.Account.ID)
	}
	detail := entryDetail(t, entry)
	if detail["platform"] != "CODEFORCES" || detail["old_handle"] != "w3r_old" ||
		detail["new_handle"] != "w3r_new" {
		t.Fatalf("detail = %+v，want CODEFORCES w3r_old -> w3r_new", detail)
	}
	if detail["deleted_submissions"] != float64(2) {
		t.Fatalf("deleted_submissions = %v，want 2（旧账号的两条提交被删除）", detail["deleted_submissions"])
	}
}

// R2（08 §2.6-2）：同号换绑是刷新，事实保留、仍版本+1 与全量重抓。
func TestIntegrationRebindSameHandleKeepsFacts(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_same")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "same-checkpoint")

	purger := &w3uPurger{pool: env.pool}
	bindSync := &w3bBindSync{}
	writer := &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)

	if _, err := service.Rebind(env.ctx, actorA, created.Account.ID, "w3r_same"); err != nil {
		t.Fatalf("Rebind(same handle): %v", err)
	}
	if purger.calls != 0 {
		t.Fatalf("同号换绑清理了 %d 次（%v），want 0", purger.calls, purger.seen)
	}
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("同号换绑后 ojdata %s = %d，want 1（刷新不得删事实）", name, n)
		}
	}
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "w3r_same" || row.Version != 2 {
		t.Fatalf("同号换绑后绑定行 = %+v，want w3r_same/version=2", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "" || !pending {
		t.Fatalf("同号换绑后 sync state = checkpoint %q/pending %v，want \"\"/true（仍全量重抓）", checkpoint, pending)
	}
	if bindSync.countCalls() != 1 {
		t.Fatalf("同号换绑 BIND 入队次数 = %d，want 1", bindSync.countCalls())
	}
	detail := entryDetail(t, writer.single(t))
	if detail["deleted_submissions"] != float64(0) {
		t.Fatalf("同号换绑 deleted_submissions = %v，want 0", detail["deleted_submissions"])
	}
}

// R3（08 §2.6-2）：清理失败整体回滚——purger 已在事务内执行 DELETE 也必须回滚。
func TestIntegrationRebindRollsBackOnPurgeFailure(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_roll_old")
	contest := w3uSeedContest(t, env, "CODEFORCES")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", contest)
	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "rollback-checkpoint")
	before := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")

	purger := &w3uPurger{pool: env.pool, failAfter: true}
	bindSync := &w3bBindSync{}
	writer := &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)

	_, err := service.Rebind(env.ctx, actorA, created.Account.ID, "w3r_roll_new")
	if err == nil {
		t.Fatalf("purger 失败时 Rebind 必须返回错误")
	}
	if payload := problem.FromError(err); payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("清理失败的 HTTP 映射 = %d/%s，want 5xx（detail=%q）",
			payload.Status, payload.Code, payload.Detail)
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d，want 1", purger.calls)
	}

	// 绑定/同步态/补投与审计都不留痕。
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "w3r_roll_old" || row.Version != 1 {
		t.Fatalf("回滚后绑定行 = %+v，want w3r_roll_old/version=1", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "rollback-checkpoint" || pending {
		t.Fatalf("回滚后 sync state = checkpoint %q/pending %v，want rollback-checkpoint/false", checkpoint, pending)
	}
	if bindSync.countCalls() != 0 {
		t.Fatalf("回滚后 BIND 入队次数 = %d，want 0", bindSync.countCalls())
	}
	if len(writer.entries) != 0 {
		t.Fatalf("回滚后写了 %d 条审计，want 0", len(writer.entries))
	}
	// purger 已在事务内执行全部 DELETE：整体回滚后逐表计数必须与换绑前一致。
	after := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	for name, want := range before {
		if after[name] != want {
			t.Fatalf("回滚后 ojdata %s = %d，want %d（purger 已执行的 DELETE 也必须回滚）",
				name, after[name], want)
		}
	}
}
