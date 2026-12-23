package repo

// Platform-scoped account operations shared by the unified unbind command
// (《用户与登录》): lookup/delete by (user, platform), slot lock, orphan state check and
// the authorization count used for 404 classification and audit detail.

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
)

// GetByUserPlatform loads one binding by (user, platform); a missing row is
// app.ErrAccountNotFound.
func (r *AccountRepo) GetByUserPlatform(ctx context.Context, userID, platform string) (app.Account, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return app.Account{}, app.ErrAccountNotFound
	}
	row, err := r.queries(ctx).GetPlatformAccountByUserPlatform(ctx,
		ojirepo.GetPlatformAccountByUserPlatformParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Account{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.Account{}, err
	}
	return accountFromRow(row), nil
}

// HasSyncState reports whether an orphan sync_states row exists for (user, platform).
func (r *AccountRepo) HasSyncState(ctx context.Context, userID, platform string) (bool, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return false, nil
	}
	_, err = r.queries(ctx).GetSyncState(ctx, ojirepo.GetSyncStateParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("oji: has sync state: %w", err)
	}
	return true, nil
}

// LockPlatformSlot takes the transaction-scoped advisory lock of one (user, platform)
// slot. It reuses the same SQL/key as plugin grant/exchange (LockPluginAuthorizationSlot):
// unbind, revoke, page submission and authorization creation all serialise on it.
func (r *AccountRepo) LockPlatformSlot(ctx context.Context, userID, platform string) error {
	if err := r.queries(ctx).LockPluginAuthorizationSlot(ctx, userID+":"+platform); err != nil {
		return fmt.Errorf("oji: lock platform slot: %w", err)
	}
	return nil
}

// DeleteByUserPlatform removes the platform_accounts row and its sync_states row of one
// (user, platform) pair on the ambient transaction. Both deletes are no-ops when the
// rows do not exist (pure-plugin unbind).
func (r *AccountRepo) DeleteByUserPlatform(ctx context.Context, userID, platform string) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("oji: parse user id: %w", err)
	}
	queries := r.queries(ctx)
	if err := queries.DeleteSyncState(ctx, ojirepo.DeleteSyncStateParams{
		UserID: parsed, Platform: platform,
	}); err != nil {
		return fmt.Errorf("oji: delete sync state: %w", err)
	}
	if err := queries.DeletePlatformAccountByUserPlatform(ctx,
		ojirepo.DeletePlatformAccountByUserPlatformParams{UserID: parsed, Platform: platform}); err != nil {
		return fmt.Errorf("oji: delete platform account: %w", err)
	}
	return nil
}

// CountPluginAuthorizations counts the plugin authorization rows of one (user, platform).
func (r *AccountRepo) CountPluginAuthorizations(ctx context.Context, userID, platform string) (int64, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return 0, fmt.Errorf("oji: parse user id: %w", err)
	}
	var count int64
	if err := r.src(ctx).QueryRow(ctx,
		`SELECT count(*) FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2`,
		parsed, platform).Scan(&count); err != nil {
		return 0, fmt.Errorf("oji: count plugin authorizations: %w", err)
	}
	return count, nil
}

// DeletePluginData removes plugin authorizations, sessions, runs and page receipts of one
// (user, platform) pair on the ambient transaction (unbind, 《用户与登录》). Pages follow their
// run through ON DELETE CASCADE; the order keeps the FK graph satisfied (I-170).
//
// It returns how many authorization rows were removed. The count is read in the same
// transaction right before the deletes so the unbind audit row reports what this
// unbind actually cleared; the conditional deletes below cannot return it (sqlc
// declares them :exec).
func (r *AccountRepo) DeletePluginData(ctx context.Context, userID, platform string) (int64, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return 0, fmt.Errorf("oji: parse user id: %w", err)
	}
	authorizations, err := r.CountPluginAuthorizations(ctx, userID, platform)
	if err != nil {
		return 0, err
	}
	queries := r.queries(ctx)
	if err := queries.DeletePluginSyncRunsByUserPlatform(ctx,
		ojirepo.DeletePluginSyncRunsByUserPlatformParams{UserID: parsed, Platform: platform}); err != nil {
		return 0, fmt.Errorf("oji: delete plugin sync runs: %w", err)
	}
	if err := queries.DeletePluginSyncSessionsByUserPlatform(ctx,
		ojirepo.DeletePluginSyncSessionsByUserPlatformParams{UserID: parsed, Platform: platform}); err != nil {
		return 0, fmt.Errorf("oji: delete plugin sync sessions: %w", err)
	}
	if err := queries.DeletePluginAuthorizationsByUserPlatform(ctx,
		ojirepo.DeletePluginAuthorizationsByUserPlatformParams{UserID: parsed, Platform: platform}); err != nil {
		return 0, fmt.Errorf("oji: delete plugin authorizations: %w", err)
	}
	return authorizations, nil
}
