// Package repo adapts the generated OJI queries to the app ports.
//
// It owns the oj schema writes (platform_accounts / sync_states); OJD only reads the
// whitelisted ojdata schema, never the reverse (ADR-019).
package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
)

// AccountRepo implements the binding ports over generated queries.
type AccountRepo struct {
	src func(ctx context.Context) ojirepo.DBTX
	clk clock.Clock
}

// NewAccountRepo builds the repository; src returns the tx-aware handle.
func NewAccountRepo(src func(ctx context.Context) ojirepo.DBTX) *AccountRepo {
	return &AccountRepo{src: src, clk: clock.System{}}
}

// queries binds the generated query set to the ambient handle.
func (r *AccountRepo) queries(ctx context.Context) *ojirepo.Queries {
	return ojirepo.New(r.src(ctx))
}

// Create inserts one binding row.
func (r *AccountRepo) Create(ctx context.Context, in app.CreateAccount) (app.Account, error) {
	id, user, err := parseIDs(in.ID, in.UserID)
	if err != nil {
		return app.Account{}, err
	}
	row, err := r.queries(ctx).CreatePlatformAccount(ctx, ojirepo.CreatePlatformAccountParams{
		ID: id, UserID: user, Platform: in.Platform, Username: in.Username, BoundAt: in.BoundAt,
	})
	if err != nil {
		return app.Account{}, mapBindingWriteError(err)
	}
	return accountFromRow(row), nil
}

// GetByID loads one binding; a missing row is reported as app.ErrAccountNotFound.
func (r *AccountRepo) GetByID(ctx context.Context, id string) (app.Account, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return app.Account{}, app.ErrAccountNotFound
	}
	row, err := r.queries(ctx).GetPlatformAccountByID(ctx, parsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Account{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.Account{}, err
	}
	return accountFromRow(row), nil
}

// ListByUser returns the caller's bindings ordered by platform.
func (r *AccountRepo) ListByUser(ctx context.Context, userID string) ([]app.Account, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return nil, app.ErrAccountNotFound
	}
	rows, err := r.queries(ctx).ListPlatformAccountsByUser(ctx, parsed)
	if err != nil {
		return nil, err
	}
	out := make([]app.Account, 0, len(rows))
	for _, row := range rows {
		out = append(out, accountFromRow(row))
	}
	return out, nil
}

// HandlesByUserIDs returns userID -> bound handle for one platform. Users without
// a binding are absent from the map; the caller (matrix official-rank lookup)
// treats them as "no official rank", never as an error.
func (r *AccountRepo) HandlesByUserIDs(ctx context.Context, platform string, userIDs []string) (map[string]string, error) {
	if len(userIDs) == 0 {
		return map[string]string{}, nil
	}
	parsed := make([]uuid.UUID, 0, len(userIDs))
	for _, raw := range userIDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue // a malformed id cannot come from the DB; skip it
		}
		parsed = append(parsed, id)
	}
	if len(parsed) == 0 {
		return map[string]string{}, nil
	}
	rows, err := r.queries(ctx).HandlesByUserIDs(ctx, ojirepo.HandlesByUserIDsParams{
		Platform: platform, UserIds: parsed,
	})
	if err != nil {
		return nil, fmt.Errorf("oji: handles by user ids: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Username) == "" {
			continue
		}
		out[row.UserID.String()] = row.Username
	}
	return out, nil
}

// ListAccountHandles returns the user's bound OJ accounts sorted by platform.
// It is the single bounded read behind the public user-profile projection: only
// platform and username leave OJI, never sync state or binding versions.
func (r *AccountRepo) ListAccountHandles(ctx context.Context, userID string) ([]app.AccountHandle, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return nil, nil
	}
	rows, err := r.queries(ctx).ListPlatformHandlesByUser(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("oji: list account handles: %w", err)
	}
	out := make([]app.AccountHandle, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.AccountHandle{Platform: row.Platform, Username: row.Username})
	}
	return out, nil
}

