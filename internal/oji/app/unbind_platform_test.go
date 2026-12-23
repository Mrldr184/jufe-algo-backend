package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

func newPlatformUnbindService(repo *fakeBindingRepo, purger app.DataPurger, writer app.AuditWriter) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: auditNow},
		&fakeIDs{next: uuid.MustParse(bindingID)}, purger, &bindSyncSpy{created: true}, writer, testLogger())
}

func TestUnbindPlatformRemovesPurePluginAuthorization(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.pluginAuthorizations = 2
	purger := &recordingPurger{count: 42}
	writer := &recordingAuditWriter{}
	service := newPlatformUnbindService(repo, purger, writer)

	if err := service.UnbindPlatform(auditContext(), auditStudent(), " qoj "); err != nil {
		t.Fatalf("UnbindPlatform: %v", err)
	}
	if purger.calls != 1 || purger.seen[0] != (bindingCall{userID: auditUserID, platform: "QOJ"}) {
		t.Fatalf("purger calls = %d/%v, want one (user, QOJ)", purger.calls, purger.seen)
	}
	entry := writer.single(t)
	if entry.Action != "oj.binding.unbind" || entry.TargetType != "oj_platform_binding" || entry.TargetID != auditUserID {
		t.Fatalf("audit target = %s/%s/%s, want oj.binding.unbind/oj_platform_binding/%s",
			entry.Action, entry.TargetType, entry.TargetID, auditUserID)
	}
	var detail map[string]any
	if err := json.Unmarshal(entry.Detail, &detail); err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail["platform"] != "QOJ" || detail["deleted_account"] != false ||
		detail["deleted_submissions"] != float64(42) || detail["deleted_plugin_authorizations"] != float64(2) {
		t.Fatalf("detail = %+v", detail)
	}
	if _, hasHandle := detail["handle"]; hasHandle {
		t.Fatal("pure plugin unbind must not invent a handle")
	}
	// Second call has no account/authorization/state left -> 404.
	if err := service.UnbindPlatform(auditContext(), auditStudent(), "QOJ"); !errors.Is(err, app.ErrPlatformBindingNotFound) {
		t.Fatalf("second UnbindPlatform error = %v, want ErrPlatformBindingNotFound", err)
	}
	if purger.calls != 1 || len(writer.entries) != 1 {
		t.Fatalf("404 must not purge or audit: purger=%d audit=%d", purger.calls, len(writer.entries))
	}
}

func TestUnbindPlatformRemovesLegacyPluginAccountAndAuthorization(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "LUOGU", Username: "luogu_old", BindingVersion: 1}}
	repo.states[bindingKey(auditUserID, "LUOGU")] = app.SyncState{UserID: auditUserID, Platform: "LUOGU", Mode: "PLUGIN", Status: "IDLE"}
	repo.pluginAuthorizations = 1
	purger := &recordingPurger{count: 7}
	writer := &recordingAuditWriter{}
	service := newPlatformUnbindService(repo, purger, writer)

	if err := service.UnbindPlatform(auditContext(), auditStudent(), "LUOGU"); err != nil {
		t.Fatalf("UnbindPlatform: %v", err)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 {
		t.Fatalf("legacy account/state left behind: %d/%d", len(repo.accounts), len(repo.states))
	}
	entry := writer.single(t)
	if entry.TargetType != "oj_account" || entry.TargetID != auditAccountID {
		t.Fatalf("audit target = %s/%s, want oj_account/%s", entry.TargetType, entry.TargetID, auditAccountID)
	}
	var detail map[string]any
	_ = json.Unmarshal(entry.Detail, &detail)
	if detail["handle"] != "luogu_old" || detail["deleted_account"] != true {
		t.Fatalf("detail = %+v, want handle luogu_old and deleted_account=true", detail)
	}
}

