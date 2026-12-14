package app_test

// 换绑清理的 L2 编排测试（08 §2.6-2）：
//   - 换成同一 handle = 刷新：不清事实，版本 +1 与全量重抓照旧；
//   - 换成不同 handle = 换 OJ 账号：同一事务先 PurgePlatformData，再改 handle + 全量；
//     删除条数进审计（deleted_submissions，与解绑同名）；
//   - purge / enqueue 任一失败整体回滚；缺 purger 端口必须在事务前 fail-fast；
//   - 插件平台换号同样清事实，但不入队、不动插件 checkpoint（08 §2.6-4）。
//
// 真实 SQL 的删除范围/条数由 L3（w3_rebind_purge_integration_test.go）钉住。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
)

func newRebindPurgeService(repo *fakeBindingRepo, purger app.DataPurger,
	enqueuer app.BindSyncEnqueuer, writer app.AuditWriter) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: bindingNow},
		&fakeIDs{next: uuid.MustParse(bindingID)}, purger, enqueuer, writer, testLogger())
}

// TestRebindSameHandleKeepsFacts: 同号重复提交只是刷新，不触发任何清理。
func TestRebindSameHandleKeepsFacts(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 9}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	view, err := newRebindPurgeService(repo, purger, spy, writer).
		Rebind(context.Background(), bindingStudent, id, "cf_old")
	if err != nil {
		t.Fatalf("Rebind(same handle): %v", err)
	}
	if purger.calls != 0 {
		t.Fatalf("同号换绑清理了 %d 次（%v），want 0（同号是刷新，事实属于同一个账号）",
			purger.calls, purger.seen)
	}
	if view.Account.Username != "cf_old" || view.Account.BindingVersion != 2 {
		t.Fatalf("同号换绑 username/version = %q/%d，want cf_old/2",
			view.Account.Username, view.Account.BindingVersion)
	}
	if len(spy.calls) != 1 || len(repo.marks) != 1 {
		t.Fatalf("同号换绑仍要全量重抓：enqueue=%v marks=%v", spy.calls, repo.marks)
	}
	entry := writer.single(t)
	detail := entryDetail(t, entry)
	if detail["deleted_submissions"] != float64(0) {
		t.Fatalf("同号换绑 deleted_submissions = %v，want 0", detail["deleted_submissions"])
	}
}

// TestRebindDifferentHandlePurgesAndAudits: 异号换绑在同一事务清旧账号事实并审计条数。
func TestRebindDifferentHandlePurgesAndAudits(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 9}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	view, err := newRebindPurgeService(repo, purger, spy, writer).
		Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err != nil {
		t.Fatalf("Rebind(different handle): %v", err)
	}
	wantCall := bindingCall{userID: bindingUserID, platform: bindingServer}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != wantCall {
		t.Fatalf("purger calls/args = %d/%v，want 1 次且仅 %v（按 user+platform 清理）",
			purger.calls, purger.seen, wantCall)
	}
	if view.Account.Username != "cf_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("换绑 username/version = %q/%d，want cf_new/2",
			view.Account.Username, view.Account.BindingVersion)
	}
	if len(spy.calls) != 1 || len(repo.marks) != 1 {
		t.Fatalf("换绑后必须全量重抓：enqueue=%v marks=%v", spy.calls, repo.marks)
	}

	entry := writer.single(t)
	if entry.Action != "oj.binding.rebind" || entry.TargetType != "oj_account" || entry.TargetID != id {
		t.Fatalf("审计 target = %s/%s/%s，want oj.binding.rebind/oj_account/%s",
			entry.Action, entry.TargetType, entry.TargetID, id)
	}
	detail := entryDetail(t, entry)
	if detail["platform"] != bindingServer || detail["old_handle"] != "cf_old" ||
		detail["new_handle"] != "cf_new" {
		t.Fatalf("detail = %+v，want CODEFORCES cf_old -> cf_new", detail)
	}
	if detail["deleted_submissions"] != float64(9) {
		t.Fatalf("deleted_submissions = %v，want 9（旧账号提交条数进审计）", detail["deleted_submissions"])
	}
}

