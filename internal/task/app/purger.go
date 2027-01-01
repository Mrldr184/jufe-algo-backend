package app

import (
	"context"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/tx"
)

// Purger deletes one user's TASK rows for account deletion (《用户与登录》).
//
// Ownership (《数据长什么样》): only task.task_checks rows are user-owned. Tasks, items and
// targets belong to the task creator and members are resolved live, so deleting
// an account must NOT delete tasks or change their targets.
//
// It runs inside IAM's deletion transaction; tx.Runner.WithTx is re-entrant, so
// the same implementation also works standalone.
type Purger struct {
	tx     tx.Runner
	checks UserCheckRepo
}

// NewPurger wires the account-deletion purger.
func NewPurger(tx tx.Runner, checks UserCheckRepo) *Purger {
	return &Purger{tx: tx, checks: checks}
}

// DeleteUserData removes the user's manual confirmations (idempotent).
func (p *Purger) DeleteUserData(ctx context.Context, userID string) error {
	return p.tx.WithTx(ctx, func(ctx context.Context) error {
		_, err := p.checks.DeleteByUser(ctx, userID)
		return err
	})
}

// iam.app.Purger compile-time assertion (signature source of truth).
var _ iamapp.Purger = (*Purger)(nil)