func TestUnbindPlatformServerAccountSuccessAndMissing(t *testing.T) {
	repo := newFakeBindingRepo()
	id := seedExistingBinding(repo, bindingServer, "cf_old")
	purger := &recordingPurger{count: 5}
	writer := &recordingAuditWriter{}
	service := newPlatformUnbindService(repo, purger, writer)

	if err := service.UnbindPlatform(context.Background(), bindingStudent, bindingServer); err != nil {
		t.Fatalf("UnbindPlatform: %v", err)
	}
	if len(repo.accounts) != 0 || len(repo.states) != 0 || purger.calls != 1 || writer.single(t).TargetID != id {
		t.Fatalf("server unbind did not clear account/state once")
	}
	if err := service.UnbindPlatform(context.Background(), bindingStudent, bindingServer); !errors.Is(err, app.ErrPlatformBindingNotFound) {
		t.Fatalf("missing platform error = %v, want ErrPlatformBindingNotFound", err)
	}
	if payload := problem.FromError(app.ErrPlatformBindingNotFound); payload.Status != 404 || payload.Code != problem.NotFound {
		t.Fatalf("missing platform problem = %+v, want 404/NOT_FOUND", payload)
	}
}

func TestUnbindPlatformOrphanStateAndRollback(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.states[bindingKey(auditUserID, "NOWCODER")] = app.SyncState{UserID: auditUserID, Platform: "NOWCODER", Mode: "SERVER", Status: "IDLE"}
	purger := &recordingPurger{count: 0}
	writer := &recordingAuditWriter{}
	service := newPlatformUnbindService(repo, purger, writer)
	if err := service.UnbindPlatform(auditContext(), auditStudent(), "NOWCODER"); err != nil {
		t.Fatalf("orphan state unbind: %v", err)
	}
	if len(repo.states) != 0 || writer.single(t).TargetType != "oj_platform_binding" {
		t.Fatalf("orphan state was not removed/audited")
	}

	repo2 := newFakeBindingRepo()
	repo2.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES", Username: "cf_old", BindingVersion: 1}}
	repo2.states[bindingKey(auditUserID, "CODEFORCES")] = app.SyncState{UserID: auditUserID, Platform: "CODEFORCES", Mode: "SERVER", Status: "IDLE"}
	purgeErr := errors.New("purge down")
	writer2 := &recordingAuditWriter{}
	service2 := newPlatformUnbindService(repo2, &recordingPurger{err: purgeErr}, writer2)
	if err := service2.UnbindPlatform(auditContext(), auditStudent(), "CODEFORCES"); !errors.Is(err, purgeErr) {
		t.Fatalf("purge failure = %v, want purge down", err)
	}
	if len(repo2.accounts) != 1 || len(repo2.states) != 1 || len(writer2.entries) != 0 {
		t.Fatalf("rollback failed: accounts=%d states=%d audit=%d", len(repo2.accounts), len(repo2.states), len(writer2.entries))
	}
}

func TestBindingCommandsForbidTeachersAndInvalidPlatforms(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES", Username: "cf_old", BindingVersion: 1}}
	purger := &recordingPurger{}
	writer := &recordingAuditWriter{}
	service := newPlatformUnbindService(repo, purger, writer)
	teacher := authz.Principal{UserID: auditUserID, Role: authz.RoleTeacher}

	for _, err := range []error{
		service.UnbindPlatform(auditContext(), teacher, "CODEFORCES"),
		service.Unbind(auditContext(), teacher, auditAccountID),
	} {
		if payload := problem.FromError(err); payload.Status != 403 || payload.Code != problem.PermissionDenied {
			t.Fatalf("teacher error = %d/%s, want 403/PERMISSION_DENIED", payload.Status, payload.Code)
		}
	}
	if payload := problem.FromError(service.UnbindPlatform(auditContext(), auditStudent(), "NOT_A_PLATFORM")); payload.Status != 400 {
		t.Fatalf("invalid platform status = %d, want 400", payload.Status)
	}
	if purger.calls != 0 || len(repo.accounts) != 1 || len(writer.entries) != 0 {
		t.Fatalf("forbidden/invalid commands must have no side effects")
	}
}