// TestRebindPurgeFailureRollsBack: 清理失败时 handle/版本/全量/审计一起回滚。
func TestRebindPurgeFailureRollsBack(t *testing.T) {
	repo := newFakeBindingRepo()
	purgeErr := errors.New("purge down")
	purger := &recordingPurger{err: purgeErr}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newRebindPurgeService(repo, purger, spy, writer).
		Rebind(context.Background(), bindingStudent, id, "cf_new")
	if !errors.Is(err, purgeErr) {
		t.Fatalf("Rebind error = %v，want it to wrap the purge failure", err)
	}
	if len(repo.accounts) != 1 || repo.accounts[0].Username != "cf_old" ||
		repo.accounts[0].BindingVersion != 1 {
		t.Fatalf("清理失败后绑定行 = %+v，want cf_old/version=1（同事务回滚）", repo.accounts)
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 {
		t.Fatalf("清理失败后不得入队/标记全量：enqueue=%v marks=%v", spy.calls, repo.marks)
	}
	if len(writer.entries) != 0 {
		t.Fatalf("清理失败写了 %d 条审计，want 0", len(writer.entries))
	}
}

// TestRebindDifferentHandleNeedsPurgerPort: 缺 purger 时异号换绑必须 fail-fast，
// 不能留下「handle 换了但旧事实还在」；同号换绑不需要该端口。
func TestRebindDifferentHandleNeedsPurgerPort(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newRebindPurgeService(repo, nil, spy, nil).
		Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err == nil || !strings.Contains(err.Error(), "data purger") {
		t.Fatalf("缺 purger 时 Rebind error = %v，want 明确的 data purger 错误", err)
	}
	if account := repo.accounts[0]; account.Username != "cf_old" || account.BindingVersion != 1 {
		t.Fatalf("缺端口时不得落库：绑定行 = %+v，want cf_old/version=1", account)
	}
	if len(spy.calls) != 0 {
		t.Fatalf("缺端口时不得入队，enqueue = %+v", spy.calls)
	}

	// 同号刷新不需要清理，因此没有 purger 也能成功。
	if _, err := newRebindPurgeService(repo, nil, spy, nil).
		Rebind(context.Background(), bindingStudent, id, "cf_old"); err != nil {
		t.Fatalf("同号换绑不需要 purger 端口：%v", err)
	}
	if account := repo.accounts[0]; account.BindingVersion != 2 {
		t.Fatalf("同号刷新后 version = %d，want 2", account.BindingVersion)
	}
}

// TestRebindPluginPlatformPurgesWithoutEnrolment: 插件平台换号清事实，但不入队、
// 不标记全量、不动插件 checkpoint（08 §2.6-4）。
func TestRebindPluginPlatformPurgesWithoutEnrolment(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 3}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingPlugin, "luogu_old")
	key := bindingKey(bindingUserID, bindingPlugin)
	state := repo.states[key]
	state.Checkpoint = "plugin-cp"
	repo.states[key] = state

	view, err := newRebindPurgeService(repo, purger, spy, writer).
		Rebind(context.Background(), bindingStudent, id, "luogu_new")
	if err != nil {
		t.Fatalf("Rebind(PLUGIN): %v", err)
	}
	if purger.calls != 1 || len(purger.seen) != 1 ||
		purger.seen[0] != (bindingCall{userID: bindingUserID, platform: bindingPlugin}) {
		t.Fatalf("插件平台换号清理 = %d/%v，want 1 次且仅 (user, LUOGU)", purger.calls, purger.seen)
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 {
		t.Fatalf("插件平台换号不得入队/标记全量：enqueue=%v marks=%v", spy.calls, repo.marks)
	}
	if view.State.Checkpoint != "plugin-cp" || view.State.PendingFullSync {
		t.Fatalf("插件平台换号后 sync state = %+v，want checkpoint 原值/pending=false", view.State)
	}
	detail := entryDetail(t, writer.single(t))
	if detail["deleted_submissions"] != float64(3) {
		t.Fatalf("插件平台换号 deleted_submissions = %v，want 3", detail["deleted_submissions"])
	}
}
