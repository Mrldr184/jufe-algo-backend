package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
	taskrepo "jufe-algo/internal/task/internal/repo/db"
)

// ArchiveRepo implements app.ArchiveRepo on task.task_archives.
type ArchiveRepo struct {
	src func(context.Context) taskrepo.DBTX
}

// NewArchiveRepo binds the repo to a query source.
func NewArchiveRepo(src func(context.Context) taskrepo.DBTX) *ArchiveRepo {
	return &ArchiveRepo{src: src}
}

func (r *ArchiveRepo) q(ctx context.Context) *taskrepo.Queries {
	return taskrepo.New(r.src(ctx))
}

// Insert freezes one snapshot (same transaction as the status CAS).
func (r *ArchiveRepo) Insert(ctx context.Context, taskID string, payload []byte, archivedBy string, archivedAt time.Time) error {
	task, err := parseUUID(taskID)
	if err != nil {
		return err
	}
	archiver, err := parseUUID(archivedBy)
	if err != nil {
		return err
	}
	if err := r.q(ctx).InsertTaskArchive(ctx, taskrepo.InsertTaskArchiveParams{
		TaskID: task, Snapshot: payload, ArchivedBy: archiver, ArchivedAt: archivedAt,
	}); err != nil {
		return mapError(err, "insert task archive")
	}
	return nil
}

// Get loads and version-checks one snapshot.
func (r *ArchiveRepo) Get(ctx context.Context, taskID string) (domain.Snapshot, bool, error) {
	task, err := parseUUID(taskID)
	if err != nil {
		return domain.Snapshot{}, false, err
	}
	row, err := r.q(ctx).GetTaskArchive(ctx, task)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Snapshot{}, false, nil
	}
	if err != nil {
		return domain.Snapshot{}, false, wrap("get task archive", err)
	}
	snapshot, err := domain.ParseSnapshot(row.Snapshot)
	if err != nil {
		return domain.Snapshot{}, false, err
	}
	return snapshot, true, nil
}

// app.ArchiveRepo assertion.
var _ app.ArchiveRepo = (*ArchiveRepo)(nil)
