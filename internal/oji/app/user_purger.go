package app

// OJI account-deletion purger (08 §2.18: bindings, authorizations, sync state,
// sessions and receipts are user-owned).
//
// The repository joins IAM's ambient transaction, so this is DB-only and
// idempotent; OJI never touches the ojdata schema (OJD's purger owns that).

import "context"

// UserPurgeRepo removes every OJ-owned row of one user on the ambient tx.
type UserPurgeRepo interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// UserPurger adapts the repository to IAM's Purger port.
type UserPurger struct {
	repo UserPurgeRepo
}

// NewUserPurger builds the OJI account-deletion purger.
func NewUserPurger(repo UserPurgeRepo) *UserPurger {
	return &UserPurger{repo: repo}
}

// DeleteUserData implements iam/app.Purger.
func (p *UserPurger) DeleteUserData(ctx context.Context, userID string) error {
	return p.repo.DeleteUserData(ctx, userID)
}
