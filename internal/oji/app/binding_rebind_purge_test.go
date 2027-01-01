package app_test

// 换绑清理的 L2 编排测试（《用户与登录》）：同号刷新不清事实；异号先清理再改 handle
// 并把条数写进审计；purge/enqueue 失败整体回滚；缺 purger 端口 fail-fast；
// 插件平台 PATCH 422 且无副作用。真实 SQL 范围由 L3 换绑清理测试覆盖。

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

func TestRebindSameHandleKeepsFacts(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 9}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	view, err := newRebindPurgeService(repo, purger, spy, writer).Rebind(context.Background(), bindingStudent, id, "cf_old")
	if err != nil {
		t.Fatalf("Rebind(same handle): %v", err)
	}
	if purger.calls != 0 {
		t.Fatalf("同号换绑清理了 %d 次（%v）, want 0", purger.calls, purger.seen)
	}
	if view.Account.Username != "cf_old" || view.Account.BindingVersion != 2 {
		t.Fatalf("username/version = %q/%d, want cf_old/2", view.Account.Username, view.Account.BindingVersion)
	}
	if len(spy.calls) != 1 || len(repo.marks) != 1 {
		t.Fatalf("同号换绑仍要全量重抓：enqueue=%v marks=%v", spy.calls, repo.marks)
	}
	if detail := entryDetail(t, writer.Single(t)); detail["deleted_submissions"] != float64(0) {
		t.Fatalf("deleted_submissions = %v, want 0", detail["deleted_submissions"])
	}
}

func TestRebindDifferentHandlePurgesAndAudits(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 9}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	view, err := newRebindPurgeService(repo, purger, spy, writer).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err != nil {
		t.Fatalf("Rebind(different handle): %v", err)
	}
	wantCall := bindingCall{userID: bindingUserID, platform: bindingServer}
	if purger.calls != 1 || len(purger.seen) != 1 || purger.seen[0] != wantCall {
		t.Fatalf("purger calls/args = %d/%v, want only %v", purger.calls, purger.seen, wantCall)
	}
	if view.Account.Username != "cf_new" || view.Account.BindingVersion != 2 {
		t.Fatalf("username/version = %q/%d, want cf_new/2", view.Account.Username, view.Account.BindingVersion)
	}
	if len(spy.calls) != 1 || len(repo.marks) != 1 {
		t.Fatalf("换绑后必须全量重抓：enqueue=%v marks=%v", spy.calls, repo.marks)
	}
	entry := writer.Single(t)
	if entry.Action != "oj.binding.rebind" || entry.TargetType != "oj_account" || entry.TargetID != id {
		t.Fatalf("审计 target = %s/%s/%s, want oj.binding.rebind/oj_account/%s", entry.Action, entry.TargetType, entry.TargetID, id)
	}
	detail := entryDetail(t, entry)
	if detail["platform"] != bindingServer || detail["old_handle"] != "cf_old" ||
		detail["new_handle"] != "cf_new" || detail["deleted_submissions"] != float64(9) {
		t.Fatalf("detail = %+v, want CODEFORCES cf_old -> cf_new with 9 deletions", detail)
	}
}

func TestRebindPurgeFailureRollsBack(t *testing.T) {
	repo := newFakeBindingRepo()
	purgeErr := errors.New("purge down")
	purger := &recordingPurger{err: purgeErr}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newRebindPurgeService(repo, purger, spy, writer).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if !errors.Is(err, purgeErr) {
		t.Fatalf("Rebind error = %v, want wrapped purge failure", err)
	}
	if len(repo.accounts) != 1 || repo.accounts[0].Username != "cf_old" || repo.accounts[0].BindingVersion != 1 {
		t.Fatalf("清理失败后绑定行 = %+v, want cf_old/version=1", repo.accounts)
	}
	if len(spy.calls) != 0 || len(repo.marks) != 0 || writer.Len() != 0 {
		t.Fatalf("回滚不完整：enqueue=%v marks=%v audit=%d", spy.calls, repo.marks, writer.Len())
	}
}

func TestRebindDifferentHandleNeedsPurgerPort(t *testing.T) {
	repo := newFakeBindingRepo()
	spy := &bindSyncSpy{created: true}
	id := seedExistingBinding(repo, bindingServer, "cf_old")

	_, err := newRebindPurgeService(repo, nil, spy, nil).Rebind(context.Background(), bindingStudent, id, "cf_new")
	if err == nil || !strings.Contains(err.Error(), "data purger") {
		t.Fatalf("缺 purger 时 Rebind error = %v, want data purger error", err)
	}
	if account := repo.accounts[0]; account.Username != "cf_old" || account.BindingVersion != 1 || len(spy.calls) != 0 {
		t.Fatalf("缺端口时不得落库/入队：%+v enqueue=%v", account, spy.calls)
	}
	// 同号刷新不需要清理，因此没有 purger 也能成功。
	if _, err := newRebindPurgeService(repo, nil, spy, nil).Rebind(context.Background(), bindingStudent, id, "cf_old"); err != nil {
		t.Fatalf("同号换绑不需要 purger 端口：%v", err)
	}
	if account := repo.accounts[0]; account.BindingVersion != 2 {
		t.Fatalf("同号刷新后 version = %d, want 2", account.BindingVersion)
	}
}

func TestRebindRejectsPluginPlatformWithoutSideEffects(t *testing.T) {
	repo := newFakeBindingRepo()
	purger := &recordingPurger{count: 3}
	spy := &bindSyncSpy{created: true}
	writer := &recordingAuditWriter{}
	id := seedExistingBinding(repo, bindingPlugin, "luogu_old")
	key := bindingKey(bindingUserID, bindingPlugin)
	state := repo.states[key]
	state.Checkpoint = "plugin-cp"
	repo.states[key] = state

	_, err := newRebindPurgeService(repo, purger, spy, writer).Rebind(context.Background(), bindingStudent, id, "luogu_new")
	if !errors.Is(err, app.ErrPluginAccountBinding) {
		t.Fatalf("Rebind(PLUGIN) error = %v, want ErrPluginAccountBinding", err)
	}
	if purger.calls != 0 || len(spy.calls) != 0 || len(repo.marks) != 0 || writer.Len() != 0 {
		t.Fatalf("插件渠道换绑不得清理/入队/审计：purger=%d enqueue=%v marks=%v audit=%d",
			purger.calls, spy.calls, repo.marks, writer.Len())
	}
	if got := repo.accounts[0]; got.Username != "luogu_old" || got.BindingVersion != 1 ||
		repo.states[key].Checkpoint != "plugin-cp" {
		t.Fatalf("插件渠道换绑不得改行/断点：%+v checkpoint=%q", got, repo.states[key].Checkpoint)
	}
}
