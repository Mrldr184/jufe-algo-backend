//go:build integration

package app_test

// W3 独立测试（第二段）· 绑定/换绑/解绑的并发与事务边界（08 §2.6；I-169/I-170）。
//
// 复用同包 w3_binding_integration_test.go 的 w3bOpen/w3bCreate/w3bWantProblem 与
// w3_unbind_integration_test.go 的 purger/种子/计数夹具（只新增文件，不改既有测试）。
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration，自建 algo_test_* 库并 DROP。

import (
	"sync"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TestW3CConcurrentCreateDifferentHandles（08 §2.6-1；07 uq_platform_accounts_user_platform）
//
// 同一 user 同时绑定同一平台的两个不同 username：先查后写都过，真正兜底的是
// 数据库唯一键。输家必须是 409 ALREADY_EXISTS（I-169），且账户/同步态各只有 1 行。
// 把仓储的 23505 -> 409 映射删掉，这里会看到 500 INTERNAL 而变红。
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
				t.Fatalf("成功返回 username = %q，want %q", results[index].view.Account.Username, usernames[index])
			}
			continue
		}
		w3bWantProblem(t, results[index].err, 409, problem.AlreadyExists)
	}
	if successes != 1 {
		t.Fatalf("并发创建成功次数 = %d，want 1（(user,platform) 只能一条）", successes)
	}
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1", uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("绑定行数 = %d，want 1", got)
	}
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.sync_states WHERE user_id = $1", uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("sync_states 行数 = %d，want 1（输家不得留下半条同步态）", got)
	}
}

// TestW3CConcurrentRebindConflict（08 §2.6-2；07 uq_platform_accounts_platform_username）
//
// 两个不同用户并发换绑到同一 username：唯一键兜底，恰好一个成功、另一个 409
// ALREADY_EXISTS；成功方 version+1 且 pending_full_sync=true，失败方行与版本不变。
// UpdateUsername 若漏掉 23505 映射，输家会是 500 而变红。
func TestW3CConcurrentRebindConflict(t *testing.T) {
	env := w3bOpen(t)
	alice := w3bStudent(w3bUserA)
	bob := w3bStudent(w3bUserB)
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
			results[i].view, results[i].err = env.service.Rebind(env.ctx, actors[i].actor,
				actors[i].account, actors[i].username)
		}(index)
	}
	close(start)
	wg.Wait()

	winner := -1
	for index := range results {
		if results[index].err == nil {
			if winner >= 0 {
				t.Fatalf("并发换绑出现两个赢家")
			}
			winner = index
			if results[index].view.Account.BindingVersion != 2 {
				t.Fatalf("赢家 binding_version = %d，want 2", results[index].view.Account.BindingVersion)
			}
			if !results[index].view.State.PendingFullSync {
				t.Fatalf("CF 换绑成功后 pending_full_sync = false，want true（08 §2.6-2）")
			}
			continue
		}
		w3bWantProblem(t, results[index].err, 409, problem.AlreadyExists)
	}
	if winner < 0 {
		t.Fatal("并发换绑没有任何一方成功")
	}
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.platform_accounts WHERE platform = 'CODEFORCES' AND lower(username) = $1",
		target); got != 1 {
		t.Fatalf("(CODEFORCES, lower(target)) 行数 = %d，want 1（唯一键兜底）", got)
	}
	aliceRow := w3bLoadAccount(t, env, aliceView.Account.ID)
	bobRow := w3bLoadAccount(t, env, bobView.Account.ID)
	if winner == 0 {
		if aliceRow.Username != target || aliceRow.Version != 2 {
			t.Fatalf("赢家 alice 行 = %+v，want target/v2", aliceRow)
		}
		if bobRow.Username != "w3c_bob_old" || bobRow.Version != 1 {
			t.Fatalf("输家 bob 行 = %+v，want 原 username/v1（409 不得改任何字段）", bobRow)
		}
	} else {
		if bobRow.Username != target || bobRow.Version != 2 {
			t.Fatalf("赢家 bob 行 = %+v，want target/v2", bobRow)
		}
		if aliceRow.Username != "w3c_alice_old" || aliceRow.Version != 1 {
			t.Fatalf("输家 alice 行 = %+v，want 原 username/v1", aliceRow)
		}
	}
}

// TestW3CUnbindRollsBackOnPluginDeleteFailure（08 §2.6-3；I-170 同事务）
//
// 解绑顺序是 purger -> 插件四表 -> 绑定/同步态。用触发器让删 plugin_sync_pages
// 失败：整个 WithTx 必须回滚——绑定、同步态、OJD 五类、插件四表一个都不少。
// 若把插件清理挪出事务（或先删绑定），这里会看到部分删除而变红。
func TestW3CUnbindRollsBackOnPluginDeleteFailure(t *testing.T) {
	env := w3bOpen(t)
	purger := &w3uPurger{pool: env.pool}
	service := w3uService(t, env, purger)
	actor := w3bStudent(w3bUserA)

	created := w3bCreate(t, env, actor, "LUOGU", "w3c_unbind_owner")
	contest := w3uSeedContest(t, env, "LUOGU")
	w3uSeedOJD(t, env, w3bUserA, "LUOGU", contest)
	w3uSeedPlugin(t, env, w3bUserA, "LUOGU")

	// 让 runs 级联删除 pages 时失败；事务回滚是唯一正确结果。
	w3bExec(t, env, "CREATE OR REPLACE FUNCTION w3c_fail_page_delete() RETURNS trigger LANGUAGE plpgsql AS $$ "+
		"BEGIN RAISE EXCEPTION 'w3c: forced plugin page delete failure'; END $$")
	w3bExec(t, env, "CREATE TRIGGER w3c_fail_page_delete BEFORE DELETE ON oj.plugin_sync_pages "+
		"FOR EACH ROW EXECUTE FUNCTION w3c_fail_page_delete()")

	err := service.Unbind(env.ctx, actor, created.Account.ID)
	if err == nil {
		t.Fatal("插件表删除失败时 Unbind 必须返回错误")
	}
	payload := problem.FromError(err)
	if payload.Status < 500 || payload.Status > 599 {
		t.Fatalf("删除失败的 HTTP 映射 = %d/%s，want 5xx", payload.Status, payload.Code)
	}
	if purger.calls != 1 {
		t.Fatalf("purger 调用次数 = %d，want 1", purger.calls)
	}

	// 绑定/同步态未删（03 §1.2 单事务）。
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.platform_accounts WHERE user_id = $1", uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("回滚后绑定行数 = %d，want 1", got)
	}
	if got := w3bCount(t, env,
		"SELECT count(*) FROM oj.sync_states WHERE user_id = $1", uuid.MustParse(w3bUserA)); got != 1 {
		t.Fatalf("回滚后 sync_states 行数 = %d，want 1", got)
	}
	// purger 已在事务内执行的五条 DELETE 也必须回滚。
	for name, n := range w3uOJDCounts(t, env, w3bUserA, "LUOGU") {
		if n != 1 {
			t.Fatalf("回滚后 ojdata %s = %d，want 1（purger 的删除必须随事务回滚）", name, n)
		}
	}
	// 插件四表一行不少（触发器在 pages 上，runs 的 DELETE 及其级联已执行一半）。
	for name, n := range w3uPluginCounts(t, env, w3bUserA, "LUOGU") {
		if n != 1 {
			t.Fatalf("回滚后 oj.plugin_* %s = %d，want 1（解绑四表清理必须同事务）", name, n)
		}
	}
}
