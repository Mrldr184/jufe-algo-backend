package app

// ORG account-deletion purger (《用户与登录》: the eight domain purgers).
//
// IAM calls DeleteUserData inside its soft-delete transaction, so this code is
// DB-only and idempotent: deleting a missing membership is success. ORG is the
// only writer of org.memberships (ADR-019), hence the purge must live here.

import (
	"context"

	iamapp "jufe-algo/internal/iam/app"

	"jufe-algo/internal/platform/tx"
)

// Purger removes one user's ORG rows.
type Purger struct {
	tx      tx.Runner
	members MembershipRepo
}

// NewPurger wires the account-deletion purger.
func NewPurger(tx tx.Runner, members MembershipRepo) *Purger {
	return &Purger{tx: tx, members: members}
}

// DeleteUserData removes the user's membership (both admin and elective class
// columns live on the same row) in the ambient transaction.
func (p *Purger) DeleteUserData(ctx context.Context, userID string) error {
	return p.tx.WithTx(ctx, func(txCtx context.Context) error {
		return p.members.Delete(txCtx, userID)
	})
}

// iam.app.Purger compile-time assertion (signature source of truth).
var _ iamapp.Purger = (*Purger)(nil)
