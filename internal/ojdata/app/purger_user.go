package app

import "context"

// UserDataPurger removes every OJD row owned by one user on account deletion
// (08 §2.18 / 06 W2-07).
//
// It is deliberately separate from PlatformDataPurger (unbind/rebind, 08 §2.6-3):
// this port covers ALL platforms and the user-scoped OJD tables.
//
// Transaction contract: the caller (IAM's DeleteService) opens ONE transaction and
// calls this port inside it; implementations must resolve the ambient transaction
// from the context and MUST NOT open their own transaction. Every statement filters
// user_id, so a purge can never touch another user's rows.
//
// Idempotent: deleting nothing is not an error, so a retried account deletion is safe.
type UserDataPurger interface {
	DeleteUserData(ctx context.Context, userID string) error
}
