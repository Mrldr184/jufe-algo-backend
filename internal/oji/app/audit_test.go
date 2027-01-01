package app_test

// OJI 审计回归（ADR-009，《用户与登录》）：解绑、换绑、创建授权、撤销授权各写
// 恰好一条 ops.operation_logs；解绑行带删除的 submissions 与插件授权条数；
// 业务失败不写审计，审计失败不回滚业务。

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

const (
	auditUserID    = "0192f0c4-7a3b-7c4d-8e9f-0000000a0001"
	auditAccountID = "0192f0c4-7a3b-7c4d-8e9f-0000000a0002"
	auditPluginID  = "0192f0c4-7a3b-7c4d-8e9f-0000000a0003"
	auditTraceID   = "req-oji-audit-1"
)

var auditNow = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func auditStudent() authz.Principal {
	return authz.Principal{UserID: auditUserID, Role: authz.RoleStudent, Name: "洛谷同学"}
}

type recordingAuditWriter = testutil.RecordingAuditWriter

func entryDetail(t *testing.T, entry audit.Entry) map[string]any {
	t.Helper()
	var detail map[string]any
	if err := json.Unmarshal(entry.Detail, &detail); err != nil {
		t.Fatalf("detail 不是 JSON object: %v", err)
	}
	return detail
}

func requireAttribution(t *testing.T, entry audit.Entry, action, targetType, targetID string) {
	t.Helper()
	if entry.Action != action || entry.TargetType != targetType || entry.TargetID != targetID {
		t.Fatalf("审计 target = %s/%s/%s, want %s/%s/%s", entry.Action, entry.TargetType, entry.TargetID, action, targetType, targetID)
	}
	if entry.ActorID == nil || entry.ActorID.String() != auditUserID ||
		entry.ActorName != "洛谷同学" || entry.ActorRole != "STUDENT" || entry.RequestID != auditTraceID {
		t.Fatalf("audit attribution = %v/%q/%q/%q", entry.ActorID, entry.ActorName, entry.ActorRole, entry.RequestID)
	}
}

type auditPurger struct {
	submissions int64
	err         error
}

func (p auditPurger) PurgePlatformData(context.Context, string, string) (int64, error) {
	if p.err != nil {
		return 0, p.err
	}
	return p.submissions, nil
}

func newAuditBindingService(repo *fakeBindingRepo, purger app.DataPurger, writer app.AuditWriter) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: auditNow},
		&fakeIDs{next: uuid.MustParse(auditAccountID)}, purger, nil, writer, testLogger())
}

func auditContext() context.Context {
	return problem.WithTraceID(context.Background(), auditTraceID)
}

func TestUnbindWritesAuditWithDeletedCounts(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "LUOGU",
		Username: "luogu_old", BindingVersion: 1, BoundAt: auditNow}}
	repo.pluginAuthorizations = 2
	writer := &recordingAuditWriter{}
	if err := newAuditBindingService(repo, auditPurger{submissions: 750}, writer).
		Unbind(auditContext(), auditStudent(), auditAccountID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	entry := writer.Single(t)
	requireAttribution(t, entry, "oj.binding.unbind", "oj_account", auditAccountID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "LUOGU" || detail["handle"] != "luogu_old" ||
		detail["deleted_submissions"] != float64(750) || detail["deleted_plugin_authorizations"] != float64(2) {
		t.Fatalf("detail = %+v", detail)
	}
}

func TestUnbindFailureWritesNoAudit(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES",
		Username: "cf_old", BindingVersion: 1, BoundAt: auditNow}}
	writer := &recordingAuditWriter{}
	if err := newAuditBindingService(repo, auditPurger{err: errors.New("purge down")}, writer).
		Unbind(auditContext(), auditStudent(), auditAccountID); err == nil {
		t.Fatal("清理失败时 Unbind 必须报错")
	}
	if writer.Len() != 0 || len(repo.accounts) != 1 {
		t.Fatalf("失败路径写了 %d 条审计，回滚后绑定行 %d, want 0/1", writer.Len(), len(repo.accounts))
	}
}

func TestUnbindAuditFailureDoesNotRollBack(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "QOJ",
		Username: "qoj_old", BindingVersion: 1, BoundAt: auditNow}}
	writer := &recordingAuditWriter{Err: errors.New("audit down")}
	if err := newAuditBindingService(repo, auditPurger{submissions: 3}, writer).
		Unbind(auditContext(), auditStudent(), auditAccountID); err != nil {
		t.Fatalf("审计失败不得让解绑失败: %v", err)
	}
	if len(repo.accounts) != 0 || writer.Len() != 1 {
		t.Fatalf("unbind accounts=%d audit attempts=%d, want 0/1", len(repo.accounts), writer.Len())
	}
}

