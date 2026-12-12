package repo

import (
	"context"

	"jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
	taskrepo "jufe-algo/internal/task/internal/repo/db"
)

// CheckRepo implements app.CheckRepo on task.task_checks.
type CheckRepo struct {
	src func(context.Context) taskrepo.DBTX
}

// NewCheckRepo binds the repo to a query source.
func NewCheckRepo(src func(context.Context) taskrepo.DBTX) *CheckRepo {
	return &CheckRepo{src: src}
}

func (r *CheckRepo) q(ctx context.Context) *taskrepo.Queries {
	return taskrepo.New(r.src(ctx))
}

// Insert writes one manual confirmation (ON CONFLICT DO NOTHING keeps it idempotent).
func (r *CheckRepo) Insert(ctx context.Context, check domain.Check) (bool, error) {
	taskID, err := parseUUID(check.TaskID)
	if err != nil {
		return false, err
	}
	itemID, err := parseUUID(check.ItemID)
	if err != nil {
		return false, err
	}
	userID, err := parseUUID(check.UserID)
	if err != nil {
		return false, err
	}
	checkedBy, err := parseUUID(check.CheckedBy)
	if err != nil {
		return false, err
	}
	rows, err := r.q(ctx).InsertTaskCheck(ctx, taskrepo.InsertTaskCheckParams{
		TaskID: taskID, ItemID: itemID, UserID: userID, CheckedBy: checkedBy,
		Note: optionalText(check.Note), CheckedAt: check.CheckedAt,
	})
	if err != nil {
		return false, mapError(err, "insert task check")
	}
	return rows > 0, nil
}

// Delete revokes one manual confirmation.
func (r *CheckRepo) Delete(ctx context.Context, taskID, itemID, userID string) (bool, error) {
	task, err := parseUUID(taskID)
	if err != nil {
		return false, err
	}
	item, err := parseUUID(itemID)
	if err != nil {
		return false, err
	}
	user, err := parseUUID(userID)
	if err != nil {
		return false, err
	}
	rows, err := r.q(ctx).DeleteTaskCheck(ctx, taskrepo.DeleteTaskCheckParams{
		TaskID: task, ItemID: item, UserID: user,
	})
	if err != nil {
		return false, wrap("delete task check", err)
	}
	return rows > 0, nil
}

// ListByTask returns every manual confirmation of one task.
func (r *CheckRepo) ListByTask(ctx context.Context, taskID string) ([]domain.Check, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListChecksByTask(ctx, id)
	if err != nil {
		return nil, wrap("list task checks", err)
	}
	return toChecks(rows), nil
}

// ListByTaskUsers returns the confirmations of selected members.
func (r *CheckRepo) ListByTaskUsers(ctx context.Context, taskID string, userIDs []string) ([]domain.Check, error) {
	if len(userIDs) == 0 {
		return []domain.Check{}, nil
	}
	task, err := parseUUID(taskID)
	if err != nil {
		return nil, err
	}
	users, err := parseUUIDs(userIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListChecksByTaskUsers(ctx, taskrepo.ListChecksByTaskUsersParams{TaskID: task, UserIds: users})
	if err != nil {
		return nil, wrap("list task checks by users", err)
	}
	return toChecks(rows), nil
}

// DeleteByUser removes every manual confirmation of one user (account deletion).
func (r *CheckRepo) DeleteByUser(ctx context.Context, userID string) (int64, error) {
	user, err := parseUUID(userID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).DeleteTaskChecksByUser(ctx, user)
	if err != nil {
		return 0, wrap("delete task checks by user", err)
	}
	return rows, nil
}

// CountByTask counts one task's manual confirmations (delete digest).
func (r *CheckRepo) CountByTask(ctx context.Context, taskID string) (int64, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return 0, err
	}
	rows, err := r.q(ctx).CountChecksByTask(ctx, id)
	if err != nil {
		return 0, wrap("count task checks", err)
	}
	return rows, nil
}

func toChecks(rows []taskrepo.TaskTaskCheck) []domain.Check {
	checks := make([]domain.Check, 0, len(rows))
	for _, row := range rows {
		checks = append(checks, domain.Check{
			TaskID: row.TaskID.String(), ItemID: row.ItemID.String(), UserID: row.UserID.String(),
			CheckedBy: row.CheckedBy.String(), Note: textValue(row.Note), CheckedAt: row.CheckedAt,
		})
	}
	return checks
}

// app.CheckRepo assertion.
var _ app.CheckRepo = (*CheckRepo)(nil)
