package app_test

// OJI 审计回归（ADR-009，《用户与登录》）：解绑、换绑、创建授权、撤销授权各写
// 恰好一条 ops.operation_logs；解绑行带删除的 submissions 与插件授权条数；业务失败
// 不写审计，审计失败不回滚业务。
//
// L2：假 repo / 假 store + 记录型 writer，不依赖真 PG。真实 SQL 的删除行数由
// internal/ojdata/internal/repo/purger_integration_test.go（L3）钉住。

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
)

const (
	auditUserID    = "0192f0c4-7a3b-7c4d-8e9f-0000000a0001"
	auditAccountID = "0192f0c4-7a3b-7c4d-8e9f-0000000a0002"
	auditPluginID  = "0192f0c4-7a3b-7c4d-8e9f-0000000a0003"
	auditTraceID   = "req-oji-audit-1"
)

var auditNow = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

// auditStudent is the acting caller: the display name is the audit snapshot.
func auditStudent() authz.Principal {
	return authz.Principal{UserID: auditUserID, Role: authz.RoleStudent, Name: "洛谷同学"}
}

// recordingAuditWriter captures every entry; err makes the write fail on purpose.
type recordingAuditWriter struct {
	entries []audit.Entry
	err     error
}

func (w *recordingAuditWriter) Write(_ context.Context, entry audit.Entry) error {
	w.entries = append(w.entries, entry)
	return w.err
}

// single returns the only entry, failing when the count is not exactly one.
func (w *recordingAuditWriter) single(t *testing.T) audit.Entry {
	t.Helper()
	if len(w.entries) != 1 {
		t.Fatalf("审计行数 = %d，want 1", len(w.entries))
	}
	return w.entries[0]
}

// detail decodes the stored JSON object.
func entryDetail(t *testing.T, entry audit.Entry) map[string]any {
	t.Helper()
	var detail map[string]any
	if err := json.Unmarshal(entry.Detail, &detail); err != nil {
		t.Fatalf("detail 不是 JSON object: %v", err)
	}
	return detail
}

// requireAttribution asserts the actor snapshot and request id of one entry.
func requireAttribution(t *testing.T, entry audit.Entry, action, targetType, targetID string) {
	t.Helper()
	if entry.Action != action || entry.TargetType != targetType || entry.TargetID != targetID {
		t.Fatalf("审计 target = %s/%s/%s，want %s/%s/%s",
			entry.Action, entry.TargetType, entry.TargetID, action, targetType, targetID)
	}
	if entry.ActorID == nil || entry.ActorID.String() != auditUserID {
		t.Fatalf("actor_id = %v，want %s", entry.ActorID, auditUserID)
	}
	if entry.ActorName != "洛谷同学" || entry.ActorRole != "STUDENT" {
		t.Fatalf("actor = %q/%q，want 洛谷同学/STUDENT", entry.ActorName, entry.ActorRole)
	}
	if entry.RequestID != auditTraceID {
		t.Fatalf("request_id = %q，want %q", entry.RequestID, auditTraceID)
	}
}

// auditPurger is the OJD purge port double; submissions is the reported count.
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

// newAuditBindingService wires the binding use case over the shared fakes.
func newAuditBindingService(repo *fakeBindingRepo, purger app.DataPurger, writer app.AuditWriter) *app.Service {
	return app.NewService(repo, bindingTx{repo: repo}, fakeClock{now: auditNow},
		&fakeIDs{next: uuid.MustParse(auditAccountID)}, purger, nil, writer, testLogger())
}

func auditContext() context.Context {
	return problem.WithTraceID(context.Background(), auditTraceID)
}

// TestUnbindWritesAuditWithDeletedCounts: 解绑必须留下平台、handle 与两类删除行数。
func TestUnbindWritesAuditWithDeletedCounts(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{
		ID: auditAccountID, UserID: auditUserID, Platform: "LUOGU",
		Username: "luogu_old", BindingVersion: 1, BoundAt: auditNow,
	}}
	repo.pluginAuthorizations = 2
	writer := &recordingAuditWriter{}

	service := newAuditBindingService(repo, auditPurger{submissions: 750}, writer)
	if err := service.Unbind(auditContext(), auditStudent(), auditAccountID); err != nil {
		t.Fatalf("Unbind: %v", err)
	}

	entry := writer.single(t)
	requireAttribution(t, entry, "oj.binding.unbind", "oj_account", auditAccountID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "LUOGU" || detail["handle"] != "luogu_old" {
		t.Fatalf("detail = %+v，want platform=LUOGU handle=luogu_old", detail)
	}
	if detail["deleted_submissions"] != float64(750) {
		t.Fatalf("deleted_submissions = %v，want 750", detail["deleted_submissions"])
	}
	if detail["deleted_plugin_authorizations"] != float64(2) {
		t.Fatalf("deleted_plugin_authorizations = %v，want 2", detail["deleted_plugin_authorizations"])
	}
}

// TestUnbindFailureWritesNoAudit: 事务失败（清理报错）不得留下「已删除」的审计行。
func TestUnbindFailureWritesNoAudit(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{
		ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES",
		Username: "cf_old", BindingVersion: 1, BoundAt: auditNow,
	}}
	writer := &recordingAuditWriter{}

	service := newAuditBindingService(repo, auditPurger{err: errors.New("purge down")}, writer)
	if err := service.Unbind(auditContext(), auditStudent(), auditAccountID); err == nil {
		t.Fatal("清理失败时 Unbind 必须报错")
	}
	if len(writer.entries) != 0 {
		t.Fatalf("失败路径写了 %d 条审计，want 0", len(writer.entries))
	}
	if len(repo.accounts) != 1 {
		t.Fatalf("回滚后绑定行数 = %d，want 1", len(repo.accounts))
	}
}