func TestRebindWritesHandleTransition(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES",
		Username: "cf_old", BindingVersion: 1, BoundAt: auditNow}}
	repo.states[bindingKey(auditUserID, "CODEFORCES")] = app.SyncState{
		UserID: auditUserID, Platform: "CODEFORCES", Mode: domain.SyncModeFor("CODEFORCES"), Status: "IDLE",
	}
	writer := &recordingAuditWriter{}
	if _, err := newRebindPurgeService(repo, auditPurger{submissions: 11}, &bindSyncSpy{created: true}, writer).
		Rebind(auditContext(), auditStudent(), auditAccountID, "cf_new"); err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	entry := writer.Single(t)
	requireAttribution(t, entry, "oj.binding.rebind", "oj_account", auditAccountID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "CODEFORCES" || detail["old_handle"] != "cf_old" ||
		detail["new_handle"] != "cf_new" || detail["deleted_submissions"] != float64(11) {
		t.Fatalf("detail = %+v, want CODEFORCES cf_old -> cf_new with 11 deletions", detail)
	}
}

type fakePluginStore struct {
	app.PluginStore
	row       app.PluginAuthorization
	revokeErr error
}

func (s *fakePluginStore) LockSlot(context.Context, string, string) error { return nil }
func (s *fakePluginStore) ActiveExists(context.Context, string, string, time.Time) (bool, error) {
	return false, nil
}
func (s *fakePluginStore) Insert(_ context.Context, in app.PluginAuthorization) (app.PluginAuthorization, error) {
	return in, nil
}
func (s *fakePluginStore) Revoke(context.Context, string, string) (app.PluginAuthorization, error) {
	if s.revokeErr != nil {
		return app.PluginAuthorization{}, s.revokeErr
	}
	return s.row, nil
}
func (s *fakePluginStore) GetByID(context.Context, string) (app.PluginAuthorization, error) {
	if s.revokeErr != nil {
		return app.PluginAuthorization{}, s.revokeErr
	}
	return s.row, nil
}
func (s *fakePluginStore) TerminateSyncByAuthorization(context.Context, string, time.Time) error {
	return nil
}

func newAuditPluginService(store app.PluginStore, writer app.AuditWriter) *app.PluginAuthService {
	return app.NewPluginAuthService(store, fakeTxRunner{}, fakeClock{now: auditNow},
		&fakeIDs{next: uuid.MustParse(auditPluginID)}, writer, testLogger())
}

func TestCreateGrantWritesAudit(t *testing.T) {
	store := &fakePluginStore{}
	writer := &recordingAuditWriter{}
	verifier, err := domain.RandomSecret()
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	grant, err := newAuditPluginService(store, writer).CreateGrant(auditContext(), auditStudent(),
		"LUOGU", domain.PKCEChallenge(verifier), "userscript", "0.1.5", domain.PluginRiskVersion)
	if err != nil {
		t.Fatalf("CreateGrant: %v", err)
	}
	entry := writer.Single(t)
	requireAttribution(t, entry, "oj.plugin.authorization.create", "plugin_authorization", grant.Authorization.ID)
	detail := entryDetail(t, entry)
	wantCodeExpiry := auditNow.Add(domain.PluginCodeTTL).Format(time.RFC3339)
	if detail["platform"] != "LUOGU" || detail["status"] != "PENDING" || detail["code_expires_at"] != wantCodeExpiry {
		t.Fatalf("detail = %+v, want LUOGU/PENDING/code_expires_at=%s", detail, wantCodeExpiry)
	}
	if value, ok := detail["expires_at"]; !ok || value != nil {
		t.Fatalf("expires_at = %v (presence=%v), want null", value, ok)
	}
}

func TestRevokeWritesAudit(t *testing.T) {
	store := &fakePluginStore{row: app.PluginAuthorization{
		ID: auditPluginID, UserID: auditUserID, Platform: "QOJ", Status: "REVOKED",
	}}
	writer := &recordingAuditWriter{}
	if err := newAuditPluginService(store, writer).Revoke(auditContext(), auditStudent(), auditPluginID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	entry := writer.Single(t)
	requireAttribution(t, entry, "oj.plugin.authorization.revoke", "plugin_authorization", auditPluginID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "QOJ" || detail["status"] != "REVOKED" {
		t.Fatalf("detail = %+v, want platform=QOJ status=REVOKED", detail)
	}
}

func TestRevokeFailureWritesNoAudit(t *testing.T) {
	store := &fakePluginStore{revokeErr: app.ErrPluginAuthorizationNotFound}
	writer := &recordingAuditWriter{}
	err := newAuditPluginService(store, writer).Revoke(auditContext(), auditStudent(), auditPluginID)
	if !errors.Is(err, app.ErrPluginAuthorizationNotFound) || writer.Len() != 0 {
		t.Fatalf("Revoke err=%v audit=%d, want ErrPluginAuthorizationNotFound + 0 audit", err, writer.Len())
	}
}
