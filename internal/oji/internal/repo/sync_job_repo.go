// Package repo adapts the sqlc-generated oj.sync_jobs queries to the OJI app ports.
//
// Every method resolves the ambient pgx.Tx from the context (platform/tx), so a use
// case never passes a transaction explicitly — that is what lets CreateSyncJob write
// the business row and enqueue River in ONE transaction (《数据从哪里来》).
package repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

// SyncJobRepo reads and writes oj.sync_jobs.
type SyncJobRepo struct {
	pool    *pgxpool.Pool
	queries *ojirepo.Queries
}

// NewSyncJobRepo builds the repository around a pgx pool.
func NewSyncJobRepo(pool *pgxpool.Pool) *SyncJobRepo {
	return &SyncJobRepo{pool: pool, queries: ojirepo.New(pool)}
}

// queriesFor returns the sqlc handle bound to the ambient tx, or the pool.
func (r *SyncJobRepo) queriesFor(ctx context.Context) *ojirepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojirepo.New(ambient)
	}
	return r.queries
}

// Insert creates the job; the second result is false when the partial unique index
// rejected a second active job (concurrent create is then a no-op, not an error).
func (r *SyncJobRepo) Insert(ctx context.Context, job app.SyncJob) (app.SyncJob, bool, error) {
	row, err := r.queriesFor(ctx).InsertSyncJob(ctx, ojirepo.InsertSyncJobParams{
		ID:          uuidValue(job.ID),
		UserID:      uuidValue(job.UserID),
		Platform:    optionalText(job.Platform),
		Kind:        job.Kind,
		RequestedBy: optionalUUID(job.RequestedBy),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SyncJob{}, false, nil
	}
	if err != nil {
		return app.SyncJob{}, false, fmt.Errorf("oji: insert sync job: %w", err)
	}
	return jobFromRow(row), true, nil
}

// GetByID loads one job.
func (r *SyncJobRepo) GetByID(ctx context.Context, id string) (app.SyncJob, error) {
	row, err := r.queriesFor(ctx).GetSyncJobByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SyncJob{}, app.ErrSyncJobNotFound
	}
	if err != nil {
		return app.SyncJob{}, fmt.Errorf("oji: get sync job: %w", err)
	}
	return jobFromRow(row), nil
}

