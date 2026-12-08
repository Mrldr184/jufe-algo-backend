package tx

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func newManager(t *testing.T) (*Manager, *fakeTx, *fakeBeginner) {
	t.Helper()
	ft := &fakeTx{}
	fb := &fakeBeginner{tx: ft}
	return NewManager(fb, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))), ft, fb
}

// 1. commit on success.
func TestWithTxCommits(t *testing.T) {
	t.Parallel()
	m, ft, fb := newManager(t)
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		if _, ok := FromContext(ctx); !ok {
			t.Fatal("transaction missing from ctx inside WithTx")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithTx error: %v", err)
	}
	commits, rollbacks := ft.counters()
	if commits != 1 || rollbacks != 0 {
		t.Fatalf("commits/rollbacks = %d/%d, want 1/0", commits, rollbacks)
	}
	if fb.beginCount() != 1 {
		t.Fatalf("begin count = %d, want 1", fb.beginCount())
	}
}

// 2. rollback on error, error preserved.
func TestWithTxRollsBackOnError(t *testing.T) {
	t.Parallel()
	m, ft, _ := newManager(t)
	wantErr := errors.New("boom")
	err := m.WithTx(context.Background(), func(context.Context) error { return wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	commits, rollbacks := ft.counters()
	if commits != 0 || rollbacks != 1 {
		t.Fatalf("commits/rollbacks = %d/%d, want 0/1", commits, rollbacks)
	}
}

// 3. nested WithTx reuses the outer transaction (no savepoint, single commit).
func TestWithTxNestedReusesOuter(t *testing.T) {
	t.Parallel()
	m, ft, fb := newManager(t)
	var innerHasTx bool
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		return m.WithTx(ctx, func(innerCtx context.Context) error {
			innerHasTx = func() bool { _, ok := FromContext(innerCtx); return ok }()
			return m.WithTx(innerCtx, func(context.Context) error { return nil })
		})
	})
	if err != nil {
		t.Fatalf("WithTx error: %v", err)
	}
	if !innerHasTx {
		t.Fatal("nested WithTx ctx missing transaction")
	}
	if fb.beginCount() != 1 {
		t.Fatalf("begin count = %d, want 1 (nested must reuse)", fb.beginCount())
	}
	commits, rollbacks := ft.counters()
	if commits != 1 || rollbacks != 0 {
		t.Fatalf("commits/rollbacks = %d/%d, want 1/0", commits, rollbacks)
	}
}

// 4. inner error bubbles to the outermost call which performs the rollback.
func TestWithTxInnerErrorBubblesToOuterRollback(t *testing.T) {
	t.Parallel()
	m, ft, _ := newManager(t)
	wantErr := errors.New("inner")
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		return m.WithTx(ctx, func(context.Context) error { return wantErr })
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	commits, rollbacks := ft.counters()
	if commits != 0 || rollbacks != 1 {
		t.Fatalf("commits/rollbacks = %d/%d, want 0/1", commits, rollbacks)
	}
}

// 5. AfterCommit runs only after the outermost commit, in registration order.
func TestAfterCommitOrderAndTiming(t *testing.T) {
	t.Parallel()
	m, ft, _ := newManager(t)
	var order []string
	var txVisibleInHook bool
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		if err := AfterCommit(ctx, func(hookCtx context.Context) error {
			commits, _ := ft.counters()
			if commits != 1 {
				t.Errorf("hook ran before commit: commits=%d", commits)
			}
			_, txVisibleInHook = FromContext(hookCtx)
			order = append(order, "first")
			return nil
		}); err != nil {
			return err
		}
		return m.WithTx(ctx, func(inner context.Context) error {
			return AfterCommit(inner, func(context.Context) error {
				order = append(order, "second")
				return nil
			})
		})
	})
	if err != nil {
		t.Fatalf("WithTx error: %v", err)
	}
	if strings.Join(order, ",") != "first,second" {
		t.Fatalf("hook order = %v, want [first second]", order)
	}
	if txVisibleInHook {
		t.Fatal("AfterCommit hook received a context that still carries the transaction")
	}
}

// 6. AfterCommit hooks are discarded on rollback.
func TestAfterCommitSkippedOnRollback(t *testing.T) {
	t.Parallel()
	m, _, _ := newManager(t)
	called := false
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		if err := AfterCommit(ctx, func(context.Context) error { called = true; return nil }); err != nil {
			return err
		}
		return errors.New("abort")
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	if called {
		t.Fatal("AfterCommit hook ran despite rollback")
	}
}

