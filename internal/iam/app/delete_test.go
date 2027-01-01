package app_test

// G-01（P0）L2：IAM DeleteService 的 8 域 Purger 编排（顺序 / 失败冒泡 / 事务内零文件 IO）。
// 端到端证据见 cmd/server/w7_delete_chain_integration_test.go（真实组合根 + 真 PG）。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/tx"
)

type deleteFakeUsers struct {
	target app.User
	// err is returned by FindByID (nil = found); exists answers the
	// include-deleted existence check for the idempotent repeated-delete case.
	err    error
	exists bool
	checks int
}

func (f deleteFakeUsers) FindByID(context.Context, string) (app.User, error) {
	if f.err != nil {
		return app.User{}, f.err
	}
	return f.target, nil
}
func (f *deleteFakeUsers) UserExistsIncludingDeleted(context.Context, string) (bool, error) {
	f.checks++
	return f.exists, nil
}
func (f deleteFakeUsers) FindByUsername(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (f deleteFakeUsers) FindByStudentID(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}

type deleteFakeWriter struct {
	softDeleted string
	at          time.Time
}

func (w *deleteFakeWriter) Insert(context.Context, app.NewUser, *time.Time) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *deleteFakeWriter) UpdateUsername(context.Context, string, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *deleteFakeWriter) UpdatePassword(context.Context, app.PasswordUpdate) error {
	return errors.New("unused")
}
func (w *deleteFakeWriter) UpdateRoleStatus(context.Context, string, string, string) error {
	return errors.New("unused")
}
func (w *deleteFakeWriter) SoftDelete(_ context.Context, userID string, at time.Time) error {
	w.softDeleted, w.at = userID, at
	return nil
}

// deleteFakeTx drives the real platform/tx Manager over a minimal fake pgx.Tx so
// AfterCommit timing (register before commit, run after commit) is exercised for
// real instead of being simulated by the fake runner.
type deleteFakeTx struct {
	manager   *tx.Manager
	pgxTx     *deleteFakePGXTx
	inTx      bool
	committed bool
}

