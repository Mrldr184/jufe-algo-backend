package repo

// 服务端抓取管线的仓储适配（W3c-08/09）：oj.sync_states 的状态写回 +
// 到期账号扫描 + 补投扫描。每个方法都从 ctx 取 ambient pgx.Tx（platform/tx），
// 因此「OJD ingest + sync_states + job CAS」可以落在同一个事务里（08 §2.7-2）。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
)

// SyncStateRepo implements app.SyncStateStore and app.QueuedJobSource.
type SyncStateRepo struct {
	src func(ctx context.Context) ojirepo.DBTX
}

// NewSyncStateRepo builds the repository; src returns the tx-aware handle.
func NewSyncStateRepo(src func(ctx context.Context) ojirepo.DBTX) *SyncStateRepo {
	return &SyncStateRepo{src: src}
}

// queries binds the generated query set to the ambient handle.
func (r *SyncStateRepo) queries(ctx context.Context) *ojirepo.Queries {
	return ojirepo.New(r.src(ctx))
}

// GetAccount loads one binding without locking it (username + binding_version).
func (r *SyncStateRepo) GetAccount(ctx context.Context, userID, platform string) (app.Account, error) {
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
		return app.Account{}, fmt.Errorf("oji: get account: %w", err)
	}
	return accountFromRow(row), nil
}

// GetAccountForUpdate locks the binding row for the commit-time version guard.
func (r *SyncStateRepo) GetAccountForUpdate(ctx context.Context, userID, platform string) (app.Account, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return app.Account{}, app.ErrAccountNotFound
	}
	row, err := r.queries(ctx).GetPlatformAccountForUpdate(ctx,
		ojirepo.GetPlatformAccountForUpdateParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Account{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.Account{}, fmt.Errorf("oji: lock account: %w", err)
	}
	return accountFromRow(row), nil
}

// GetState loads one sync summary (checkpoint / pending_full_sync / mode).
func (r *SyncStateRepo) GetState(ctx context.Context, userID, platform string) (app.SyncState, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	row, err := r.queries(ctx).GetSyncState(ctx, ojirepo.GetSyncStateParams{UserID: parsed, Platform: platform})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	if err != nil {
		return app.SyncState{}, fmt.Errorf("oji: get sync state: %w", err)
	}
	return syncStateFromRow(row), nil
}

// MarkRunning records the start of one platform sync; a vanished row is not an error.
func (r *SyncStateRepo) MarkRunning(ctx context.Context, userID, platform string, at time.Time) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return nil
	}
	if _, execErr := r.queries(ctx).MarkSyncStateRunning(ctx, ojirepo.MarkSyncStateRunningParams{
		StartedAt: at.UTC(), UserID: parsed, Platform: platform,
	}); execErr != nil {
		return fmt.Errorf("oji: mark sync running: %w", execErr)
	}
	return nil
}

// MarkSucceeded writes the checkpoint and clears pending_full_sync. Zero rows means
// the binding was unbound mid-fetch, which must abort the surrounding transaction.
func (r *SyncStateRepo) MarkSucceeded(ctx context.Context, userID, platform, checkpoint string,
	fetched int, at time.Time) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return app.ErrSyncStateMissing
	}
	affected, execErr := r.queries(ctx).MarkSyncStateSucceeded(ctx, ojirepo.MarkSyncStateSucceededParams{
		Checkpoint: checkpoint, FinishedAt: at.UTC(), FetchedCount: int32(fetched),
		UserID: parsed, Platform: platform,
	})
	if execErr != nil {
		return fmt.Errorf("oji: mark sync succeeded: %w", execErr)
	}
	if affected == 0 {
		return app.ErrSyncStateMissing
	}
	return nil
}

// MarkFailed records a sanitized error, bumps consecutive_failure and stores the next
// scheduled retry (backoff). A vanished row (unbind) is success: there is nothing left
// to report on. needsRebind is never cleared here on purpose: a permanent failure must
// be reset by a successful sync or a rebind.
func (r *SyncStateRepo) MarkFailed(ctx context.Context, userID, platform, lastError string,
	nextRetryAt *time.Time, needsRebind bool, at time.Time) error {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return nil
	}
	if _, execErr := r.queries(ctx).MarkSyncStateFailed(ctx, ojirepo.MarkSyncStateFailedParams{
		FinishedAt: at.UTC(), LastError: lastError, UserID: parsed, Platform: platform,
		NextRetryAt: utcPtr(nextRetryAt), NeedsRebind: needsRebind,
	}); execErr != nil {
		return fmt.Errorf("oji: mark sync failed: %w", execErr)
	}
	return nil
}

// ListDue returns the accounts whose scheduled sync is due (SERVER mode only). A row is
// due only when it is not waiting for a rebind and its backoff instant has passed.
func (r *SyncStateRepo) ListDue(ctx context.Context, dueBefore, retryBefore time.Time, limit int) ([]app.DueAccount, error) {
	rows, err := r.queries(ctx).ListDueSyncAccounts(ctx, ojirepo.ListDueSyncAccountsParams{
		DueBefore: dueBefore.UTC(), RetryBefore: retryBefore.UTC(), RowLimit: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("oji: list due sync accounts: %w", err)
	}
	due := make([]app.DueAccount, 0, len(rows))
	for _, row := range rows {
		due = append(due, app.DueAccount{UserID: row.UserID.String(), Platform: row.Platform,
			Username: row.Username, BindingVersion: int(row.BindingVersion),
			PendingFullSync: row.PendingFullSync, LastSuccessAt: row.LastSuccessAt})
	}
	return due, nil
}

// ListAccounts returns every server-scrapable binding of one user (platform NULL jobs).
func (r *SyncStateRepo) ListAccounts(ctx context.Context, userID string) ([]app.Account, error) {
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return nil, nil
	}
	rows, err := r.queries(ctx).ListServerSyncAccounts(ctx, parsed)
	if err != nil {
		return nil, fmt.Errorf("oji: list server accounts: %w", err)
	}
	accounts := make([]app.Account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, app.Account{UserID: row.UserID.String(), Platform: row.Platform,
			Username: row.Username, BindingVersion: int(row.BindingVersion)})
	}
	return accounts, nil
}

// ClaimQueuedWithoutRiver locks QUEUED jobs that lost their River job. The caller
// re-enqueues them in the same transaction (08 §2.7-1 的同事务约束).
func (r *SyncStateRepo) ClaimQueuedWithoutRiver(ctx context.Context, limit int) ([]app.SyncJob, error) {
	rows, err := r.queries(ctx).ListQueuedSyncJobsWithoutRiver(ctx, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("oji: claim queued sync jobs: %w", err)
	}
	jobs := make([]app.SyncJob, 0, len(rows))
	for _, row := range rows {
		jobs = append(jobs, jobFromRow(row))
	}
	return jobs, nil
}