// 7. hook failure is logged, not returned.
func TestAfterCommitHookFailureIsWarned(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ft := &fakeTx{}
	m := NewManager(&fakeBeginner{tx: ft}, logger)
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		return AfterCommit(ctx, func(context.Context) error { return errors.New("hook failed") })
	})
	if err != nil {
		t.Fatalf("WithTx must not fail on hook error, got %v", err)
	}
	if !strings.Contains(buf.String(), "after-commit hook failed") {
		t.Fatalf("expected warning log, got %q", buf.String())
	}
	commits, _ := ft.counters()
	if commits != 1 {
		t.Fatalf("commits = %d, want 1", commits)
	}
}

// 8. WithoutTx strips the transaction; goroutines do not inherit it.
func TestWithoutTxStripsTransaction(t *testing.T) {
	t.Parallel()
	m, _, _ := newManager(t)
	err := m.WithTx(context.Background(), func(ctx context.Context) error {
		clean := WithoutTx(ctx)
		if _, ok := FromContext(clean); ok {
			t.Fatal("WithoutTx ctx still carries a transaction")
		}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := FromContext(clean); ok {
				t.Error("goroutine inherited the transaction")
			}
		}()
		wg.Wait()
		return nil
	})
	if err != nil {
		t.Fatalf("WithTx error: %v", err)
	}
}

// 9. AfterCommit outside a transaction runs immediately.
func TestAfterCommitOutsideTxRunsImmediately(t *testing.T) {
	t.Parallel()
	called := false
	if err := AfterCommit(context.Background(), func(ctx context.Context) error {
		called = true
		if _, ok := FromContext(ctx); ok {
			t.Error("immediate hook ctx carries a transaction")
		}
		return nil
	}); err != nil {
		t.Fatalf("AfterCommit error: %v", err)
	}
	if !called {
		t.Fatal("AfterCommit outside tx did not run immediately")
	}
}

// 10. begin failure is surfaced with context.
func TestWithTxBeginFailure(t *testing.T) {
	t.Parallel()
	ft := &fakeTx{}
	m := NewManager(&fakeBeginner{tx: ft, err: errBegin}, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	err := m.WithTx(context.Background(), func(context.Context) error {
		t.Fatal("body must not run when Begin fails")
		return nil
	})
	if !errors.Is(err, errBegin) {
		t.Fatalf("err = %v, want %v", err, errBegin)
	}
}

// 11. panic in body rolls back and re-panics.
func TestWithTxPanicRollsBack(t *testing.T) {
	t.Parallel()
	m, ft, _ := newManager(t)
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic to propagate")
		}
		commits, rollbacks := ft.counters()
		if commits != 0 || rollbacks != 1 {
			t.Fatalf("commits/rollbacks = %d/%d, want 0/1", commits, rollbacks)
		}
	}()
	_ = m.WithTx(context.Background(), func(context.Context) error { panic("boom") })
}

// 12. table-driven outcome matrix: nested depth x body error x hook order.
func TestWithTxOutcomeMatrix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		depth      int
		bodyErr    error
		wantCommit int
		wantRoll   int
		wantHooks  int
	}{
		{name: "depth1 success", depth: 1, wantCommit: 1, wantHooks: 1},
		{name: "depth1 error", depth: 1, bodyErr: errors.New("e"), wantRoll: 1},
		{name: "depth2 success", depth: 2, wantCommit: 1, wantHooks: 2},
		{name: "depth3 success", depth: 3, wantCommit: 1, wantHooks: 3},
		{name: "depth2 inner error", depth: 2, bodyErr: errors.New("e"), wantRoll: 1},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, ft, _ := newManager(t)
			var hooks int
			var run func(ctx context.Context, left int) error
			run = func(ctx context.Context, left int) error {
				if err := AfterCommit(ctx, func(context.Context) error { hooks++; return nil }); err != nil {
					return err
				}
				if left == 1 {
					return tc.bodyErr
				}
				return m.WithTx(ctx, func(inner context.Context) error { return run(inner, left-1) })
			}
			err := m.WithTx(context.Background(), func(ctx context.Context) error { return run(ctx, tc.depth) })
			if tc.bodyErr != nil && err == nil {
				t.Fatal("expected error, got nil")
			}
			commits, rollbacks := ft.counters()
			if commits != tc.wantCommit || rollbacks != tc.wantRoll {
				t.Fatalf("commits/rollbacks = %d/%d, want %d/%d", commits, rollbacks, tc.wantCommit, tc.wantRoll)
			}
			if hooks != tc.wantHooks {
				t.Fatalf("hooks = %d, want %d", hooks, tc.wantHooks)
			}
		})
	}
}