// UsernameTaken reports whether another user already bound this platform handle.
func (r *AccountRepo) UsernameTaken(ctx context.Context, platform, username, excludeUserID string) (bool, error) {
	excluded, err := uuid.Parse(excludeUserID)
	if err != nil {
		return false, fmt.Errorf("oji: parse user id: %w", err)
	}
	_, err = r.queries(ctx).PlatformUsernameTaken(ctx, ojirepo.PlatformUsernameTakenParams{
		Platform: platform, Username: username, UserID: excluded,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// UserPlatformTaken reports whether the caller already bound this platform. The use case
// pre-checks it so a serial duplicate answers 409 without touching the insert; the unique
// constraint remains the authority for the concurrent case (I-169).
func (r *AccountRepo) UserPlatformTaken(ctx context.Context, userID, platform string) (bool, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return false, fmt.Errorf("oji: parse user id: %w", err)
	}
	_, err = r.queries(ctx).GetPlatformAccountByUserPlatform(ctx,
		ojirepo.GetPlatformAccountByUserPlatformParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// UpdateUsername performs the rebind (binding_version + 1 happens in SQL). boundAt comes
// from the caller's injected clock (《测试怎么做》: production code must not call time.Now).
func (r *AccountRepo) UpdateUsername(ctx context.Context, id, username string, boundAt time.Time) (app.Account, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return app.Account{}, app.ErrAccountNotFound
	}
	row, err := r.queries(ctx).UpdatePlatformAccountUsername(ctx, ojirepo.UpdatePlatformAccountUsernameParams{
		Username: username, ID: parsed, BoundAt: boundAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Account{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.Account{}, mapBindingWriteError(err)
	}
	return accountFromRow(row), nil
}

// EnsureSyncState creates the IDLE state row once (idempotent on the PK).
func (r *AccountRepo) EnsureSyncState(ctx context.Context, userID, platform, mode string) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("oji: parse user id: %w", err)
	}
	return r.queries(ctx).EnsureSyncState(ctx, ojirepo.EnsureSyncStateParams{
		UserID: parsed, Platform: platform, Mode: mode,
	})
}

// GetSyncState loads the sync summary of one binding. last_success_at is the later
// of the server watermark (oj.sync_states) and the newest SUCCEEDED plugin run of
// the same (user, platform): plugin syncs never write sync_states, so the binding
// list would otherwise keep saying「尚未同步」after a successful plugin push.
func (r *AccountRepo) GetSyncState(ctx context.Context, userID, platform string) (app.SyncState, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	queries := r.queries(ctx)
	row, err := queries.GetSyncState(ctx, ojirepo.GetSyncStateParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.SyncState{}, err
	}
	pluginAt, err := queries.LastSucceededPluginSyncAt(ctx,
		ojirepo.LastSucceededPluginSyncAtParams{UserID: parsed, Platform: platform})
	if err != nil {
		return app.SyncState{}, fmt.Errorf("oji: plugin sync watermark: %w", err)
	}
	state := syncStateFromRow(row)
	state.LastSuccessAt = latestInstant(state.LastSuccessAt, sqlMaxInstant(pluginAt))
	return state, nil
}

// MarkPendingFullSync flags the binding for a full resync after a rebind.
func (r *AccountRepo) MarkPendingFullSync(ctx context.Context, userID, platform string) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("oji: parse user id: %w", err)
	}
	return r.queries(ctx).MarkPendingFullSync(ctx, ojirepo.MarkPendingFullSyncParams{UserID: parsed, Platform: platform})
}

// accountFromRow maps the generated row onto the app type.
func accountFromRow(row ojirepo.OjPlatformAccount) app.Account {
	return app.Account{
		ID: row.ID.String(), UserID: row.UserID.String(), Platform: row.Platform,
		Username: row.Username, BindingVersion: int(row.BindingVersion), BoundAt: row.BoundAt,
	}
}

// syncStateFromRow maps the generated sync state onto the app type.
func syncStateFromRow(row ojirepo.OjSyncState) app.SyncState {
	state := app.SyncState{
		UserID: row.UserID.String(), Platform: row.Platform, Mode: row.Mode, Status: row.Status,
		Checkpoint: row.Checkpoint, PendingFullSync: row.PendingFullSync,
		LastFetchedCount: int(row.LastFetchedCount), ConsecutiveFail: int(row.ConsecutiveFailure),
		NeedsRebind: row.NeedsRebind,
	}
	if row.LastSuccessAt != nil {
		state.LastSuccessAt = row.LastSuccessAt
	}
	if row.LastError.Valid {
		errText := row.LastError.String
		state.LastError = &errText
	}
	return state
}

// parseIDs parses the two required uuids for an insert.
func parseIDs(id, userID string) (uuid.UUID, uuid.UUID, error) {
	parsedID, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("oji: parse account id: %w", err)
	}
	parsedUser, err := uuid.Parse(userID)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("oji: parse user id: %w", err)
	}
	return parsedID, parsedUser, nil
}

