//go:build integration

package app_test

// 异号换绑清理（《用户与登录》；《数据长什么样》）：同事务按 (user, platform) 清 OJD 3 类事实、
// 不动其他范围与插件表、审计真实删除条数；换绑推进版本并补投 BIND；同号刷新不清事实；
// purger 在事务内 DELETE 后报错必须整体回滚。

import (
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

func w3rService(t *testing.T, env *w3bEnv, purger app.DataPurger,
	enqueuer app.BindSyncEnqueuer, writer app.AuditWriter) *app.Service {
	t.Helper()
	return w3bReopenService(t, env, purger, enqueuer, writer)
}

func w3rSyncState(t *testing.T, env *w3bEnv, userID, platform string) (checkpoint string, pending bool) {
	t.Helper()
	if err := env.pool.QueryRow(env.ctx, `SELECT checkpoint, pending_full_sync FROM oj.sync_states
		WHERE user_id = $1 AND platform = $2`, uuid.MustParse(userID), platform).Scan(&checkpoint, &pending); err != nil {
		t.Fatalf("读取 sync state 失败: %v", err)
	}
	return checkpoint, pending
}

func w3rPrepareSync(t *testing.T, env *w3bEnv, userID, platform, checkpoint string) {
	t.Helper()
	w3bExec(t, env, `UPDATE oj.sync_states SET checkpoint = $3, pending_full_sync = false
		WHERE user_id = $1 AND platform = $2`, uuid.MustParse(userID), platform, checkpoint)
}

func TestIntegrationRebindDifferentHandlePurgesOldFacts(t *testing.T) {
	env := w3bOpen(t)
	actorA, actorB := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	cfA := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_old")
	w3bSeedPluginAccount(t, env, w3bUserA, "ATCODER", "w3r_at")
	w3bCreate(t, env, actorB, "CODEFORCES", "w3r_other")

	cfContest, atContest := w3uSeedContest(t, env, "CODEFORCES"), w3uSeedContest(t, env, "ATCODER")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", cfContest)
	w3bExec(t, env, `INSERT INTO ojdata.submissions
		(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
		VALUES ($1, $2, 'CODEFORCES', $3, 'u-2', 'U2', 'AC', 'Go', now())`,
		uuid.New(), uuid.MustParse(w3bUserA), "w3r-extra-"+uuid.NewString())
	w3uSeedOJD(t, env, w3bUserA, "ATCODER", atContest)
	w3uSeedOJD(t, env, w3bUserB, "CODEFORCES", cfContest)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")
	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "cf-checkpoint")

	purger, bindSync, writer := &w3uPurger{pool: env.pool}, &w3bBindSync{}, &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)
	view, err := service.Rebind(env.ctx, actorA, cfA.Account.ID, "w3r_new")
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != w3bUserA+"/CODEFORCES" || bindSync.countCalls() != 1 {
		t.Fatalf("purger=%d/%v enqueue=%d, want only (userA,CF) and 1 BIND", purger.calls, purger.seen, bindSync.countCalls())
	}
	w3uWantCounts(t, "换绑后 ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 0)
	w3uWantCounts(t, "换绑后 ojdata", w3bUserA, "ATCODER", w3uOJDCounts(t, env, w3bUserA, "ATCODER"), 1)
	w3uWantCounts(t, "换绑后 ojdata", w3bUserB, "CODEFORCES", w3uOJDCounts(t, env, w3bUserB, "CODEFORCES"), 1)
	w3uWantCounts(t, "换绑后 oj.plugin_*", w3bUserA, "LUOGU", w3uPluginCounts(t, env, w3bUserA, "LUOGU"), 1)
	if row := w3bLoadAccount(t, env, cfA.Account.ID); row.Username != "w3r_new" || row.Version != 2 {
		t.Fatalf("换绑后绑定行 = %+v, want w3r_new/v2", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "" || !pending {
		t.Fatalf("换绑后 sync state = %q/%v, want \"\"/true", checkpoint, pending)
	}
	if view.Account.Username != "w3r_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("Rebind view = %+v, want w3r_new/v2", view.Account)
	}
	entry := writer.Single(t)
	if entry.Action != "oj.binding.rebind" || entry.TargetType != "oj_account" || entry.TargetID != cfA.Account.ID {
		t.Fatalf("审计 target = %s/%s/%s, want oj.binding.rebind/oj_account/%s", entry.Action, entry.TargetType, entry.TargetID, cfA.Account.ID)
	}
	detail := entryDetail(t, entry)
	if detail["platform"] != "CODEFORCES" || detail["old_handle"] != "w3r_old" ||
		detail["new_handle"] != "w3r_new" || detail["deleted_submissions"] != float64(2) {
		t.Fatalf("detail = %+v, want CODEFORCES w3r_old -> w3r_new with 2 deletions", detail)
	}
}

func TestIntegrationRebindSameHandleKeepsFacts(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_same")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", w3uSeedContest(t, env, "CODEFORCES"))
	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "same-checkpoint")
	purger, bindSync, writer := &w3uPurger{pool: env.pool}, &w3bBindSync{}, &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)
	if _, err := service.Rebind(env.ctx, actorA, created.Account.ID, "w3r_same"); err != nil {
		t.Fatalf("Rebind(same handle): %v", err)
	}
	if purger.calls != 0 {
		t.Fatalf("同号换绑清理了 %d 次, want 0", purger.calls)
	}
	w3uWantCounts(t, "同号换绑后 ojdata", w3bUserA, "CODEFORCES", w3uOJDCounts(t, env, w3bUserA, "CODEFORCES"), 1)
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "w3r_same" || row.Version != 2 {
		t.Fatalf("同号换绑后绑定行 = %+v, want w3r_same/v2", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "" || !pending || bindSync.countCalls() != 1 {
		t.Fatalf("sync state=%q/%v enqueue=%d, want \"\"/true and 1", checkpoint, pending, bindSync.countCalls())
	}
	if detail := entryDetail(t, writer.Single(t)); detail["deleted_submissions"] != float64(0) {
		t.Fatalf("deleted_submissions = %v, want 0", detail["deleted_submissions"])
	}
}

func TestIntegrationRebindRollsBackOnPurgeFailure(t *testing.T) {
	env := w3bOpen(t)
	actorA := w3bStudent(w3bUserA)
	created := w3bCreate(t, env, actorA, "CODEFORCES", "w3r_roll_old")
	w3uSeedOJD(t, env, w3bUserA, "CODEFORCES", w3uSeedContest(t, env, "CODEFORCES"))
	w3rPrepareSync(t, env, w3bUserA, "CODEFORCES", "rollback-checkpoint")
	before := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	purger, bindSync, writer := &w3uPurger{pool: env.pool, failAfter: true}, &w3bBindSync{}, &recordingAuditWriter{}
	service := w3rService(t, env, purger, bindSync, writer)
	_, err := service.Rebind(env.ctx, actorA, created.Account.ID, "w3r_roll_new")
	if err == nil {
		t.Fatal("purger 失败时 Rebind 必须返回错误")
	}
	if payload := problem.FromError(err); payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("清理失败映射 = %d/%s, want 5xx", payload.Status, payload.Code)
	}
	if purger.calls != 1 {
		t.Fatalf("purger calls = %d, want 1", purger.calls)
	}
	if row := w3bLoadAccount(t, env, created.Account.ID); row.Username != "w3r_roll_old" || row.Version != 1 {
		t.Fatalf("回滚后绑定行 = %+v, want w3r_roll_old/v1", row)
	}
	if checkpoint, pending := w3rSyncState(t, env, w3bUserA, "CODEFORCES"); checkpoint != "rollback-checkpoint" || pending || bindSync.countCalls() != 0 || writer.Len() != 0 {
		t.Fatalf("回滚后 sync=%q/%v enqueue=%d audit=%d, want rollback-checkpoint/false/0/0",
			checkpoint, pending, bindSync.countCalls(), writer.Len())
	}
	after := w3uOJDCounts(t, env, w3bUserA, "CODEFORCES")
	for name, want := range before {
		if after[name] != want {
			t.Fatalf("回滚后 ojdata %s = %d, want %d", name, after[name], want)
		}
	}
}
