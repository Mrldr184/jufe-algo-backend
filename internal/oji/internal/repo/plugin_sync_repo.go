// Package repo adapts the generated plugin-sync queries to the OJI app ports.
//
// Every method resolves the ambient pgx.Tx from the context, so SubmitPage's
// ingest + receipt + session/run progress stay one unit of work.
package repo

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

// PluginSyncRepo implements app.PluginSyncStore and app.PluginSyncAuthLookup.
// It embeds PluginRepo so device-token auth (ByTokenHash/Touch) is shared with plugin auth.
type PluginSyncRepo struct {
	*PluginRepo
	pool    *pgxpool.Pool
	queries *ojirepo.Queries
}

// NewPluginSyncRepo builds the repository around a pgx pool.
func NewPluginSyncRepo(pool *pgxpool.Pool) *PluginSyncRepo {
	return &PluginSyncRepo{PluginRepo: NewPluginRepo(pool), pool: pool, queries: ojirepo.New(pool)}
}

// Compile-time proof that the embedded auth port and the sync store are satisfied.
var (
	_ app.PluginSyncStore      = (*PluginSyncRepo)(nil)
	_ app.PluginSyncAuthLookup = (*PluginSyncRepo)(nil)
)

func (r *PluginSyncRepo) queriesFor(ctx context.Context) *ojirepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojirepo.New(ambient)
	}
	return r.queries
}

