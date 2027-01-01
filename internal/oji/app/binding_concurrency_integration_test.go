//go:build integration

package app_test

// 绑定/换绑/解绑的并发与事务边界（《用户与登录》）。复用同包 w3b/w3u 夹具。

import (
	"sync"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TestW3CConcurrentCreateDifferentHandles: 同 user 并发绑同平台的两个不同 username，
// 数据库唯一键兜底，输家 409 ALREADY_EXISTS，账户/同步态各 1 行。
func TestW3CConcurrentCreateDifferentHandles(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	usernames := []string{"w3c_create_alpha", "w3c_create_beta"}
	type result struct {
		view app.BindingView
		err  error
	}
	results := make([]result, len(usernames))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for index := range usernames {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i].view, results[i].err = env.service.Create(env.ctx, actor, "CODEFORCES", usernames[i])
		}(index)
	}
	close(start)
	wg.Wait()
	successes := 0
	for index := range results {
		if results[index].err == nil {
			successes++
			if results[index].view.Account.Username != usernames[index] {
				t.Fatalf("成功返回 username = %q, want %q", results[index].view.Account.Username, usernames[index])
			}
			continue
		}
		w3bWantProblem(t, results[index].err, 409, problem.AlreadyExists)
	}
	if successes != 1 || w3bCountUserAccounts(t, env, w3bUserA) != 1 || w3bCountUserStates(t, env, w3bUserA) != 1 {
		t.Fatalf("successes=%d accounts=%d states=%d, want 1/1/1",
			successes, w3bCountUserAccounts(t, env, w3bUserA), w3bCountUserStates(t, env, w3bUserA))
	}
}

// TestW3CConcurrentRebindConflict: 两用户并发换绑同名，唯一键兜底一处成功一处 409；
// 赢家 v2 + pending，输家与双方行数不变。
func TestW3CConcurrentRebindConflict(t *testing.T) {
	env := w3bOpen(t)
	alice, bob := w3bStudent(w3bUserA), w3bStudent(w3bUserB)
	aliceView := w3bCreate(t, env, alice, "CODEFORCES", "w3c_alice_old")
	bobView := w3bCreate(t, env, bob, "CODEFORCES", "w3c_bob_old")
	const target = "w3c_shared_handle"
	type result struct {
		view app.BindingView
		err  error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	actors := []struct {
		actor    authz.Principal
		account  string
		username string
	}{
		{actor: alice, account: aliceView.Account.ID, username: target},
		{actor: bob, account: bobView.Account.ID, username: target},
	}
	for index := range actors {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i].view, results[i].err = env.service.Rebind(env.ctx, actors[i].actor, actors[i].account, actors[i].username)
		}(index)
	}
	close(start)
	wg.Wait()
	winner := -1
	for index := range results {
		if results[index].err == nil {
			if winner >= 0 {
				t.Fatal("并发换绑出现两个赢家")
			}
			winner = index
			if results[index].view.Account.BindingVersion != 2 || !results[index].view.State.PendingFullSync {
				t.Fatalf("赢家 = %+v, want version 2 + pending", results[index].view)
			}
			continue
		}
		w3bWantProblem(t, results[index].err, 409, problem.AlreadyExists)
	}
	if winner < 0 {
		t.Fatal("并发换绑没有任何一方成功")
	}
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.platform_accounts WHERE platform = 'CODEFORCES' AND lower(username) = $1", target); got != 1 {
		t.Fatalf("(CODEFORCES, lower(target)) 行数 = %d, want 1", got)
	}
	aliceRow, bobRow := w3bLoadAccount(t, env, aliceView.Account.ID), w3bLoadAccount(t, env, bobView.Account.ID)
	if winner == 0 {
		if aliceRow.Username != target || aliceRow.Version != 2 || bobRow.Username != "w3c_bob_old" || bobRow.Version != 1 {
			t.Fatalf("winner alice rows = %+v / %+v, want target/v2 and unchanged bob", aliceRow, bobRow)
		}
	} else if bobRow.Username != target || bobRow.Version != 2 || aliceRow.Username != "w3c_alice_old" || aliceRow.Version != 1 {
		t.Fatalf("winner bob rows = %+v / %+v, want target/v2 and unchanged alice", bobRow, aliceRow)
	}
}

// TestW3CUnbindRollsBackOnPluginDeleteFailure: purger → 插件四表 → 绑定/同步态；
// 触发器让删 plugin_sync_pages 失败，整个 WithTx 必须回滚（含 OJD 与插件表）。
func TestW3CUnbindRollsBackOnPluginDeleteFailure(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actor := w3bStudent(w3bUserA)
	created := w3bSeedPluginAccount(t, env, w3bUserA, "LUOGU", "w3c_unbind_owner")
	w3uSeedOJD(t, env, w3bUserA, "LUOGU", w3uSeedContest(t, env, "LUOGU"))
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")
	w3bExec(t, env, "CREATE OR REPLACE FUNCTION w3c_fail_page_delete() RETURNS trigger LANGUAGE plpgsql AS $$ "+
		"BEGIN RAISE EXCEPTION 'w3c: forced plugin page delete failure'; END $$")
	w3bExec(t, env, "CREATE TRIGGER w3c_fail_page_delete BEFORE DELETE ON oj.plugin_sync_pages "+
		"FOR EACH ROW EXECUTE FUNCTION w3c_fail_page_delete()")

	err := service.Unbind(env.ctx, actor, created.ID)
	if err == nil {
		t.Fatal("插件表删除失败时 Unbind 必须返回错误")
	}
	if payload := problem.FromError(err); payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("删除失败映射 = %d/%s, want 5xx", payload.Status, payload.Code)
	}
	if purger.calls != 1 || w3bCountUserAccounts(t, env, w3bUserA) != 1 || w3bCountUserStates(t, env, w3bUserA) != 1 {
		t.Fatalf("purger=%d accounts=%d states=%d, want 1/1/1 after rollback",
			purger.calls, w3bCountUserAccounts(t, env, w3bUserA), w3bCountUserStates(t, env, w3bUserA))
	}
	w3uWantCounts(t, "回滚后 ojdata", w3bUserA, "LUOGU", w3uOJDCounts(t, env, w3bUserA, "LUOGU"), 1)
	w3uWantCounts(t, "回滚后 oj.plugin_*", w3bUserA, "LUOGU", w3uPluginCounts(t, env, w3bUserA, "LUOGU"), 1)
}