// TestUnbindAuditFailureDoesNotRollBack: ADR-009，审计写失败只告警，业务照常提交。
func TestUnbindAuditFailureDoesNotRollBack(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{
		ID: auditAccountID, UserID: auditUserID, Platform: "QOJ",
		Username: "qoj_old", BindingVersion: 1, BoundAt: auditNow,
	}}
	writer := &recordingAuditWriter{err: errors.New("audit down")}

	service := newAuditBindingService(repo, auditPurger{submissions: 3}, writer)
	if err := service.Unbind(auditContext(), auditStudent(), auditAccountID); err != nil {
		t.Fatalf("审计失败不得让解绑失败: %v", err)
	}
	if len(repo.accounts) != 0 {
		t.Fatalf("解绑后绑定行数 = %d，want 0", len(repo.accounts))
	}
	if len(writer.entries) != 1 {
		t.Fatalf("审计尝试次数 = %d，want 1", len(writer.entries))
	}
}

// TestRebindWritesHandleTransition: 换绑必须留下旧 handle -> 新 handle 与删除条数
// （deleted_submissions 与解绑同名，运营/审计按同一字段查询）。
func TestRebindWritesHandleTransition(t *testing.T) {
	repo := newFakeBindingRepo()
	repo.accounts = []app.Account{{
		ID: auditAccountID, UserID: auditUserID, Platform: "CODEFORCES",
		Username: "cf_old", BindingVersion: 1, BoundAt: auditNow,
	}}
	repo.states[bindingKey(auditUserID, "CODEFORCES")] = app.SyncState{
		UserID: auditUserID, Platform: "CODEFORCES", Mode: domain.SyncModeFor("CODEFORCES"), Status: "IDLE",
	}
	id := auditAccountID
	writer := &recordingAuditWriter{}

	service := newRebindPurgeService(repo, auditPurger{submissions: 11}, &bindSyncSpy{created: true}, writer)
	if _, err := service.Rebind(auditContext(), auditStudent(), id, "cf_new"); err != nil {
		t.Fatalf("Rebind: %v", err)
	}

	entry := writer.single(t)
	requireAttribution(t, entry, "oj.binding.rebind", "oj_account", id)
	detail := entryDetail(t, entry)
	if detail["platform"] != "CODEFORCES" || detail["old_handle"] != "cf_old" ||
		detail["new_handle"] != "cf_new" {
		t.Fatalf("detail = %+v，want CODEFORCES cf_old -> cf_new", detail)
	}
	if detail["deleted_submissions"] != float64(11) {
		t.Fatalf("deleted_submissions = %v，want 11（换号删除的旧平台事实条数）", detail["deleted_submissions"])
	}
}

// fakePluginStore implements only the methods the audited paths touch; the embedded
// interface keeps the rest of app.PluginStore satisfied.
type fakePluginStore struct {
	app.PluginStore
	row       app.PluginAuthorization
	revokeErr error
}

func (s *fakePluginStore) LockSlot(context.Context, string, string) error { return nil }
func (s *fakePluginStore) ActiveExists(context.Context, string, string) (bool, error) {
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

// TestCreateGrantWritesAudit: 创建授权记录 authorization id、平台与待领取过期时间。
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

	entry := writer.single(t)
	requireAttribution(t, entry, "oj.plugin.authorization.create", "plugin_authorization", grant.Authorization.ID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "LUOGU" || detail["status"] != "PENDING" {
		t.Fatalf("detail = %+v，want platform=LUOGU status=PENDING", detail)
	}
	// 待领取的授权还没有 90 天 token 过期时间，只有一次性 code 的 2 分钟窗口。
	wantCodeExpiry := auditNow.Add(domain.PluginCodeTTL).Format(time.RFC3339)
	if detail["code_expires_at"] != wantCodeExpiry {
		t.Fatalf("code_expires_at = %v，want %s", detail["code_expires_at"], wantCodeExpiry)
	}
	if value, ok := detail["expires_at"]; !ok || value != nil {
		t.Fatalf("expires_at = %v（presence=%v），want null（PENDING 尚未换 token）", value, ok)
	}
}

// TestRevokeWritesAudit: 撤销授权记录 authorization id 与平台。
func TestRevokeWritesAudit(t *testing.T) {
	store := &fakePluginStore{row: app.PluginAuthorization{
		ID: auditPluginID, UserID: auditUserID, Platform: "QOJ", Status: "REVOKED",
	}}
	writer := &recordingAuditWriter{}

	if err := newAuditPluginService(store, writer).Revoke(auditContext(), auditStudent(), auditPluginID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}

	entry := writer.single(t)
	requireAttribution(t, entry, "oj.plugin.authorization.revoke", "plugin_authorization", auditPluginID)
	detail := entryDetail(t, entry)
	if detail["platform"] != "QOJ" || detail["status"] != "REVOKED" {
		t.Fatalf("detail = %+v，want platform=QOJ status=REVOKED", detail)
	}
}

// TestRevokeFailureWritesNoAudit: 404（不存在/非本人）不写审计。
func TestRevokeFailureWritesNoAudit(t *testing.T) {
	store := &fakePluginStore{revokeErr: app.ErrPluginAuthorizationNotFound}
	writer := &recordingAuditWriter{}

	err := newAuditPluginService(store, writer).Revoke(auditContext(), auditStudent(), auditPluginID)
	if !errors.Is(err, app.ErrPluginAuthorizationNotFound) {
		t.Fatalf("Revoke error = %v，want ErrPluginAuthorizationNotFound", err)
	}
	if len(writer.entries) != 0 {
		t.Fatalf("失败路径写了 %d 条审计，want 0", len(writer.entries))
	}
}
