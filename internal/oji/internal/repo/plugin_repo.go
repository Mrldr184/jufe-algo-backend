package repo

// 插件授权持久化适配（oj.plugin_authorizations）。
// 所有方法都从 ctx 取 ambient pgx.Tx（与 OJI 其它仓储一致），凭据只以 sha256 hex 落库。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// PluginRepo reads and writes oj.plugin_authorizations (and plugin sync sessions).
type PluginRepo struct {
	pool    *pgxpool.Pool
	queries *ojirepo.Queries
}

// NewPluginRepo builds the repository around a pgx pool.
func NewPluginRepo(pool *pgxpool.Pool) *PluginRepo {
	return &PluginRepo{pool: pool, queries: ojirepo.New(pool)}
}

func (r *PluginRepo) queriesFor(ctx context.Context) *ojirepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojirepo.New(ambient)
	}
	return r.queries
}

// LockSlot serializes the grant / token-exchange critical section of one
// (user, platform) pair on a transaction-scoped advisory lock (《数据从哪里来》).
//
// It MUST be called inside the caller's transaction and before any read or write
// of the authorization rows: under READ COMMITTED each statement takes a fresh
// snapshot, and the guarded UPDATE only locks the rows it matches, so two
// concurrent exchanges of two different PENDING rows would both pass their own
// NOT EXISTS and both commit an ACTIVE row. The lock is released by COMMIT /
// ROLLBACK and is not session-bound (PgBouncer transaction pooling is safe).
func (r *PluginRepo) LockSlot(ctx context.Context, userID, platform string) error {
	if err := r.queriesFor(ctx).LockPluginAuthorizationSlot(ctx, userID+":"+platform); err != nil {
		return fmt.Errorf("oji: lock plugin authorization slot: %w", err)
	}
	return nil
}

// InsertPersistent writes the PENDING authorization row (hashes only).
func (r *PluginRepo) Insert(ctx context.Context, in app.PluginAuthorization) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).InsertPluginAuthorization(ctx, ojirepo.InsertPluginAuthorizationParams{
		ID: uuidValue(in.ID), UserID: uuidValue(in.UserID), Platform: in.Platform,
		CodeHash: optionalText(&in.CodeHash), ClaimCodeHash: optionalText(&in.ClaimCodeHash),
		Challenge: optionalText(&in.Challenge), ClientKind: optionalText(in.ClientKind),
		ClientVersion: optionalText(in.ClientVersion), RiskVersion: optionalText(in.RiskVersion),
		CodeExpiresAt: in.CodeExpiresAt,
	})
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: insert plugin authorization: %w", err)
	}
	return pluginFromRow(row), nil
}

// ListByUser returns the caller's authorizations (newest first).
func (r *PluginRepo) ListByUser(ctx context.Context, userID string) ([]app.PluginAuthorization, error) {
	rows, err := r.queriesFor(ctx).ListPluginAuthorizationsByUser(ctx, uuidValue(userID))
	if err != nil {
		return nil, fmt.Errorf("oji: list plugin authorizations: %w", err)
	}
	out := make([]app.PluginAuthorization, 0, len(rows))
	for _, row := range rows {
		out = append(out, pluginFromRow(row))
	}
	return out, nil
}

// GetByID loads one authorization (owner check is the use case's job).
func (r *PluginRepo) GetByID(ctx context.Context, id string) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).GetPluginAuthorizationByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginAuthorizationNotFound
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: get plugin authorization: %w", err)
	}
	return pluginFromRow(row), nil
}

