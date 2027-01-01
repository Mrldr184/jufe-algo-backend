package app

import (
	"context"
)

// PlatformDataPurger removes every OJD row of one (user, platform) pair.
//
// Used by OJI's unbind/rebind flow (《用户与登录》): the caller opens ONE transaction
// through platform/db.WithTx and calls this port in it, so binding/sync-state
// cleanup and OJD data cleanup commit atomically. Implementations must resolve
// the ambient transaction from the context (《代码怎么组织》) and MUST NOT open their own
// transaction.
//
// Tables (all keyed by user + platform):
//   - ojdata.submissions
//   - ojdata.platform_snapshots

//   - ojdata.contest_participations (joined to ojdata.contests for the platform —
//     this table has no platform column of its own)
//
// Idempotent: deleting nothing is not an error, so a retried unbind is safe.
//
// The return value is the number of ojdata.submissions rows removed: OJI records it
// in the unbind audit row, since the hard delete leaves no row to inspect afterwards
// (《用户与登录》). Snapshots and contest participations are deleted too but not counted.
type PlatformDataPurger interface {
	PurgePlatformData(ctx context.Context, userID string, platform string) (int64, error)
}

// UserDataPurger removes every OJD row owned by one user on account deletion
// (《用户与登录》).
//
// It is deliberately separate from PlatformDataPurger (unbind/rebind, 《用户与登录》):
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
