package repo

import (
	"context"

	"jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
	taskrepo "jufe-algo/internal/task/internal/repo/db"
)

// TargetRepo implements app.TargetRepo on task.task_targets.
type TargetRepo struct {
	src func(context.Context) taskrepo.DBTX
}

// NewTargetRepo binds the repo to a query source.
func NewTargetRepo(src func(context.Context) taskrepo.DBTX) *TargetRepo {
	return &TargetRepo{src: src}
}

func (r *TargetRepo) q(ctx context.Context) *taskrepo.Queries {
	return taskrepo.New(r.src(ctx))
}

// Insert writes a task's targets (unique per (task,type,id)).
func (r *TargetRepo) Insert(ctx context.Context, targets []domain.Target) error {
	queries := r.q(ctx)
	for _, target := range targets {
		id, err := parseUUID(target.ID)
		if err != nil {
			return err
		}
		taskID, err := parseUUID(target.TaskID)
		if err != nil {
			return err
		}
		targetID, err := parseUUID(target.TargetID)
		if err != nil {
			return err
		}
		err = queries.InsertTaskTarget(ctx, taskrepo.InsertTaskTargetParams{
			ID: id, TaskID: taskID, TargetType: target.Type, TargetID: targetID,
		})
		if err != nil {
			return mapError(err, "insert task target")
		}
	}
	return nil
}

// ListByTask returns one task's targets.
func (r *TargetRepo) ListByTask(ctx context.Context, taskID string) ([]domain.Target, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTargetsByTask(ctx, id)
	if err != nil {
		return nil, wrap("list task targets", err)
	}
	return toTargets(rows), nil
}

// ListByTasks batch-loads targets for many tasks.
func (r *TargetRepo) ListByTasks(ctx context.Context, taskIDs []string) ([]domain.Target, error) {
	if len(taskIDs) == 0 {
		return []domain.Target{}, nil
	}
	ids, err := parseUUIDs(taskIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTargetsByTaskIDs(ctx, ids)
	if err != nil {
		return nil, wrap("list task targets by tasks", err)
	}
	return toTargets(rows), nil
}

// Exists reports whether any task targets the given object.
func (r *TargetRepo) Exists(ctx context.Context, targetType, targetID string) (bool, error) {
	id, err := parseUUID(targetID)
	if err != nil {
		return false, err
	}
	exists, err := r.q(ctx).TaskTargetExists(ctx, taskrepo.TaskTargetExistsParams{TargetType: targetType, TargetID: id})
	if err != nil {
		return false, wrap("task target exists", err)
	}
	return exists, nil
}

// ActiveTargetIDs lists distinct targets of one type referenced by ACTIVE tasks.
func (r *TargetRepo) ActiveTargetIDs(ctx context.Context, targetType string) ([]string, error) {
	rows, err := r.q(ctx).ListActiveTargetIDsByType(ctx, targetType)
	if err != nil {
		return nil, wrap("list active target ids", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.String())
	}
	return ids, nil
}

func toTargets(rows []taskrepo.TaskTaskTarget) []domain.Target {
	targets := make([]domain.Target, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, domain.Target{
			ID: row.ID.String(), TaskID: row.TaskID.String(),
			Type: row.TargetType, TargetID: row.TargetID.String(),
		})
	}
	return targets
}

// app.TargetRepo assertion.
var _ app.TargetRepo = (*TargetRepo)(nil)
