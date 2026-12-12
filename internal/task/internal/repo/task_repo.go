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

// TaskRepo implements app.TaskRepo on task.tasks.
type TaskRepo struct {
	src func(context.Context) taskrepo.DBTX
}

// NewTaskRepo binds the repo to a query source (pool or ambient tx).
func NewTaskRepo(src func(context.Context) taskrepo.DBTX) *TaskRepo {
	return &TaskRepo{src: src}
}

func (r *TaskRepo) q(ctx context.Context) *taskrepo.Queries {
	return taskrepo.New(r.src(ctx))
}

// Create inserts one ACTIVE task.
func (r *TaskRepo) Create(ctx context.Context, task domain.Task) (domain.Task, error) {
	id, err := parseUUID(task.ID)
	if err != nil {
		return domain.Task{}, err
	}
	creatorID, err := parseUUID(task.CreatorID)
	if err != nil {
		return domain.Task{}, err
	}
	row, err := r.q(ctx).CreateTask(ctx, taskrepo.CreateTaskParams{
		ID: id, Title: task.Title, Description: optionalText(task.Description),
		CreatorID: creatorID, CreatorRole: task.CreatorRole,
		StartAt: task.StartAt, DueAt: task.DueAt,
	})
	if err != nil {
		return domain.Task{}, mapError(err, "create task")
	}
	return toTask(row), nil
}

// Get loads one task by id; missing rows become domain.NotFound.
func (r *TaskRepo) Get(ctx context.Context, taskID string) (domain.Task, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return domain.Task{}, err
	}
	row, err := r.q(ctx).GetTaskByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Task{}, domain.NotFound("任务不存在")
	}
	if err != nil {
		return domain.Task{}, wrap("get task", err)
	}
	return toTask(row), nil
}

// Lock loads one task with FOR UPDATE (inside the caller's transaction).
func (r *TaskRepo) Lock(ctx context.Context, taskID string) (domain.Task, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return domain.Task{}, err
	}
	row, err := r.q(ctx).LockTaskByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Task{}, domain.NotFound("任务不存在")
	}
	if err != nil {
		return domain.Task{}, wrap("lock task", err)
	}
	return toTask(row), nil
}

// ListAll lists one staff-wide keyset page.
func (r *TaskRepo) ListAll(ctx context.Context, query app.AllTaskQuery) ([]domain.Task, error) {
	creatorID, err := optionalUUID(query.CreatorID)
	if err != nil {
		return nil, err
	}
	targetID, err := optionalUUID(query.TargetID)
	if err != nil {
		return nil, err
	}
	beforeID, err := optionalUUID(query.BeforeID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTasks(ctx, taskrepo.ListTasksParams{
		Statuses: query.Statuses, CreatorID: creatorID,
		TargetType: optionalText(query.TargetType), TargetID: targetID,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: beforeID,
		LimitCount: int32(query.Limit),
	})
	if err != nil {
		return nil, wrap("list tasks", err)
	}
	return toTasks(rows), nil
}

// ListForMember lists one keyset page of tasks assigned to a user/class/team.
func (r *TaskRepo) ListForMember(ctx context.Context, query app.MemberTaskQuery) ([]domain.Task, error) {
	userID, err := parseUUID(query.UserID)
	if err != nil {
		return nil, err
	}
	classIDs, err := parseUUIDs(query.ClassIDs)
	if err != nil {
		return nil, err
	}
	teamIDs, err := parseUUIDs(query.TeamIDs)
	if err != nil {
		return nil, err
	}
	targetID, err := optionalUUID(query.TargetID)
	if err != nil {
		return nil, err
	}
	beforeID, err := optionalUUID(query.BeforeID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListMemberTasks(ctx, taskrepo.ListMemberTasksParams{
		Statuses: query.Statuses, UserID: userID, ClassIds: classIDs, TeamIds: teamIDs,
		TargetType: optionalText(query.TargetType), TargetID: targetID,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: beforeID,
		LimitCount: int32(query.Limit),
	})
	if err != nil {
		return nil, wrap("list member tasks", err)
	}
	return toTasks(rows), nil
}

// ListByTarget lists tasks targeting one class/team/user (status + keyset).
func (r *TaskRepo) ListByTarget(ctx context.Context, query app.TargetTaskQuery) ([]domain.Task, error) {
	id, err := parseUUID(query.TargetID)
	if err != nil {
		return nil, err
	}
	beforeID, err := optionalUUID(query.BeforeID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListTasksByTarget(ctx, taskrepo.ListTasksByTargetParams{
		TargetType: query.TargetType, TargetID: id, Statuses: query.Statuses,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: beforeID,
		LimitCount: int32(query.Limit),
	})
	if err != nil {
		return nil, wrap("list tasks by target", err)
	}
	return toTasks(rows), nil
}

// MarkArchived flips ACTIVE->ARCHIVED; ok=false means the CAS matched no row.
func (r *TaskRepo) MarkArchived(ctx context.Context, taskID, archivedBy string, archivedAt time.Time) (domain.Task, bool, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return domain.Task{}, false, err
	}
	archiver, err := parseUUID(archivedBy)
	if err != nil {
		return domain.Task{}, false, err
	}
	row, err := r.q(ctx).UpdateTaskStatusCAS(ctx, taskrepo.UpdateTaskStatusCASParams{
		Status: domain.StatusArchived, ArchivedBy: archiver, ArchivedAt: &archivedAt, ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Task{}, false, nil
	}
	if err != nil {
		return domain.Task{}, false, mapError(err, "archive task")
	}
	return toTask(row), true, nil
}

// Delete physically removes one task; false means the row was already gone.
func (r *TaskRepo) Delete(ctx context.Context, taskID string) (bool, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return false, err
	}
	rows, err := r.q(ctx).DeleteTask(ctx, id)
	if err != nil {
		return false, wrap("delete task", err)
	}
	return rows > 0, nil
}

func toTasks(rows []taskrepo.TaskTask) []domain.Task {
	tasks := make([]domain.Task, 0, len(rows))
	for _, row := range rows {
		tasks = append(tasks, toTask(row))
	}
	return tasks
}

func toTask(row taskrepo.TaskTask) domain.Task {
	return domain.Task{
		ID: row.ID.String(), Title: row.Title, Description: textValue(row.Description),
		CreatorID: row.CreatorID.String(), CreatorRole: row.CreatorRole,
		StartAt: row.StartAt, DueAt: row.DueAt, Status: row.Status,
		ArchivedBy: uuidPtrString(row.ArchivedBy), ArchivedAt: row.ArchivedAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// app.TaskRepo assertion.
var _ app.TaskRepo = (*TaskRepo)(nil)