func (t *deleteFakeTx) ensure() {
	if t.manager != nil {
		return
	}
	t.pgxTx = &deleteFakePGXTx{onCommit: func() {
		t.committed = true
		t.inTx = false
	}}
	t.manager = tx.NewManager(deleteFakeBeginner{tx: t.pgxTx},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func (t *deleteFakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	t.ensure()
	t.inTx = true
	err := t.manager.WithTx(ctx, fn)
	t.inTx = false
	return err
}

type deleteFakeBeginner struct{ tx *deleteFakePGXTx }

func (b deleteFakeBeginner) Begin(context.Context) (pgx.Tx, error) { return b.tx, nil }

type deleteFakePGXTx struct {
	pgx.Tx
	onCommit func()
}

func (t *deleteFakePGXTx) Commit(context.Context) error {
	if t.onCommit != nil {
		t.onCommit()
	}
	return nil
}

func (t *deleteFakePGXTx) Rollback(context.Context) error { return nil }

type deleteFakePurger struct {
	name  string
	order *[]string
	err   error
}

func (p deleteFakePurger) DeleteUserData(context.Context, string) error {
	*p.order = append(*p.order, p.name)
	return p.err
}

type deleteFakeFiles struct {
	calls          int
	inTxWhenCalled bool
	tx             *deleteFakeTx
}

func (f *deleteFakeFiles) DeleteUserFiles(context.Context, string) error {
	f.calls++
	f.inTxWhenCalled = f.tx.inTx
	return nil
}

type deleteFakeClock struct{}

func (deleteFakeClock) Now() time.Time                  { return time.Unix(1_800_000_000, 0).UTC() }
func (deleteFakeClock) Since(t time.Time) time.Duration { return deleteFakeClock{}.Now().Sub(t) }

type deleteFakeAudit struct{ entries []audit.Entry }

func (a *deleteFakeAudit) Write(_ context.Context, entry audit.Entry) error {
	a.entries = append(a.entries, entry)
	return nil
}

func newDeleteService(t *testing.T, files *deleteFakeFiles, writer *deleteFakeWriter,
	fakeTx *deleteFakeTx, purgers app.Purgers, auditWriter *deleteFakeAudit) *app.DeleteService {
	t.Helper()
	users := &deleteFakeUsers{target: testTargetUser()}
	return app.NewDeleteService(users, users, writer, fakeTx, purgers,
		files, deleteFakeClock{}, auditWriter, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func testTargetUser() app.User {
	return app.User{ID: "01920000-0000-7000-8000-000000000002", Role: string(domain.RoleStudent)}
}

// TestDeleteUserPurgerOrder covers 《用户与登录》 #1: all eight domains run in the
// documented order inside ONE transaction; files are only touched after commit.
func TestDeleteUserPurgerOrder(t *testing.T) {
	var order []string
	files := &deleteFakeFiles{}
	writer := &deleteFakeWriter{}
	fakeTx := &deleteFakeTx{}
	files.tx = fakeTx
	auditWriter := &deleteFakeAudit{}
	purgers := app.Purgers{
		Org:     deleteFakePurger{name: "ORG", order: &order},
		Team:    deleteFakePurger{name: "TEAM", order: &order},
		OJI:     deleteFakePurger{name: "OJI", order: &order},
		OJD:     deleteFakePurger{name: "OJD", order: &order},
		Culture: deleteFakePurger{name: "CUL", order: &order},
		Content: deleteFakePurger{name: "CNT", order: &order},
		Export:  deleteFakePurger{name: "EXP", order: &order},
		Task:    deleteFakePurger{name: "TASK", order: &order},
	}
	service := newDeleteService(t, files, writer, fakeTx, purgers, auditWriter)
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	if err := service.DeleteUser(context.Background(), actor, testTargetUser().ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	want := []string{"ORG", "TEAM", "OJI", "OJD", "CUL", "CNT", "EXP", "TASK"}
	if len(order) != len(want) {
		t.Fatalf("purger order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("purger order = %v, want %v", order, want)
		}
	}
	if writer.softDeleted != testTargetUser().ID {
		t.Errorf("SoftDelete target = %q, want the user id", writer.softDeleted)
	}
	if !writer.at.Equal(deleteFakeClock{}.Now()) {
		t.Errorf("SoftDelete time = %v, want clock time", writer.at)
	}
	if !fakeTx.committed {
		t.Fatal("transaction did not commit")
	}
	if files.calls != 1 || files.inTxWhenCalled {
		t.Errorf("file purger calls/inTx = %d/%v, want 1/false (AfterCommit only)", files.calls, files.inTxWhenCalled)
	}
	if len(auditWriter.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1", len(auditWriter.entries))
	}
	entry := auditWriter.entries[0]
	if entry.Action != "iam.user.delete" || entry.TargetType != "user" || entry.TargetID != testTargetUser().ID {
		t.Errorf("audit entry = %+v, want iam.user.delete/user/<target>", entry)
	}
}

// TestDeleteUserPurgerFailureAborts covers failure bubbling: a purger error aborts
// the transaction, later purgers do not run, and no file cleanup hook is registered.
func TestDeleteUserPurgerFailureAborts(t *testing.T) {
	var order []string
	boom := errors.New("ojd purge failed")
	files := &deleteFakeFiles{}
	writer := &deleteFakeWriter{}
	fakeTx := &deleteFakeTx{}
	files.tx = fakeTx
	auditWriter := &deleteFakeAudit{}
	purgers := app.Purgers{
		Org:     deleteFakePurger{name: "ORG", order: &order},
		Team:    deleteFakePurger{name: "TEAM", order: &order},
		OJI:     deleteFakePurger{name: "OJI", order: &order},
		OJD:     deleteFakePurger{name: "OJD", order: &order, err: boom},
		Culture: deleteFakePurger{name: "CUL", order: &order},
		Content: deleteFakePurger{name: "CNT", order: &order},
		Export:  deleteFakePurger{name: "EXP", order: &order},
		Task:    deleteFakePurger{name: "TASK", order: &order},
	}
	service := newDeleteService(t, files, writer, fakeTx, purgers, auditWriter)
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	err := service.DeleteUser(context.Background(), actor, testTargetUser().ID)
	if err == nil || !errors.Is(err, boom) {
		t.Fatalf("DeleteUser error = %v, want wrapped %v", err, boom)
	}
	if len(order) != 4 {
		t.Errorf("purger order = %v, want to stop at OJD", order)
	}
	if fakeTx.committed {
		t.Error("transaction must not commit after a purger failure")
	}
	if files.calls != 0 {
		t.Errorf("file cleanup ran after failure (calls=%d)", files.calls)
	}
	if len(auditWriter.entries) != 0 {
		t.Error("failed deletion must not write the success audit row")
	}
}

// TestDeleteUserRejectsSelfAndAdmin covers 《权限与可见性》 users.delete scope.
func TestDeleteUserRejectsSelfAndAdmin(t *testing.T) {
	var order []string
	files := &deleteFakeFiles{}
	fakeTx := &deleteFakeTx{}
	files.tx = fakeTx
	users := &deleteFakeUsers{target: app.User{ID: "01920000-0000-7000-8000-000000000001", Role: string(domain.RoleAdmin)}}
	service := app.NewDeleteService(
		users, users,
		&deleteFakeWriter{}, fakeTx,
		app.Purgers{Org: deleteFakePurger{name: "ORG", order: &order}}, files, deleteFakeClock{},
		&deleteFakeAudit{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	adminActor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	if err := service.DeleteUser(context.Background(), adminActor, adminActor.UserID); err == nil {
		t.Error("self-delete must be rejected")
	}
	otherAdmin := authz.Principal{UserID: "01920000-0000-7000-8000-000000000009", Role: authz.RoleAdmin}
	if err := service.DeleteUser(context.Background(), otherAdmin, adminActor.UserID); err == nil {
		t.Error("deleting an ADMIN must be rejected (《权限与可见性》)")
	}
	if len(order) != 0 {
		t.Errorf("purgers ran for a rejected deletion: %v", order)
	}
}

// TestDeleteUserRepeatedDeleteIsIdempotent covers private.yaml#deleteUser /
// 《用户与登录》: a second DELETE of a soft-deleted account still succeeds (204), writes
// exactly one audit row, and never re-runs the purgers or the file cleanup.
func TestDeleteUserRepeatedDeleteIsIdempotent(t *testing.T) {
	files := &deleteFakeFiles{}
	fakeTx := &deleteFakeTx{}
	files.tx = fakeTx
	auditWriter := &deleteFakeAudit{}
	users := &deleteFakeUsers{err: domain.ErrUserNotFound, exists: true}
	writer := &deleteFakeWriter{}
	service := app.NewDeleteService(users, users, writer, fakeTx, app.Purgers{}, files,
		deleteFakeClock{}, auditWriter, slog.New(slog.NewTextHandler(io.Discard, nil)))
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	if err := service.DeleteUser(context.Background(), actor, testTargetUser().ID); err != nil {
		t.Fatalf("repeated DeleteUser = %v, want nil (204, idempotent)", err)
	}
	if users.checks != 1 {
		t.Errorf("existence checks = %d, want 1", users.checks)
	}
	if writer.softDeleted != "" || fakeTx.committed || files.calls != 0 {
		t.Errorf("repeated delete touched data: softDeleted=%q committed=%v fileCalls=%d",
			writer.softDeleted, fakeTx.committed, files.calls)
	}
	if len(auditWriter.entries) != 1 {
		t.Fatalf("audit entries = %d, want 1 (one row per accepted DELETE)", len(auditWriter.entries))
	}
	if entry := auditWriter.entries[0]; entry.Action != "iam.user.delete" || entry.TargetID != testTargetUser().ID {
		t.Errorf("audit entry = %+v, want iam.user.delete/<target>", entry)
	}
}

// TestDeleteUserUnknownTargetIs404 covers the other half of the existence check:
// an id that never existed still returns the not-found problem and writes no audit.
func TestDeleteUserUnknownTargetIs404(t *testing.T) {
	auditWriter := &deleteFakeAudit{}
	users := &deleteFakeUsers{err: domain.ErrUserNotFound, exists: false}
	service := app.NewDeleteService(users, users, &deleteFakeWriter{}, &deleteFakeTx{}, app.Purgers{},
		&deleteFakeFiles{}, deleteFakeClock{}, auditWriter,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}
	err := service.DeleteUser(context.Background(), actor, "01930000-0000-7000-8000-00000000dead")
	if !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("DeleteUser error = %v, want domain.ErrUserNotFound (404)", err)
	}
	if len(auditWriter.entries) != 0 {
		t.Errorf("audit entries = %d, want 0 for an unknown id", len(auditWriter.entries))
	}
}
