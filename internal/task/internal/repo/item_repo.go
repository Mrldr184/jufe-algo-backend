package repo

import (
	"context"

	"jufe-algo/internal/task/app"
	"jufe-algo/internal/task/internal/domain"
	taskrepo "jufe-algo/internal/task/internal/repo/db"
)

// ItemRepo implements app.ItemRepo on task.task_items.
type ItemRepo struct {
	src func(context.Context) taskrepo.DBTX
}

// NewItemRepo binds the repo to a query source.
func NewItemRepo(src func(context.Context) taskrepo.DBTX) *ItemRepo {
	return &ItemRepo{src: src}
}

func (r *ItemRepo) q(ctx context.Context) *taskrepo.Queries {
	return taskrepo.New(r.src(ctx))
}

// Insert writes a task's items (one row each; a task has at most 50).
func (r *ItemRepo) Insert(ctx context.Context, items []domain.Item) error {
	queries := r.q(ctx)
	for _, item := range items {
		id, err := parseUUID(item.ID)
		if err != nil {
			return err
		}
		taskID, err := parseUUID(item.TaskID)
		if err != nil {
			return err
		}
		err = queries.InsertTaskItem(ctx, taskrepo.InsertTaskItemParams{
			ID: id, TaskID: taskID, Type: item.Type, Sort: int32(item.Sort),
			Platform: optionalText(item.Platform), ProblemKey: optionalText(item.ProblemKey),
			ProblemName: optionalText(item.ProblemName), ProblemUrl: optionalText(item.ProblemURL),
			TargetCount: optionalInt4(item.TargetCount),
			ManualTitle: optionalText(item.ManualTitle), ManualDesc: optionalText(item.ManualDesc),
		})
		if err != nil {
			return mapError(err, "insert task item")
		}
	}
	return nil
}

// ListByTask returns one task's items in sort order.
func (r *ItemRepo) ListByTask(ctx context.Context, taskID string) ([]domain.Item, error) {
	id, err := parseUUID(taskID)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListItemsByTask(ctx, id)
	if err != nil {
		return nil, wrap("list task items", err)
	}
	return toItems(rows), nil
}

// ListByTasks batch-loads items for many tasks (list/badge, no N+1).
func (r *ItemRepo) ListByTasks(ctx context.Context, taskIDs []string) ([]domain.Item, error) {
	if len(taskIDs) == 0 {
		return []domain.Item{}, nil
	}
	ids, err := parseUUIDs(taskIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.q(ctx).ListItemsByTaskIDs(ctx, ids)
	if err != nil {
		return nil, wrap("list task items by tasks", err)
	}
	return toItems(rows), nil
}

func toItems(rows []taskrepo.TaskTaskItem) []domain.Item {
	items := make([]domain.Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, domain.Item{
			ID: row.ID.String(), TaskID: row.TaskID.String(), Type: row.Type, Sort: int(row.Sort),
			Platform: textValue(row.Platform), ProblemKey: textValue(row.ProblemKey),
			ProblemName: textValue(row.ProblemName), ProblemURL: textValue(row.ProblemUrl),
			TargetCount: intValue(row.TargetCount),
			ManualTitle: textValue(row.ManualTitle), ManualDesc: textValue(row.ManualDesc),
		})
	}
	return items
}

// app.ItemRepo assertion.
var _ app.ItemRepo = (*ItemRepo)(nil)
