package app_test

// L2: self-service username change and the ADMIN roster name projection.
//
// These are use-case tests with fakes; the real unique index / audit rows are
// covered by the L3 tests (test/db + test/api).

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/tx"
)

type profileFakeUsers struct {
	user app.User
	err  error
}

func (f profileFakeUsers) FindByID(context.Context, string) (app.User, error) {
	return f.user, f.err
}
func (f profileFakeUsers) FindByUsername(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (f profileFakeUsers) FindByStudentID(context.Context, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}

type profileFakeWriter struct {
	username string
	updated  app.User
	err      error
	calls    int
}

func (w *profileFakeWriter) Insert(context.Context, app.NewUser, *time.Time) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *profileFakeWriter) UpdateUsername(_ context.Context, userID, username string) (app.User, error) {
	w.calls++
	w.username = username
	if w.err != nil {
		return app.User{}, w.err
	}
	return w.updated, nil
}
func (w *profileFakeWriter) UpdatePassword(context.Context, app.PasswordUpdate) error {
	return errors.New("unused")
}
func (w *profileFakeWriter) UpdateRoleStatus(context.Context, string, string, string) error {
	return errors.New("unused")
}
func (w *profileFakeWriter) SoftDelete(context.Context, string, time.Time) error {
	return errors.New("unused")
}

type profileFakeTx struct{ err error }

func (f profileFakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if f.err != nil {
		return f.err
	}
	return fn(ctx)
}

func (f profileFakeTx) AfterCommit(context.Context, tx.Hook) error { return nil }

func profileLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newProfileService(writer *profileFakeWriter, txErr error) *app.ProfileService {
	return app.NewProfileService(profileFakeUsers{user: app.User{ID: "u1", Username: "old", Name: "张三"}},
		writer, nil, nil, profileFakeTx{err: txErr}, nil, nil, nil, profileLogger())
}

func TestUpdateUsernameSuccess(t *testing.T) {
	t.Parallel()
	writer := &profileFakeWriter{updated: app.User{ID: "u1", Username: "newname", Name: "张三"}}
	svc := newProfileService(writer, nil)

	got, err := svc.UpdateUsername(context.Background(), "u1", "  newname  ")
	if err != nil {
		t.Fatalf("UpdateUsername: %v", err)
	}
	if got.Username != "newname" || writer.username != "newname" || writer.calls != 1 {
		t.Fatalf("updated=%+v writer=%+v calls=%d", got, writer, writer.calls)
	}
}

func TestUpdateUsernameRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"", "ab", "has space", "中文名", "abcdefghijklmnopqrstuvwxyz1234567"} {
		writer := &profileFakeWriter{}
		svc := newProfileService(writer, nil)
		_, err := svc.UpdateUsername(context.Background(), "u1", raw)
		if err == nil {
			t.Errorf("username %q must be rejected", raw)
			continue
		}
		p := problem.AsError(err)
		if p == nil || p.Code != problem.Unprocessable || p.Status != 422 {
			t.Errorf("username %q problem = %+v, want 422 UNPROCESSABLE", raw, p)
		}
		if writer.calls != 0 {
			t.Errorf("username %q reached the writer despite validation failure", raw)
		}
	}
}

func TestUpdateUsernamePropagatesConflict(t *testing.T) {
	t.Parallel()
	writer := &profileFakeWriter{err: domain.ErrUsernameTaken}
	svc := newProfileService(writer, nil)
	_, err := svc.UpdateUsername(context.Background(), "u1", "taken")
	if !errors.Is(err, domain.ErrUsernameTaken) {
		t.Fatalf("err = %v, want ErrUsernameTaken", err)
	}
}

func TestUpdateUsernamePropagatesTxFailure(t *testing.T) {
	t.Parallel()
	boom := errors.New("tx down")
	writer := &profileFakeWriter{}
	svc := newProfileService(writer, boom)
	if _, err := svc.UpdateUsername(context.Background(), "u1", "newname"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the tx failure", err)
	}
	if writer.calls != 0 {
		t.Fatalf("writer called despite tx failure")
	}
}

type nameFakeWriter struct {
	updates map[string]string
	calls   int
	err     error
}

func (w *nameFakeWriter) UpdateNames(_ context.Context, updates map[string]string) (int64, error) {
	w.calls++
	w.updates = updates
	return int64(len(updates)), w.err
}

func TestNameSyncerProjectsRosterNames(t *testing.T) {
	t.Parallel()
	writer := &nameFakeWriter{}
	syncer := app.NewNameSyncer(writer)
	updates := map[string]string{"u1": "张三", "u2": "李四"}
	if err := syncer.SyncNamesFromRoster(context.Background(), updates); err != nil {
		t.Fatalf("SyncNamesFromRoster: %v", err)
	}
	if writer.calls != 1 || len(writer.updates) != 2 || writer.updates["u2"] != "李四" {
		t.Fatalf("writer=%+v", writer)
	}
	// Empty roster slice / no claimed users: no write.
	if err := syncer.SyncNamesFromRoster(context.Background(), nil); err != nil {
		t.Fatalf("empty sync: %v", err)
	}
	if writer.calls != 1 {
		t.Fatalf("empty sync must not touch the writer (calls=%d)", writer.calls)
	}
}
