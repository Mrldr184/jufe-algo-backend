// Package repo adapts content sqlc queries to the CNT app ports.
//
// It owns the content schema only (ADR-007). Every call resolves the ambient
// pgx.Tx from the context, so use cases never pass a transaction explicitly and
// IAM's account deletion can compose the Purger into its own tx (《代码怎么组织》).
package repo

import (
	"context"

	contentrepo "jufe-algo/internal/content/internal/repo/db"
)

// Source resolves the sqlc query handle for the current context: the ambient
// transaction when one is open, the pool otherwise.
type Source func(context.Context) contentrepo.DBTX
