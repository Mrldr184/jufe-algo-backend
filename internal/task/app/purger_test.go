package app_test

import (
	"context"
	"errors"
	"testing"

	taskapp "jufe-algo/internal/task/app"
)

// fakeTx records transaction usage and runs the callback inline.
type fakeTx struct {
	calls int
	err   error
}

func (f *fakeTx) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	return fn(ctx)
}

// fakeChecks is the narrow account-deletion port; it deliberately implements
// nothing else, so the test proves the purger only touches task_checks.
type fakeChecks struct {
	users   []string
	deleted int64
	err     error
}

func (f *fakeChecks) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	f.users = append(f.users, userID)
	return f.deleted, f.err
}

func TestPurgerDeletesOnlyUserChecksAndIsIdempotent(t *testing.T) {
	tx := &fakeTx{}
	checks := &fakeChecks{deleted: 2}
	purger := taskapp.NewPurger(tx, checks)

	if err := purger.DeleteUserData(context.Background(), "user-1"); err != nil {
		t.Fatalf("first delete: %v", err)
	}
	if tx.calls != 1 {
		t.Fatalf("transaction calls = %d, want 1", tx.calls)
	}
	if len(checks.users) != 1 || checks.users[0] != "user-1" {
		t.Fatalf("deleted users = %v, want [user-1]", checks.users)
	}

	// Idempotent: a second run deletes nothing but still succeeds.
	checks.deleted = 0
	if err := purger.DeleteUserData(context.Background(), "user-1"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if tx.calls != 2 || len(checks.users) != 2 {
		t.Fatalf("second delete did not reach the repo: tx=%d users=%v", tx.calls, checks.users)
	}
}

func TestPurgerPropagatesRepoError(t *testing.T) {
	checks := &fakeChecks{err: errors.New("boom")}
	purger := taskapp.NewPurger(&fakeTx{}, checks)
	if err := purger.DeleteUserData(context.Background(), "user-1"); !errors.Is(err, checks.err) {
		t.Fatalf("error = %v, want the repo error", err)
	}
}

func TestPurgerPropagatesTransactionError(t *testing.T) {
	txErr := errors.New("tx failed")
	checks := &fakeChecks{}
	purger := taskapp.NewPurger(&fakeTx{err: txErr}, checks)
	if err := purger.DeleteUserData(context.Background(), "user-1"); !errors.Is(err, txErr) {
		t.Fatalf("error = %v, want the tx error", err)
	}
	if len(checks.users) != 0 {
		t.Fatalf("repo must not run when the transaction fails: %v", checks.users)
	}
}
