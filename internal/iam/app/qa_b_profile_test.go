package app_test

// 独立验证（t34）：B 包 IAM 用例编排（用户名自助修改 + 名单姓名投影），
// 期望来自 08 §2.19/§2.4 与 ADR-024/025；用 fake 端口，不碰 DB/HTTP。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

type qabUsers struct {
	user app.User
	err  error
}

func (f qabUsers) FindByID(context.Context, string) (app.User, error) { return f.user, f.err }
func (f qabUsers) FindByUsername(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (f qabUsers) FindByStudentID(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}

type qabWriter struct {
	username string
	updated  app.User
	err      error
	calls    int
}

func (w *qabWriter) Insert(context.Context, app.NewUser, *time.Time) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *qabWriter) UpdateUsername(_ context.Context, _ string, username string) (app.User, error) {
	w.calls++
	w.username = username
	if w.err != nil {
		return app.User{}, w.err
	}
	return w.updated, nil
}
func (w *qabWriter) UpdatePassword(context.Context, app.PasswordUpdate) error {
	return errors.New("unused")
}
func (w *qabWriter) UpdateRoleStatus(context.Context, string, string, string) error {
	return errors.New("unused")
}
func (w *qabWriter) SoftDelete(context.Context, string, time.Time) error {
	return errors.New("unused")
}

type qabTx struct{ err error }

func (f qabTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if f.err != nil {
		return f.err
	}
	return fn(ctx)
}

func (f qabTx) AfterCommit(context.Context, tx.Hook) error { return nil }

type qabAudit struct {
	entries []audit.Entry
	err     error
}

func (a *qabAudit) Write(_ context.Context, entry audit.Entry) error {
	a.entries = append(a.entries, entry)
	return a.err
}

func qabLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newQABProfile(writer *qabWriter, txErr error, auditWriter *qabAudit) *app.ProfileService {
	return app.NewProfileService(
		qabUsers{user: app.User{ID: "u1", Username: "old", Name: "张三"}},
		writer, nil, nil, qabTx{err: txErr}, nil, auditWriter, nil, qabLogger(),
	)
}

func TestQABUpdateUsernameSuccessAndAudit(t *testing.T) {
	writer := &qabWriter{updated: app.User{ID: "u1", Username: "NewName", Name: "张三"}}
	audit := &qabAudit{}
	svc := newQABProfile(writer, nil, audit)

	got, err := svc.UpdateUsername(context.Background(), "u1", "  NewName  ")
	if err != nil {
		t.Fatalf("UpdateUsername: %v", err)
	}
	if got.Username != "NewName" || writer.username != "NewName" || writer.calls != 1 {
		t.Fatalf("updated=%+v writer=%+v calls=%d", got, writer, writer.calls)
	}
	if len(audit.entries) != 1 || audit.entries[0].Action != "iam.username.update" ||
		audit.entries[0].TargetType != "user" || audit.entries[0].TargetID != "u1" {
		t.Fatalf("audit entries = %+v, want one iam.username.update for user u1", audit.entries)
	}
}

func TestQABUpdateUsernameRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{"", "ab", "has-hyphen", "有中文", "abcdefghijklmnopqrstuvwxyz1234567"} {
		writer := &qabWriter{}
		audit := &qabAudit{}
		svc := newQABProfile(writer, nil, audit)
		_, err := svc.UpdateUsername(context.Background(), "u1", raw)
		if err == nil {
			t.Errorf("username %q accepted", raw)
			continue
		}
		p := problem.AsError(err)
		if p == nil || p.Status != 422 || p.Code != problem.Unprocessable {
			t.Errorf("username %q problem = %+v, want 422 UNPROCESSABLE", raw, p)
		}
		if writer.calls != 0 {
			t.Errorf("username %q reached the writer", raw)
		}
		if len(audit.entries) != 0 {
			t.Errorf("username %q wrote audit entries: %+v", raw, audit.entries)
		}
	}
}

func TestQABUpdateUsernameConflictAndTxFailure(t *testing.T) {
	writer := &qabWriter{err: domain.ErrUsernameTaken}
	audit := &qabAudit{}
	svc := newQABProfile(writer, nil, audit)
	if _, err := svc.UpdateUsername(context.Background(), "u1", "taken"); !errors.Is(err, domain.ErrUsernameTaken) {
		t.Fatalf("conflict err = %v, want ErrUsernameTaken", err)
	}
	if len(audit.entries) != 0 {
		t.Fatalf("conflict wrote audit: %+v", audit.entries)
	}

	boom := errors.New("tx down")
	writer = &qabWriter{}
	audit = &qabAudit{}
	svc = newQABProfile(writer, boom, audit)
	if _, err := svc.UpdateUsername(context.Background(), "u1", "newname"); !errors.Is(err, boom) {
		t.Fatalf("tx failure err = %v, want the tx error", err)
	}
	if writer.calls != 0 || len(audit.entries) != 0 {
		t.Fatalf("tx failure must not write: writer=%d audit=%+v", writer.calls, audit.entries)
	}
}

type qabNameWriter struct {
	updates map[string]string
	calls   int
	err     error
}

func (w *qabNameWriter) UpdateNames(_ context.Context, updates map[string]string) (int64, error) {
	w.calls++
	w.updates = updates
	return int64(len(updates)), w.err
}

func TestQABNameSyncerDelegatesAndSkipsEmpty(t *testing.T) {
	writer := &qabNameWriter{}
	syncer := app.NewNameSyncer(writer)
	if err := syncer.SyncNamesFromRoster(context.Background(), nil); err != nil {
		t.Fatalf("empty sync: %v", err)
	}
	if writer.calls != 0 {
		t.Fatalf("empty sync called the writer")
	}

	updates := map[string]string{"u1": "张三丰", "u2": "李四"}
	if err := syncer.SyncNamesFromRoster(context.Background(), updates); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if writer.calls != 1 || len(writer.updates) != 2 || writer.updates["u1"] != "张三丰" {
		t.Fatalf("writer calls=%d updates=%+v", writer.calls, writer.updates)
	}

	writer = &qabNameWriter{err: errors.New("db down")}
	if err := app.NewNameSyncer(writer).SyncNamesFromRoster(context.Background(), updates); err == nil {
		t.Fatal("writer error swallowed")
	}
}
