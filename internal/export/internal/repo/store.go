// Package repo adapts the export sqlc queries to the EXP app ports.
//
// It owns the export schema only (ADR-007). Every call resolves the ambient
// pgx.Tx from the context, so the create use case can compose the job insert and
// the River enqueue into one transaction and IAM's account deletion can reuse the
// Purger inside its own tx (《代码怎么组织》).
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"jufe-algo/internal/export/app"
	"jufe-algo/internal/export/internal/domain"
	exportrepo "jufe-algo/internal/export/internal/repo/db"
)

// Source resolves the sqlc handle for the current context: the ambient
// transaction when one is open, the pool otherwise.
type Source func(context.Context) exportrepo.DBTX

// Store implements app.Repo on export.export_jobs.
type Store struct {
	src Source
}

// New binds the repository to a query source (pool or ambient tx).
func New(src Source) *Store { return &Store{src: src} }

// q returns queries bound to the pool or the ambient transaction.
func (r *Store) q(ctx context.Context) *exportrepo.Queries {
	return exportrepo.New(r.src(ctx))
}

// Create inserts one QUEUED job (the SQL fixes status='QUEUED').
func (r *Store) Create(ctx context.Context, job app.Job) (app.Job, error) {
	options, err := json.Marshal(job.Options)
	if err != nil {
		return app.Job{}, fmt.Errorf("export: encode job options: %w", err)
	}
	row, err := r.q(ctx).CreateExportJob(ctx, exportrepo.CreateExportJobParams{
		ID: job.ID, RequesterID: job.RequesterID, TargetType: string(job.TargetType),
		TargetID: job.TargetID, Format: string(job.Format), PackageFormat: string(job.PackageFormat),
		Options: options,
	})
	if err != nil {
		return app.Job{}, fmt.Errorf("export: create job: %w", err)
	}
	return fromRow(row)
}

// Get loads one job; a missing row is the boundary's 404.
func (r *Store) Get(ctx context.Context, id uuid.UUID) (app.Job, error) {
	row, err := r.q(ctx).GetExportJobByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return app.Job{}, domain.ErrNotFound()
	}
	if err != nil {
		return app.Job{}, fmt.Errorf("export: get job: %w", err)
	}
	return fromRow(row)
}

