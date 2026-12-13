package app_test

// L2: self-registration must mark the password as user-set.
//
// The claim and teacher-invite flows let the user choose the password, so the
// account must not be treated as "still on a machine-issued password" on the
// first login (08 §2.1 forced-change gate). These tests pin the explicit
// passwordChangedAt argument passed to the writer; the HTTP/db behavior is
// covered by test/api/self_registration_password_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/iam/app"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/platform/tx"
)

type regFakeUsers struct{}

func (regFakeUsers) FindByID(context.Context, string) (app.User, error) {
	return app.User{}, domain.ErrUserNotFound
}
func (regFakeUsers) FindByUsername(context.Context, string) (app.User, error) {
	return app.User{}, domain.ErrUserNotFound
}
func (regFakeUsers) FindByStudentID(context.Context, string) (app.User, error) {
	return app.User{}, domain.ErrUserNotFound
}

type regFakeWriter struct {
	inserted  app.NewUser
	changedAt *time.Time
}

func (w *regFakeWriter) Insert(_ context.Context, user app.NewUser, passwordChangedAt *time.Time) (app.User, error) {
	w.inserted = user
	w.changedAt = passwordChangedAt
	return app.User{
		ID: "01920000-0000-7000-8000-000000000010", Username: user.Username, Name: user.Name,
		Role: user.Role, Status: user.Status, PasswordHash: user.PasswordHash,
		StudentID: user.StudentID, PasswordChangedAt: passwordChangedAt,
	}, nil
}
func (w *regFakeWriter) UpdateUsername(context.Context, string, string) (app.User, error) {
	return app.User{}, errors.New("unused")
}
func (w *regFakeWriter) UpdatePassword(context.Context, app.PasswordUpdate) error {
	return errors.New("unused")
}
func (w *regFakeWriter) UpdateRoleStatus(context.Context, string, string, string) error {
	return errors.New("unused")
}
func (w *regFakeWriter) SoftDelete(context.Context, string, time.Time) error {
	return errors.New("unused")
}

type regFakeTx struct{}

func (regFakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }
func (regFakeTx) AfterCommit(context.Context, tx.Hook) error                       { return nil }

type regFakeIDs struct{}

func (regFakeIDs) New() (uuid.UUID, error) { return uuid.Nil, nil }

type regFakeHasher struct{}

func (regFakeHasher) Hash(password string) (string, error) { return "hashed:" + password, nil }

type regFakeClock struct{ now time.Time }

func (c regFakeClock) Now() time.Time { return c.now }

type regFakeInvites struct{ code string }

func (f regFakeInvites) Get(context.Context, string) (json.RawMessage, error) {
	const salt = "00112233445566778899aabbccddeeff"
	hash, err := app.HashInviteCode(salt, f.code)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"salt": salt, "hash": hash})
}

func regLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestCreateStudentMarksPasswordAsUserSet(t *testing.T) {
	t.Parallel()
	fixed := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	writer := &regFakeWriter{}
	svc := app.NewRegistrationService(regFakeUsers{}, writer, regFakeTx{}, regFakeIDs{},
		regFakeHasher{}, nil, regFakeClock{now: fixed}, nil, regLogger())

	created, err := svc.CreateStudent(context.Background(), app.StudentRegistration{
		Username: "self_student", Name: "自主学生", Password: "self-student-password-2026",
		StudentID: "2202506853",
	})
	if err != nil {
		t.Fatalf("CreateStudent: %v", err)
	}
	if writer.changedAt == nil || !writer.changedAt.Equal(fixed) {
		t.Fatalf("Insert passwordChangedAt = %v, want the registration time %v", writer.changedAt, fixed)
	}
	if created.MustChangePassword() {
		t.Fatalf("claim registration must not be flagged as machine-issued")
	}
	if writer.inserted.StudentID == nil || *writer.inserted.StudentID != "2202506853" {
		t.Fatalf("Insert student_id = %v, want 2202506853", writer.inserted.StudentID)
	}
}

func TestRegisterTeacherMarksPasswordAsUserSet(t *testing.T) {
	t.Parallel()
	fixed := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	writer := &regFakeWriter{}
	svc := app.NewRegistrationService(regFakeUsers{}, writer, regFakeTx{}, regFakeIDs{},
		regFakeHasher{}, regFakeInvites{code: "invite-code-2026"}, regFakeClock{now: fixed}, nil, regLogger())

	created, err := svc.RegisterTeacher(context.Background(), app.TeacherRegistration{
		InviteCode: "invite-code-2026", Username: "self_teacher", Name: "自主教师",
		Password: "self-teacher-password-2026",
	})
	if err != nil {
		t.Fatalf("RegisterTeacher: %v", err)
	}
	if writer.changedAt == nil || !writer.changedAt.Equal(fixed) {
		t.Fatalf("Insert passwordChangedAt = %v, want the registration time %v", writer.changedAt, fixed)
	}
	if created.MustChangePassword() {
		t.Fatalf("teacher registration must not be flagged as machine-issued")
	}
}