// InsertSession is idempotent on (authorization_id, request_id_hash); false = conflict.
func (r *PluginSyncRepo) InsertSession(ctx context.Context, in app.PluginSyncSession) (app.PluginSyncSession, bool, error) {
	row, err := r.queriesFor(ctx).InsertPluginSyncSession(ctx, ojirepo.InsertPluginSyncSessionParams{
		ID: uuidValue(in.ID), AuthorizationID: uuidValue(in.AuthorizationID), UserID: uuidValue(in.UserID),
		Platform: in.Platform, TokenHash: optionalText(in.TokenHash), RequestIDHash: in.RequestIDHash,
		Generation: int32(in.Generation), PerPage: int32(in.PerPage), RemoteCount: in.RemoteCount,
		Checkpoint: in.Checkpoint, ExpiresAt: in.ExpiresAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, false, nil
	}
	if err != nil {
		return app.PluginSyncSession{}, false, fmt.Errorf("oji: insert plugin sync session: %w", err)
	}
	return pluginSyncSessionFromRow(row), true, nil
}

// GetSessionByID loads one session; missing hides as the shared not-found error.
func (r *PluginSyncRepo) GetSessionByID(ctx context.Context, id string) (app.PluginSyncSession, error) {
	row, err := r.queriesFor(ctx).GetPluginSyncSessionByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	if err != nil {
		return app.PluginSyncSession{}, fmt.Errorf("oji: get plugin sync session: %w", err)
	}
	return pluginSyncSessionFromRow(row), nil
}

// GetSessionByTokenHash resolves the session token for page/status auth.
func (r *PluginSyncRepo) GetSessionByTokenHash(ctx context.Context, tokenHash string) (app.PluginSyncSession, error) {
	row, err := r.queriesFor(ctx).GetPluginSyncSessionByTokenHash(ctx, optionalText(&tokenHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	if err != nil {
		return app.PluginSyncSession{}, fmt.Errorf("oji: get plugin sync session by token: %w", err)
	}
	return pluginSyncSessionFromRow(row), nil
}

// GetSessionByAuthorizationAndRequestIDHash is the start replay lookup.
func (r *PluginSyncRepo) GetSessionByAuthorizationAndRequestIDHash(ctx context.Context, authorizationID, requestIDHash string) (app.PluginSyncSession, error) {
	row, err := r.queriesFor(ctx).GetPluginSyncSessionByAuthorizationAndRequestIDHash(ctx,
		ojirepo.GetPluginSyncSessionByAuthorizationAndRequestIDHashParams{
			AuthorizationID: uuidValue(authorizationID), RequestIDHash: requestIDHash,
		})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	if err != nil {
		return app.PluginSyncSession{}, fmt.Errorf("oji: get plugin sync session by request: %w", err)
	}
	return pluginSyncSessionFromRow(row), nil
}

// GetActiveSession returns the latest ACTIVE, unexpired session for auth+platform.
func (r *PluginSyncRepo) GetActiveSession(ctx context.Context, authorizationID, platform string) (app.PluginSyncSession, error) {
	row, err := r.queriesFor(ctx).GetActivePluginSyncSessionByAuthorizationAndPlatform(ctx,
		ojirepo.GetActivePluginSyncSessionByAuthorizationAndPlatformParams{
			AuthorizationID: uuidValue(authorizationID), Platform: platform,
		})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	if err != nil {
		return app.PluginSyncSession{}, fmt.Errorf("oji: get active plugin sync session: %w", err)
	}
	return pluginSyncSessionFromRow(row), nil
}

// UpdateSessionToken rotates the session token hash and extends the TTL; the
// guarded statement only touches ACTIVE, unexpired sessions, so a lost race
// (session became terminal or expired) reports ErrPluginSyncSessionNotActive.
func (r *PluginSyncRepo) UpdateSessionToken(ctx context.Context, id, tokenHash string, expiresAt time.Time) (app.PluginSyncSession, error) {
	row, err := r.queriesFor(ctx).UpdatePluginSyncSessionToken(ctx, ojirepo.UpdatePluginSyncSessionTokenParams{
		ID: uuidValue(id), TokenHash: optionalText(&tokenHash), ExpiresAt: expiresAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotActive
	}
	if err != nil {
		return app.PluginSyncSession{}, fmt.Errorf("oji: update plugin sync session token: %w", err)
	}
	return pluginSyncSessionFromRow(row), nil
}

// UpdateSessionProgress is the ACTIVE, unexpired progress CAS.
func (r *PluginSyncRepo) UpdateSessionProgress(ctx context.Context, in app.PluginSyncSessionProgress) (app.PluginSyncSession, bool, error) {
	row, err := r.queriesFor(ctx).TouchPluginSyncSessionProgress(ctx, ojirepo.TouchPluginSyncSessionProgressParams{
		ID: uuidValue(in.ID), ExpectedPage: int32(in.ExpectedPage), Checkpoint: in.Checkpoint, Status: in.Status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, false, nil
	}
	if err != nil {
		return app.PluginSyncSession{}, false, fmt.Errorf("oji: update plugin sync session progress: %w", err)
	}
	return pluginSyncSessionFromRow(row), true, nil
}

// FinishSession is the ACTIVE -> DONE/TERMINATED CAS.
func (r *PluginSyncRepo) FinishSession(ctx context.Context, id, status string) (app.PluginSyncSession, bool, error) {
	row, err := r.queriesFor(ctx).FinishPluginSyncSession(ctx, ojirepo.FinishPluginSyncSessionParams{
		ID: uuidValue(id), Status: status,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncSession{}, false, nil
	}
	if err != nil {
		return app.PluginSyncSession{}, false, fmt.Errorf("oji: finish plugin sync session: %w", err)
	}
	return pluginSyncSessionFromRow(row), true, nil
}

// ExpireSessions terminates ACTIVE sessions whose expires_at passed at now.
func (r *PluginSyncRepo) ExpireSessions(ctx context.Context, now time.Time) ([]app.PluginSyncSession, error) {
	rows, err := r.queriesFor(ctx).ExpirePluginSyncSessions(ctx, now.UTC())
	if err != nil {
		return nil, fmt.Errorf("oji: expire plugin sync sessions: %w", err)
	}
	out := make([]app.PluginSyncSession, 0, len(rows))
	for _, row := range rows {
		out = append(out, pluginSyncSessionFromRow(row))
	}
	return out, nil
}

// ListExpiredSessionRuns returns RUNNING audit rows whose session expired or terminated.
func (r *PluginSyncRepo) ListExpiredSessionRuns(ctx context.Context, now time.Time,
	limit int) ([]app.PluginSyncRun, error) {
	rows, err := r.queriesFor(ctx).ListExpiredSessionRuns(ctx, ojirepo.ListExpiredSessionRunsParams{
		NowAt: now.UTC(), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("oji: list expired plugin sync runs: %w", err)
	}
	out := make([]app.PluginSyncRun, 0, len(rows))
	for _, row := range rows {
		out = append(out, pluginSyncRunFromRow(row))
	}
	return out, nil
}

// InsertRun creates the one audit row per session (id = session id); false = replay.
func (r *PluginSyncRepo) InsertRun(ctx context.Context, in app.PluginSyncRun) (app.PluginSyncRun, bool, error) {
	row, err := r.queriesFor(ctx).InsertPluginSyncRun(ctx, ojirepo.InsertPluginSyncRunParams{
		ID: uuidValue(in.ID), AuthorizationID: uuidValue(in.AuthorizationID), UserID: uuidValue(in.UserID),
		Platform: in.Platform, ClientVersion: optionalText(in.ClientVersion), RemoteCount: in.RemoteCount,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncRun{}, false, nil
	}
	if err != nil {
		return app.PluginSyncRun{}, false, fmt.Errorf("oji: insert plugin sync run: %w", err)
	}
	return pluginSyncRunFromRow(row), true, nil
}

// GetRunByID loads the audit row (missing = app.ErrPluginSyncRunNotFound).
func (r *PluginSyncRepo) GetRunByID(ctx context.Context, id string) (app.PluginSyncRun, error) {
	row, err := r.queriesFor(ctx).GetPluginSyncRunByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncRun{}, app.ErrPluginSyncRunNotFound
	}
	if err != nil {
		return app.PluginSyncRun{}, fmt.Errorf("oji: get plugin sync run: %w", err)
	}
	return pluginSyncRunFromRow(row), nil
}

// UpdateRunProgress writes running-run counts; completion_reason NULL keeps the old value.
func (r *PluginSyncRepo) UpdateRunProgress(ctx context.Context, in app.PluginSyncRunProgress) (app.PluginSyncRun, bool, error) {
	row, err := r.queriesFor(ctx).UpdatePluginSyncRunProgress(ctx, ojirepo.UpdatePluginSyncRunProgressParams{
		ID: uuidValue(in.ID), FetchedCount: in.FetchedCount, RemoteCount: in.RemoteCount,
		CompletionReason: optionalText(in.CompletionReason),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncRun{}, false, nil
	}
	if err != nil {
		return app.PluginSyncRun{}, false, fmt.Errorf("oji: update plugin sync run progress: %w", err)
	}
	return pluginSyncRunFromRow(row), true, nil
}

// FinishRun is the RUNNING -> SUCCEEDED/FAILED/TERMINATED CAS.
func (r *PluginSyncRepo) FinishRun(ctx context.Context, in app.PluginSyncRunFinish) (app.PluginSyncRun, bool, error) {
	row, err := r.queriesFor(ctx).FinishPluginSyncRun(ctx, ojirepo.FinishPluginSyncRunParams{
		ID: uuidValue(in.ID), Status: in.Status, RemoteCount: in.RemoteCount,
		FetchedCount: in.FetchedCount, CompletionReason: optionalText(in.CompletionReason),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncRun{}, false, nil
	}
	if err != nil {
		return app.PluginSyncRun{}, false, fmt.Errorf("oji: finish plugin sync run: %w", err)
	}
	return pluginSyncRunFromRow(row), true, nil
}

// InsertPageReceipt inserts the idempotent page receipt; false = already present.
func (r *PluginSyncRepo) InsertPageReceipt(ctx context.Context, in app.PluginSyncPageReceipt) (bool, error) {
	rows, err := r.queriesFor(ctx).InsertPluginSyncPageReceipt(ctx, ojirepo.InsertPluginSyncPageReceiptParams{
		RunID: uuidValue(in.RunID), Restart: int32(in.Restart), Page: int32(in.Page),
		Digest: in.Digest, RecordsCount: int32(in.RecordsCount),
	})
	if err != nil {
		return false, fmt.Errorf("oji: insert plugin sync page receipt: %w", err)
	}
	return rows > 0, nil
}

// GetPageReceipt loads one page receipt (missing = app.ErrPluginSyncPageReceiptNotFound).
func (r *PluginSyncRepo) GetPageReceipt(ctx context.Context, runID string, restart, page int) (app.PluginSyncPageReceipt, error) {
	row, err := r.queriesFor(ctx).GetPluginSyncPageReceipt(ctx, ojirepo.GetPluginSyncPageReceiptParams{
		RunID: uuidValue(runID), Restart: int32(restart), Page: int32(page),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.PluginSyncPageReceipt{}, app.ErrPluginSyncPageReceiptNotFound
	}
	if err != nil {
		return app.PluginSyncPageReceipt{}, fmt.Errorf("oji: get plugin sync page receipt: %w", err)
	}
	return app.PluginSyncPageReceipt{
		RunID: row.RunID.String(), Restart: int(row.Restart), Page: int(row.Page),
		Digest: row.Digest, RecordsCount: int(row.RecordsCount), ReceivedAt: row.ReceivedAt,
	}, nil
}

// MaxPageRestart returns the highest restart seen for the run (0 when none).
func (r *PluginSyncRepo) MaxPageRestart(ctx context.Context, runID string) (int, error) {
	restart, err := r.queriesFor(ctx).MaxPluginSyncPageRestart(ctx, uuidValue(runID))
	if err != nil {
		return 0, fmt.Errorf("oji: max plugin sync page restart: %w", err)
	}
	return int(restart), nil
}

// CountPagesAndRecords returns cumulative page/record volume (across restarts).
func (r *PluginSyncRepo) CountPagesAndRecords(ctx context.Context, runID string) (app.PluginSyncCounts, error) {
	row, err := r.queriesFor(ctx).CountPluginSyncPagesAndRecords(ctx, uuidValue(runID))
	if err != nil {
		return app.PluginSyncCounts{}, fmt.Errorf("oji: count plugin sync pages: %w", err)
	}
	return app.PluginSyncCounts{Pages: row.Pages, Records: row.Records}, nil
}

// BindingVersion returns platform_accounts.binding_version; found=false means no binding.
func (r *PluginSyncRepo) BindingVersion(ctx context.Context, userID, platform string) (int, bool, error) {
	row, err := r.queriesFor(ctx).GetPlatformAccountByUserPlatform(ctx,
		ojirepo.GetPlatformAccountByUserPlatformParams{UserID: uuidValue(userID), Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("oji: get binding version: %w", err)
	}
	return int(row.BindingVersion), true, nil
}

func pluginSyncSessionFromRow(row ojirepo.OjPluginSyncSession) app.PluginSyncSession {
	return app.PluginSyncSession{
		ID: row.ID.String(), AuthorizationID: row.AuthorizationID.String(), UserID: row.UserID.String(),
		Platform: row.Platform, TokenHash: textPtr(row.TokenHash), RequestIDHash: row.RequestIDHash,
		Generation: int(row.Generation), Status: row.Status, ExpectedPage: int(row.ExpectedPage),
		PerPage: int(row.PerPage), RemoteCount: row.RemoteCount, Checkpoint: row.Checkpoint,
		ExpiresAt: row.ExpiresAt, LastProgressAt: timestampPtr(row.LastProgressAt), CreatedAt: row.CreatedAt,
	}
}

func pluginSyncRunFromRow(row ojirepo.OjPluginSyncRun) app.PluginSyncRun {
	return app.PluginSyncRun{
		ID: row.ID.String(), AuthorizationID: row.AuthorizationID.String(), UserID: row.UserID.String(),
		Platform: row.Platform, Status: row.Status, ClientVersion: textPtr(row.ClientVersion),
		RemoteCount: row.RemoteCount, FetchedCount: row.FetchedCount,
		CompletionReason: textPtr(row.CompletionReason), StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
	}
}
