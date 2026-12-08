package tx

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
)

// fakeTx embeds pgx.Tx (nil) so the full interface is satisfied, and overrides
// the methods the manager actually calls.
type fakeTx struct {
	pgx.Tx

	mu          sync.Mutex
	commits     int
	rollbacks   int
	commitErr   error
	rollbackErr error
}

func (f *fakeTx) Commit(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commits++
	return f.commitErr
}

func (f *fakeTx) Rollback(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rollbacks++
	return f.rollbackErr
}

func (f *fakeTx) counters() (commits, rollbacks int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commits, f.rollbacks
}

// fakeBeginner returns the same fakeTx for every Begin and records the calls.
type fakeBeginner struct {
	mu    sync.Mutex
	tx    *fakeTx
	err   error
	begun int
}

func (b *fakeBeginner) Begin(context.Context) (pgx.Tx, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.begun++
	if b.err != nil {
		return nil, b.err
	}
	return b.tx, nil
}

func (b *fakeBeginner) beginCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.begun
}

var errBegin = errors.New("begin failed")