// GetActive returns the current QUEUED/RUNNING job for (user, kind, platform).
func (r *SyncJobRepo) GetActive(ctx context.Context, userID, kind string, platform *string) (app.SyncJob, error) {
	row, err := r.queriesFor(ctx).GetActiveSyncJob(ctx, ojirepo.GetActiveSyncJobParams{
		UserID:   uuidValue(userID),
		Kind:     kind,
		Platform: optionalText(platform),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return app.SyncJob{}, app.ErrSyncJobNotFound
	}
	if err != nil {
		return app.SyncJob{}, fmt.Errorf("oji: get active sync job: %w", err)
	}
	return jobFromRow(row), nil
}

// List returns up to filter.Limit+1 keyset rows (created_at DESC, id DESC) so
// the use case can tell whether another page exists without a COUNT query.
func (r *SyncJobRepo) List(ctx context.Context, filter app.SyncJobFilter) ([]app.SyncJob, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	arg := ojirepo.ListSyncJobsParams{
		Limit:           int32(limit + 1),
		UserID:          optionalUUID(filter.UserID),
		UserIds:         uuidSlice(filter.UserIDs),
		Status:          optionalText(filter.Status),
		Kind:            optionalText(filter.Kind),
		CursorID:        optionalUUID(filter.CursorID),
		CursorCreatedAt: filter.CursorCreatedAt,
	}
	rows, err := r.queriesFor(ctx).ListSyncJobs(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("oji: list sync jobs: %w", err)
	}
	jobs := make([]app.SyncJob, 0, len(rows))
	for _, row := range rows {
		jobs = append(jobs, jobFromRow(row))
	}
	return jobs, nil
}

// MarkRunning is the QUEUED -> RUNNING CAS.
func (r *SyncJobRepo) MarkRunning(ctx context.Context, id string) (bool, error) {
	_, advanced, err := r.cas(ctx, id, func(queries *ojirepo.Queries) (ojirepo.OjSyncJob, error) {
		return queries.MarkSyncJobRunning(ctx, uuidValue(id))
	})
	if err != nil {
		return false, fmt.Errorf("oji: mark job running: %w", err)
	}
	return advanced, nil
}

// MarkSucceeded is the RUNNING -> SUCCEEDED CAS.
func (r *SyncJobRepo) MarkSucceeded(ctx context.Context, id string) (bool, error) {
	_, advanced, err := r.cas(ctx, id, func(queries *ojirepo.Queries) (ojirepo.OjSyncJob, error) {
		return queries.MarkSyncJobSucceeded(ctx, uuidValue(id))
	})
	if err != nil {
		return false, fmt.Errorf("oji: mark job succeeded: %w", err)
	}
	return advanced, nil
}

// MarkFailed is the RUNNING -> FAILED CAS (terminal; never overwrites SUCCEEDED).
func (r *SyncJobRepo) MarkFailed(ctx context.Context, id, code, message string) (bool, error) {
	_, advanced, err := r.cas(ctx, id, func(queries *ojirepo.Queries) (ojirepo.OjSyncJob, error) {
		return queries.MarkSyncJobFailed(ctx, ojirepo.MarkSyncJobFailedParams{
			ID: uuidValue(id), ErrorCode: optionalText(&code), ErrorMessage: optionalText(&message),
		})
	})
	if err != nil {
		return false, fmt.Errorf("oji: mark job failed: %w", err)
	}
	return advanced, nil
}

// cas runs one conditional update; pgx.ErrNoRows means the CAS lost (0 rows).
func (r *SyncJobRepo) cas(ctx context.Context, id string, update func(*ojirepo.Queries) (ojirepo.OjSyncJob, error)) (app.SyncJob, bool, error) {
	row, err := update(r.queriesFor(ctx))
	if errors.Is(err, pgx.ErrNoRows) {
		// Distinguish "missing" from "wrong state" so the handler can pick 404 vs 409.
		if _, getErr := r.GetByID(ctx, id); getErr != nil {
			return app.SyncJob{}, false, getErr
		}
		return app.SyncJob{}, false, nil
	}
	if err != nil {
		return app.SyncJob{}, false, err
	}
	return jobFromRow(row), true, nil
}

// SetRiverJobID records the River job id written in the same transaction.
func (r *SyncJobRepo) SetRiverJobID(ctx context.Context, id string, riverJobID int64) error {
	err := r.queriesFor(ctx).SetSyncJobRiverJobID(ctx, ojirepo.SetSyncJobRiverJobIDParams{
		ID: uuidValue(id), RiverJobID: pgtype.Int8{Int64: riverJobID, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("oji: set river job id: %w", err)
	}
	return nil
}

// ExpireStale moves QUEUED/RUNNING rows older than threshold to EXPIRED. The update
// is unconditional on retries (idempotent) and frees the active unique key.
func (r *SyncJobRepo) ExpireStale(ctx context.Context, threshold time.Duration) ([]app.SyncJob, error) {
	rows, err := r.queriesFor(ctx).ExpireStaleSyncJobs(ctx, threshold.Seconds())
	if err != nil {
		return nil, fmt.Errorf("oji: expire stale sync jobs: %w", err)
	}
	jobs := make([]app.SyncJob, 0, len(rows))
	for _, row := range rows {
		jobs = append(jobs, jobFromRow(row))
	}
	return jobs, nil
}

func jobFromRow(row ojirepo.OjSyncJob) app.SyncJob {
	return app.SyncJob{
		ID:           row.ID.String(),
		UserID:       row.UserID.String(),
		Platform:     textPtr(row.Platform),
		Kind:         row.Kind,
		Status:       row.Status,
		RiverJobID:   int8Ptr(row.RiverJobID),
		RequestedBy:  uuidPtr(row.RequestedBy),
		ErrorCode:    textPtr(row.ErrorCode),
		ErrorMessage: textPtr(row.ErrorMessage),
		CreatedAt:    row.CreatedAt,
		StartedAt:    timestampPtr(row.StartedAt),
		FinishedAt:   timestampPtr(row.FinishedAt),
	}
}

// uuidSlice parses candidate ids; malformed ids are skipped (the caller only
// receives valid ids from IAM, and a bad one must not fail the whole page).
func uuidSlice(ids []string) []uuid.UUID {
	if ids == nil {
		return nil
	}
	parsed := make([]uuid.UUID, 0, len(ids))
	for _, raw := range ids {
		if id, err := uuid.Parse(raw); err == nil {
			parsed = append(parsed, id)
		}
	}
	return parsed
}