// Delete removes the platform binding and its sync_states row.
//
// Both deletes run on the ambient transaction: the caller (unbind use case) purges the
// OJD datasets first in the same transaction, so a partial failure leaves nothing behind.
func (r *AccountRepo) Delete(ctx context.Context, account app.Account) error {
	queries := r.queries(ctx)
	if err := queries.DeletePlatformAccount(ctx, uuid.MustParse(account.ID)); err != nil {
		return fmt.Errorf("oji: delete platform account: %w", err)
	}
	if err := queries.DeleteSyncState(ctx, ojirepo.DeleteSyncStateParams{
		UserID:   uuidValue(account.UserID),
		Platform: account.Platform,
	}); err != nil {
		return fmt.Errorf("oji: delete sync state: %w", err)
	}
	return nil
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
	var authorizations int64
	if err := r.src(ctx).QueryRow(ctx,
		`SELECT count(*) FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2`,
		parsed, platform).Scan(&authorizations); err != nil {
		return 0, fmt.Errorf("oji: count plugin authorizations: %w", err)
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

// DeleteUserData removes every OJ-owned row of one user on the ambient transaction
// (《用户与登录》 account deletion). Order keeps the FK graph satisfied: page receipts
// follow their run, sessions follow their authorization, sync states their binding.
// Every statement filters user_id only, so other users' rows are untouched and a
// retry is a harmless no-op.
func (r *AccountRepo) DeleteUserData(ctx context.Context, userID string) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("oji: purge invalid user id %q: %w", userID, err)
	}
	handle := r.src(ctx)
	steps := []struct {
		name string
		sql  string
	}{
		{"plugin pages", `DELETE FROM oj.plugin_sync_pages
			WHERE run_id IN (SELECT id FROM oj.plugin_sync_runs WHERE user_id = $1::uuid)`},
		{"plugin runs", `DELETE FROM oj.plugin_sync_runs WHERE user_id = $1::uuid`},
		{"plugin sessions", `DELETE FROM oj.plugin_sync_sessions WHERE user_id = $1::uuid`},
		{"plugin authorizations", `DELETE FROM oj.plugin_authorizations WHERE user_id = $1::uuid`},
		{"sync jobs", `DELETE FROM oj.sync_jobs WHERE user_id = $1::uuid`},
		{"sync states", `DELETE FROM oj.sync_states WHERE user_id = $1::uuid`},
		{"platform accounts", `DELETE FROM oj.platform_accounts WHERE user_id = $1::uuid`},
	}
	for _, step := range steps {
		if _, err := handle.Exec(ctx, step.sql, parsed); err != nil {
			return fmt.Errorf("oji: purge %s: %w", step.name, err)
		}
	}
	return nil
}

// mapBindingWriteError turns the two platform_accounts unique constraints into the
// contract's 409 ALREADY_EXISTS. The pre-check cannot cover the concurrent case, so the
// database rejection must not leak as a 500 INTERNAL (I-169).
func mapBindingWriteError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	switch {
	case bindingConstraint(pgErr, "uq_platform_accounts_user_platform"):
		return app.ErrBindingExists
	case bindingConstraint(pgErr, "uq_platform_accounts_platform_username"):
		return app.ErrUsernameTaken
	default:
		return app.ErrBindingConflict
	}
}

// bindingConstraint matches the violated unique index. ConstraintName is authoritative
// when populated; PostgreSQL puts the same name in the message on every supported version,
// which covers drivers/configurations that leave the field empty.
func bindingConstraint(pgErr *pgconn.PgError, name string) bool {
	return pgErr.ConstraintName == name || strings.Contains(pgErr.Message, name)
}
