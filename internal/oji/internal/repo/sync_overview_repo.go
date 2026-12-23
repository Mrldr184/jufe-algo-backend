package repo

// Unified OJ sync overview bulk read (《数据从哪里来》/《用户与登录》).
//
// One Load call = one read-only REPEATABLE READ transaction (or the ambient transaction
// when the caller already opened one) with a constant number of bulk queries for the
// whole user: accounts, authorizations, sync states, latest platform job per platform,
// latest plugin run + session per platform, and the per-platform plugin success
// watermark. Nothing loops over platforms to query, so row growth never adds queries.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// OverviewRepo implements app.SyncOverviewStore over the oj schema.
type OverviewRepo struct {
	pool *pgxpool.Pool
}

// NewOverviewRepo builds the read-only overview repository.
func NewOverviewRepo(pool *pgxpool.Pool) *OverviewRepo {
	return &OverviewRepo{pool: pool}
}

var _ app.SyncOverviewStore = (*OverviewRepo)(nil)

// Load reads the complete overview snapshot of one user. Without an ambient transaction
// it opens a read-only REPEATABLE READ transaction so all six queries see one snapshot.
func (r *OverviewRepo) Load(ctx context.Context, userID string) (app.OverviewSnapshot, error) {
	if ambient, ok := tx.FromContext(ctx); ok {
		return loadOverviewSnapshot(ctx, ambient, userID)
	}
	readTx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return app.OverviewSnapshot{}, fmt.Errorf("oji: begin overview read transaction: %w", err)
	}
	snapshot, err := loadOverviewSnapshot(ctx, readTx, userID)
	if err != nil {
		_ = readTx.Rollback(context.WithoutCancel(ctx))
		return app.OverviewSnapshot{}, err
	}
	if err := readTx.Commit(ctx); err != nil {
		return app.OverviewSnapshot{}, fmt.Errorf("oji: commit overview read transaction: %w", err)
	}
	return snapshot, nil
}

func loadOverviewSnapshot(ctx context.Context, handle ojirepo.DBTX, userID string) (app.OverviewSnapshot, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return app.OverviewSnapshot{}, fmt.Errorf("oji: overview invalid user id: %w", err)
	}
	queries := ojirepo.New(handle)
	accounts, err := loadOverviewAccounts(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	authorizations, err := loadOverviewAuthorizations(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	states, err := loadOverviewStates(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	jobs, err := loadOverviewJobs(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	runs, err := loadOverviewRuns(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	success, err := loadOverviewPluginSuccess(ctx, queries, uid)
	if err != nil {
		return app.OverviewSnapshot{}, err
	}
	return app.OverviewSnapshot{
		Accounts: accounts, Authorizations: authorizations, States: states,
		LatestJobs: jobs, LatestRuns: runs, PluginSuccessAt: success,
	}, nil
}

func loadOverviewAccounts(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) ([]app.Account, error) {
	rows, err := queries.ListPlatformAccountsByUser(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview accounts: %w", err)
	}
	out := make([]app.Account, 0, len(rows))
	for _, row := range rows {
		out = append(out, accountFromRow(row))
	}
	return out, nil
}

func loadOverviewAuthorizations(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) ([]app.PluginAuthorization, error) {
	rows, err := queries.ListPluginAuthorizationsByUser(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview authorizations: %w", err)
	}
	out := make([]app.PluginAuthorization, 0, len(rows))
	for _, row := range rows {
		out = append(out, pluginFromRow(row))
	}
	return out, nil
}

func loadOverviewStates(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) ([]app.OverviewState, error) {
	rows, err := queries.ListSyncStatesByUser(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview sync states: %w", err)
	}
	out := make([]app.OverviewState, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.OverviewState{
			Platform: row.Platform, Status: row.Status, PendingFullSync: row.PendingFullSync,
			NeedsRebind: row.NeedsRebind, LastSuccessAt: row.LastSuccessAt,
			LastStartedAt: row.LastStartedAt, LastFinishedAt: row.LastFinishedAt,
			LastError: textPtr(row.LastError),
		})
	}
	return out, nil
}

func loadOverviewJobs(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) ([]app.OverviewJob, error) {
	rows, err := queries.ListLatestSyncJobsByPlatform(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview latest jobs: %w", err)
	}
	out := make([]app.OverviewJob, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.OverviewJob{
			Platform: row.Platform.String, Status: row.Status, ErrorCode: textPtr(row.ErrorCode),
			ErrorMessage: textPtr(row.ErrorMessage), CreatedAt: row.CreatedAt,
			StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		})
	}
	return out, nil
}

func loadOverviewRuns(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) ([]app.OverviewRun, error) {
	rows, err := queries.ListLatestPluginSyncRunsByPlatform(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview latest plugin runs: %w", err)
	}
	out := make([]app.OverviewRun, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.OverviewRun{
			Platform: row.Platform, AuthorizationID: row.AuthorizationID.String(),
			Status: row.Status, CompletionReason: textPtr(row.CompletionReason),
			StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
			SessionStatus: textPtr(row.SessionStatus), SessionExpiresAt: row.SessionExpiresAt,
		})
	}
	return out, nil
}

func loadOverviewPluginSuccess(ctx context.Context, queries *ojirepo.Queries, uid uuid.UUID) (map[string]time.Time, error) {
	rows, err := queries.ListPluginSuccessAtByPlatform(ctx, uid)
	if err != nil {
		return nil, fmt.Errorf("oji: overview plugin success watermark: %w", err)
	}
	out := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		if at := sqlMaxInstant(row.LastSuccessAt); at != nil {
			out[row.Platform] = *at
		}
	}
	return out, nil
}