// ListByRequester returns one keyset page ordered created_at DESC, id DESC.
func (r *Store) ListByRequester(ctx context.Context, requester uuid.UUID,
	before *app.Cursor, limit int) ([]app.Job, error) {
	params := exportrepo.ListExportJobsByRequesterParams{
		RequesterID: requester, PageSize: int32(limit),
	}
	if before != nil {
		id, createdAt := before.ID, before.CreatedAt
		params.BeforeID, params.BeforeCreatedAt = &id, &createdAt
	}
	rows, err := r.q(ctx).ListExportJobsByRequester(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("export: list jobs: %w", err)
	}
	out := make([]app.Job, 0, len(rows))
	for _, row := range rows {
		job, err := fromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, nil
}

// MarkRunning applies the QUEUED -> RUNNING CAS.
func (r *Store) MarkRunning(ctx context.Context, id uuid.UUID) (bool, error) {
	affected, err := r.q(ctx).MarkJobRunning(ctx, id)
	if err != nil {
		return false, fmt.Errorf("export: mark running: %w", err)
	}
	return affected > 0, nil
}

// MarkSucceeded applies the RUNNING -> SUCCEEDED CAS (24h window from now()).
func (r *Store) MarkSucceeded(ctx context.Context, id uuid.UUID, result app.JobResult) (bool, error) {
	affected, err := r.q(ctx).MarkJobSucceeded(ctx, exportrepo.MarkJobSucceededParams{
		Rows: result.Rows, Students: int32(result.Students), Bytes: result.Bytes,
		FilePath: result.FilePath, ID: id,
	})
	if err != nil {
		return false, fmt.Errorf("export: mark succeeded: %w", err)
	}
	return affected > 0, nil
}

// MarkFailed applies the RUNNING -> FAILED CAS with a stable error code.
func (r *Store) MarkFailed(ctx context.Context, id uuid.UUID, code, message string) (bool, error) {
	affected, err := r.q(ctx).MarkJobFailed(ctx, exportrepo.MarkJobFailedParams{
		ErrorCode: truncate(code, 64), ErrorMessage: message, ID: id,
	})
	if err != nil {
		return false, fmt.Errorf("export: mark failed: %w", err)
	}
	return affected > 0, nil
}

// SetRiverJobID records the enqueued River job id (not part of the state machine).
func (r *Store) SetRiverJobID(ctx context.Context, id uuid.UUID, riverJobID int64) error {
	if err := r.q(ctx).SetJobRiverJobID(ctx, exportrepo.SetJobRiverJobIDParams{
		RiverJobID: riverJobID, ID: id,
	}); err != nil {
		return fmt.Errorf("export: set river job id: %w", err)
	}
	return nil
}

// ListExpired returns terminal jobs past their download window.
func (r *Store) ListExpired(ctx context.Context, limit int) ([]app.Job, error) {
	rows, err := r.q(ctx).ListExpiredJobs(ctx, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("export: list expired jobs: %w", err)
	}
	out := make([]app.Job, 0, len(rows))
	for _, row := range rows {
		job, err := fromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, nil
}

// FailStaleJobs applies the timeout reclaim: QUEUED/RUNNING rows older than the
// 2h execution guard become FAILED/TIMEOUT and are returned for auditing
// (W5-R10c). The 2h threshold lives in the SQL so it can never drift from the
// database clock.
func (r *Store) FailStaleJobs(ctx context.Context) ([]app.ReclaimedJob, error) {
	rows, err := r.q(ctx).FailStaleExportJobs(ctx)
	if err != nil {
		return nil, fmt.Errorf("export: fail stale jobs: %w", err)
	}
	out := make([]app.ReclaimedJob, 0, len(rows))
	for _, row := range rows {
		out = append(out, app.ReclaimedJob{ID: row.ID, RequesterID: row.RequesterID})
	}
	return out, nil
}

// ClearFilePath forgets an artifact the cleanup job already deleted.
func (r *Store) ClearFilePath(ctx context.Context, id uuid.UUID) error {
	if err := r.q(ctx).ClearJobFilePath(ctx, id); err != nil {
		return fmt.Errorf("export: clear file path: %w", err)
	}
	return nil
}

// Delete removes one job row.
func (r *Store) Delete(ctx context.Context, id uuid.UUID) (bool, error) {
	affected, err := r.q(ctx).DeleteJob(ctx, id)
	if err != nil {
		return false, fmt.Errorf("export: delete job: %w", err)
	}
	return affected > 0, nil
}

// CountInFlight counts QUEUED/RUNNING jobs of one requester.
func (r *Store) CountInFlight(ctx context.Context, requester uuid.UUID) (int, error) {
	count, err := r.q(ctx).CountInFlightByRequester(ctx, requester)
	if err != nil {
		return 0, fmt.Errorf("export: count in-flight jobs: %w", err)
	}
	return int(count), nil
}

// CountCreatedSince counts jobs created in the rolling rate window.
func (r *Store) CountCreatedSince(ctx context.Context, requester uuid.UUID, since time.Time) (int, error) {
	count, err := r.q(ctx).CountJobsCreatedSince(ctx, exportrepo.CountJobsCreatedSinceParams{
		RequesterID: requester, Since: since,
	})
	if err != nil {
		return 0, fmt.Errorf("export: count created jobs: %w", err)
	}
	return int(count), nil
}

// DeleteByRequester removes every job row of one user (account deletion).
func (r *Store) DeleteByRequester(ctx context.Context, requester uuid.UUID) (int, error) {
	affected, err := r.q(ctx).DeleteJobsByRequester(ctx, requester)
	if err != nil {
		return 0, fmt.Errorf("export: delete jobs by requester: %w", err)
	}
	return int(affected), nil
}

// LockRequester serializes concurrent creates of one user (advisory xact lock).
func (r *Store) LockRequester(ctx context.Context, requester uuid.UUID) error {
	if err := r.q(ctx).AcquireRequesterLock(ctx, requester.String()); err != nil {
		return fmt.Errorf("export: lock requester: %w", err)
	}
	return nil
}

// fromRow maps the sqlc row into the app model.
func fromRow(row exportrepo.ExportExportJob) (app.Job, error) {
	options := domain.Options{}
	if len(row.Options) > 0 {
		if err := json.Unmarshal(row.Options, &options); err != nil {
			return app.Job{}, fmt.Errorf("export: decode job options: %w", err)
		}
	}
	return app.Job{
		ID: row.ID, RequesterID: row.RequesterID,
		TargetType: domain.TargetType(row.TargetType), TargetID: row.TargetID,
		Format: domain.Format(row.Format), PackageFormat: domain.PackageFormat(row.PackageFormat),
		Options: options, Status: domain.Status(row.Status),
		Rows: row.Rows, Students: int(row.Students), Bytes: row.Bytes,
		FilePath: textOrEmpty(row.FilePath), ErrorCode: textOrEmpty(row.ErrorCode),
		ErrorMessage: textOrEmpty(row.ErrorMessage), RiverJobID: int8OrZero(row.RiverJobID),
		CreatedAt: row.CreatedAt, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		ExpiresAt: row.ExpiresAt,
	}, nil
}

// textOrEmpty maps SQL NULL to "".
func textOrEmpty(value pgtype.Text) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

// int8OrZero maps SQL NULL to 0.
func int8OrZero(value pgtype.Int8) int64 {
	if !value.Valid {
		return 0
	}
	return value.Int64
}

// truncate bounds a stable code column value.
func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
