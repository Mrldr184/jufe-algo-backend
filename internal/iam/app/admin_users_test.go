package app_test

// L2: an administrator-issued temporary password stays machine-issued.
//
// ResetPassword must pass PasswordChangedAt=nil (the account has to change it on
// first login) and must not bump password_change_count. The e2e behavior is
// covered by test/api/w2_gaps_test.go TestD05ResetPasswordLifecycle.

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
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/tx"
)

type resetFakeUsers struct{ target app.User }

func (f resetFakeUsers) FindByID(context.Context, string) (app.User, error) { return f.target, nil }
func (resetFakeUsers) FindByUsername(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (resetFakeUsers) FindByStudentID(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}

type resetFakeWriter struct{ update app.PasswordUpdate }

func (w *resetFakeWriter) Insert(context.Context, app.NewUser, *time.Time) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *resetFakeWriter) UpdateUsername(context.Context, string, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *resetFakeWriter) UpdatePassword(_ context.Context, update app.PasswordUpdate) error {
	w.update = update
	return nil
}
func (w *resetFakeWriter) UpdateRoleStatus(context.Context, string, string, string) error {
	return errors.New("unused")
}
func (w *resetFakeWriter) SoftDelete(context.Context, string, time.Time) error {
	return errors.New("unused")
}

type resetFakeTx struct{}

func (resetFakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }
func (resetFakeTx) AfterCommit(context.Context, tx.Hook) error                       { return nil }

type resetFakeHasher struct{}

func (resetFakeHasher) Hash(password string) (string, error) { return "hashed:" + password, nil }

type resetFakeClock struct{}

func (resetFakeClock) Now() time.Time { return time.Unix(1_800_000_000, 0).UTC() }

type resetFakeAudit struct{ entries []audit.Entry }

func (a *resetFakeAudit) Write(_ context.Context, entry audit.Entry) error {
	a.entries = append(a.entries, entry)
	return nil
}

func TestAdminResetPasswordKeepsMachineIssuedMarker(t *testing.T) {
	t.Parallel()
	target := app.User{ID: "01920000-0000-7000-8000-000000000020", Username: "reset_target",
		Role: string(domain.RoleStudent), Status: string(domain.StatusActive)}
	writer := &resetFakeWriter{}
	auditWriter := &resetFakeAudit{}
	svc := app.NewAdminUserService(resetFakeUsers{target: target}, nil, writer, resetFakeTx{},
		resetFakeHasher{}, resetFakeClock{}, auditWriter, slog.New(slog.NewTextHandler(io.Discard, nil)))
	actor := authz.Principal{UserID: "01920000-0000-7000-8000-000000000001", Role: authz.RoleAdmin}

	result, err := svc.ResetPassword(context.Background(), actor, target.ID)
	if err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if result.TemporaryPassword == "" {
		t.Fatal("ResetPassword returned an empty temporary password")
	}
	if writer.update.PasswordChangedAt != nil {
		t.Fatalf("admin reset passwordChangedAt = %v, want nil (machine-issued)", writer.update.PasswordChangedAt)
	}
	if writer.update.BumpChangeCount {
		t.Fatal("admin reset must not count as a user-initiated password change")
	}
	if !writer.update.BumpSessionVersion {
		t.Fatal("admin reset must invalidate existing sessions")
	}
	if writer.update.PasswordHash != "hashed:"+result.TemporaryPassword {
		t.Fatalf("stored hash = %q, want the hash of the returned temporary password", writer.update.PasswordHash)
	}
	if len(auditWriter.entries) != 1 || auditWriter.entries[0].Action != "iam.password.reset" {
		t.Fatalf("audit entries = %+v, want one iam.password.reset", auditWriter.entries)
	}
}
