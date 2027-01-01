// Package tx implements the context-carried transaction contract from
// 《代码怎么组织》 #4 and 《代码怎么组织》:
//
//   - WithTx opens a pgx.Tx and stores it in the context.
//   - Nested WithTx calls reuse the outer transaction (no savepoint).
//   - Errors bubble up; only the outermost call commits or rolls back.
//   - AfterCommit hooks run only after the outermost commit, in registration
//     order, with a context that no longer carries the transaction.
//   - WithoutTx strips the transaction so goroutines / River workers never
//     inherit it.
//
// The package is storage-agnostic: it only needs a Beginner (pgxpool.Pool
// satisfies it), which keeps the whole contract unit-testable without Postgres.
package tx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5"
)

// Beginner starts a transaction. *pgxpool.Pool satisfies this interface.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Hook is a post-commit side effect (audit write, local cache invalidation,
// file deletion). Hook failures are logged, never returned to the caller.
type Hook func(ctx context.Context) error

// state lives in the context for the duration of one outer transaction.
type state struct {
	tx pgx.Tx

	mu    sync.Mutex
	hooks []Hook
}

type contextKey struct{}

// FromContext returns the transaction carried by ctx, if any.
func FromContext(ctx context.Context) (pgx.Tx, bool) {
	st, ok := stateFrom(ctx)
	if !ok {
		return nil, false
	}
	return st.tx, true
}

// WithoutTx returns a context with the transaction (and its hook list) removed.
// Use it before spawning goroutines or handing ctx to River workers.
func WithoutTx(ctx context.Context) context.Context {
	if _, ok := stateFrom(ctx); !ok {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, (*state)(nil))
}

// AfterCommit registers fn to run after the outermost transaction commits.
// Outside a transaction it runs immediately so callers need no special case.
func AfterCommit(ctx context.Context, fn Hook) error {
	if fn == nil {
		return errors.New("tx: nil AfterCommit hook")
	}
	st, ok := stateFrom(ctx)
	if !ok {
		return fn(WithoutTx(ctx))
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.hooks = append(st.hooks, fn)
	return nil
}

// Manager owns the logger used to warn about failing AfterCommit hooks.
type Manager struct {
	beginner Beginner
	logger   *slog.Logger
}

// NewManager builds a transaction manager.
func NewManager(beginner Beginner, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{beginner: beginner, logger: logger}
}

// WithTx runs fn inside a transaction. Nested calls reuse the outer one.
func (m *Manager) WithTx(ctx context.Context, fn func(context.Context) error) error {
	if fn == nil {
		return errors.New("tx: nil transaction body")
	}
	// Nested: reuse the outer transaction, never open a savepoint.
	if _, ok := stateFrom(ctx); ok {
		return fn(ctx)
	}
	if m.beginner == nil {
		return errors.New("tx: no beginner configured")
	}
	pgxTx, err := m.beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	st := &state{tx: pgxTx}
	txCtx := context.WithValue(ctx, contextKey{}, st)
	// Never let a rollback hang on a cancelled request context.
	cleanupCtx := context.WithoutCancel(ctx)

	defer func() {
		if p := recover(); p != nil {
			_ = pgxTx.Rollback(cleanupCtx)
			panic(p)
		}
	}()

	if err := fn(txCtx); err != nil {
		if rbErr := pgxTx.Rollback(cleanupCtx); rbErr != nil {
			return errors.Join(err, fmt.Errorf("rollback transaction: %w", rbErr))
		}
		return err
	}
	if err := pgxTx.Commit(cleanupCtx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	m.runHooks(cleanupCtx, st)
	return nil
}

// runHooks executes registered hooks in order, logging failures only (《代码怎么组织》 #5).
func (m *Manager) runHooks(ctx context.Context, st *state) {
	st.mu.Lock()
	hooks := append([]Hook(nil), st.hooks...)
	st.hooks = nil
	st.mu.Unlock()

	base := WithoutTx(ctx)
	for i, hook := range hooks {
		if err := hook(base); err != nil {
			m.logger.Warn("after-commit hook failed",
				"hook_index", i, "error", err)
		}
	}
}

func stateFrom(ctx context.Context) (*state, bool) {
	st, ok := ctx.Value(contextKey{}).(*state)
	if !ok || st == nil {
		return nil, false
	}
	return st, true
}

// Runner is the single transaction seam shared by every domain use case. It is
// satisfied by *Manager and by *db.DB; tests inject a fake that runs or fails the
// callback without PostgreSQL.
type Runner interface {
	WithTx(ctx context.Context, fn func(context.Context) error) error
}