// Revoke flips the caller's authorization to REVOKED. The UPDATE is idempotent:
// an already-REVOKED row still matches (revoked_at keeps the first value), so a
// repeated DELETE reaches the 204 answer required by the contract. 0 rows means
// "missing or not yours" and stays a 404 (no existence leak).
func (r *PluginRepo) Revoke(ctx context.Context, id, userID string) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).RevokePluginAuthorization(ctx, ojirepo.RevokePluginAuthorizationParams{
		ID: uuidValue(id), UserID: uuidValue(userID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginAuthorizationNotFound
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: revoke plugin authorization: %w", err)
	}
	return pluginFromRow(row), nil
}

// TerminateSyncByAuthorization closes the in-flight sync work of one authorization
// on the ambient transaction: ACTIVE sessions become TERMINATED and RUNNING runs become
// TERMINATED with completion_reason=revoked. Idempotent (guards restrict the updates to
// ACTIVE/RUNNING rows) and called by PluginAuthService.Revoke under the slot lock.
func (r *PluginRepo) TerminateSyncByAuthorization(ctx context.Context, authorizationID string, at time.Time) error {
	queries := r.queriesFor(ctx)
	params := ojirepo.TerminatePluginSyncSessionsByAuthorizationParams{
		AuthorizationID: uuidValue(authorizationID), NowAt: at.UTC(),
	}
	if err := queries.TerminatePluginSyncSessionsByAuthorization(ctx, params); err != nil {
		return fmt.Errorf("oji: terminate plugin sync sessions by authorization: %w", err)
	}
	if err := queries.TerminatePluginSyncRunsByAuthorization(ctx,
		ojirepo.TerminatePluginSyncRunsByAuthorizationParams{
			AuthorizationID: uuidValue(authorizationID), NowAt: at.UTC(),
		}); err != nil {
		return fmt.Errorf("oji: terminate plugin sync runs by authorization: %w", err)
	}
	return nil
}

// ActiveExists reports whether the caller currently holds a live device token for
// the platform (ACTIVE, unrevoked and unexpired at now). Contract
// private.yaml#postPluginAuthorization: a second grant for the same platform answers
// 409 while an effective grant exists (《数据从哪里来》); expired rows do not block.
func (r *PluginRepo) ActiveExists(ctx context.Context, userID, platform string, now time.Time) (bool, error) {
	active, err := r.queriesFor(ctx).ActivePluginAuthorizationExists(ctx,
		ojirepo.ActivePluginAuthorizationExistsParams{
			UserID: uuidValue(userID), Platform: platform, Now: now,
		})
	if err != nil {
		return false, fmt.Errorf("oji: check active plugin authorization: %w", err)
	}
	return active, nil
}

// ActiveExistsExcept reports whether another effective authorization (id != exceptID)
// exists for the caller's (user, platform) at now. The guarded activation UPDATE
// returns 0 rows both for "code already used/expired" and for "another token is
// live"; the use case uses this to answer 409 (revoke first) instead of 422
// (invalid code), while excluding the row being exchanged so a replay of a
// consumed code stays 422. Expired rows do not count as blocking.
func (r *PluginRepo) ActiveExistsExcept(ctx context.Context, userID, platform, exceptID string, now time.Time) (bool, error) {
	active, err := r.queriesFor(ctx).ActivePluginAuthorizationExistsExcept(ctx,
		ojirepo.ActivePluginAuthorizationExistsExceptParams{
			UserID: uuidValue(userID), Platform: platform, Now: now, ID: uuidValue(exceptID),
		})
	if err != nil {
		return false, fmt.Errorf("oji: check other active plugin authorization: %w", err)
	}
	return active, nil
}

// Claim consumes the one-time claim code atomically (0 rows = replayed/expired).
func (r *PluginRepo) Claim(ctx context.Context, claimCodeHash string) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).ClaimPluginCode(ctx, optionalText(&claimCodeHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginClaimConflict
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: claim plugin code: %w", err)
	}
	return pluginFromRow(row), nil
}

// Activate exchanges the one-time code for a device token.
//
// The UPDATE carries the single-ACTIVE guard in the same statement and evaluates
// every time boundary at now (《数据从哪里来》): 0 rows means either the code is
// invalid/consumed/expired OR another effective ACTIVE authorization exists. The
// use case tells them apart (409 vs 422).
func (r *PluginRepo) Activate(ctx context.Context, codeHash, userID, platform, tokenHash,
	clientKind, clientVersion string, expiresAt, now time.Time) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).ActivatePluginAuthorization(ctx, ojirepo.ActivatePluginAuthorizationParams{
		CodeHash: codeHash, UserID: uuidValue(userID), Platform: platform,
		TokenHash: tokenHash, Now: now, ExpiresAt: expiresAt,
		ClientKind: optionalText(&clientKind), ClientVersion: optionalText(&clientVersion),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginCodeInvalid
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: activate plugin authorization: %w", err)
	}
	return pluginFromRow(row), nil
}

// ByTokenHash resolves a device token for fail-closed auth.
func (r *PluginRepo) ByTokenHash(ctx context.Context, tokenHash string) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).GetPluginAuthorizationByTokenHash(ctx, optionalText(&tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginTokenInvalid
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: get plugin authorization by token: %w", err)
	}
	return pluginFromRow(row), nil
}

// Touch records last_used_at (hot path, best effort by caller).
func (r *PluginRepo) Touch(ctx context.Context, id string) error {
	return r.queriesFor(ctx).TouchPluginAuthorization(ctx, uuidValue(id))
}

// pluginFromRow maps the sqlc row onto the app model (never carries plaintext).
//
// The credential hashes and the PKCE challenge MUST be mapped: token exchange reads
// Challenge back from the PENDING row to verify the verifier (《数据从哪里来》). Leaving them
// zero-valued silently broke every legitimate /api/plugin/tokens exchange with a 422.
func pluginFromRow(row ojirepo.OjPluginAuthorization) app.PluginAuthorization {
	return app.PluginAuthorization{
		ID: row.ID.String(), UserID: row.UserID.String(), Platform: row.Platform, Status: row.Status,
		Scope: row.Scope, CodeHash: textString(row.CodeHash), ClaimCodeHash: textString(row.ClaimCodeHash),
		Challenge: textString(row.Challenge), ClientKind: textPtr(row.ClientKind),
		ClientVersion: textPtr(row.ClientVersion), RiskVersion: textPtr(row.RiskVersion),
		CodeExpiresAt: row.CodeExpiresAt, ClaimedAt: row.ClaimedAt, ConsumedAt: row.ConsumedAt,
		ExpiresAt: row.ExpiresAt, RevokedAt: row.RevokedAt, LastUsedAt: row.LastUsedAt,
		CreatedAt: row.CreatedAt, Account: row.Account,
	}
}

// RecordAccount records the plugin-reported OJ handle when the authorization has
// none yet; a different already-recorded handle is reported as
// app.ErrPluginSyncAccountConflict so the caller answers 422 without overwriting.
func (r *PluginRepo) RecordAccount(ctx context.Context, id, account string) error {
	rows, err := r.queriesFor(ctx).RecordPluginAccount(ctx, ojirepo.RecordPluginAccountParams{
		ID: uuidValue(id), Account: account,
	})
	if err != nil {
		return fmt.Errorf("oji: record plugin account: %w", err)
	}
	if rows == 0 {
		return app.ErrPluginSyncAccountConflict
	}
	return nil
}

// ByCodeHash loads the PENDING authorization of a one-time code (PKCE check first).
func (r *PluginRepo) ByCodeHash(ctx context.Context, codeHash string) (app.PluginAuthorization, error) {
	row, err := r.queriesFor(ctx).GetPluginAuthorizationByCodeHash(ctx, optionalText(&codeHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginAuthorization{}, app.ErrPluginCodeInvalid
	}
	if err != nil {
		return app.PluginAuthorization{}, fmt.Errorf("oji: get plugin authorization by code: %w", err)
	}
	return pluginFromRow(row), nil
}

// SetCode rotates the one-time code hash after a successful claim.
func (r *PluginRepo) SetCode(ctx context.Context, id, codeHash string, expiresAt time.Time) error {
	if err := r.queriesFor(ctx).SetPluginCode(ctx, ojirepo.SetPluginCodeParams{
		ID: uuidValue(id), CodeHash: optionalText(&codeHash), CodeExpiresAt: &expiresAt,
	}); err != nil {
		return fmt.Errorf("oji: set plugin code: %w", err)
	}
	return nil
}
