package app

import (
	"context"
	"time"

	"jufe-algo/internal/task/internal/domain"
)

// List returns one keyset page of "我收到的" (default) or "我布置的" tasks
// (08 §2.11: 列表默认只含 ACTIVE；mine 永远只看 ACTIVE).
func (s *Service) List(ctx context.Context, actor Actor, query ListQuery) (ListPage, error) {
	scope, err := normalizeScope(query.Scope)
	if err != nil {
		return ListPage{}, err
	}
	if (query.BeforeCreatedAt == nil) != (query.BeforeID == "") {
		return ListPage{}, domain.Unprocessable("分页游标非法")
	}
	limit := normalizeLimit(query.Limit)
	var page ListPage
	var err2 error
	if scope == "created" {
		page, err2 = s.listCreated(ctx, actor, query, limit)
	} else {
		page, err2 = s.listMine(ctx, actor, query, limit)
	}
	if err2 != nil {
		return ListPage{}, err2
	}
	page.DataSyncedAt = s.dataSyncedAt(ctx)
	return page, nil
}

// dataSyncedAt reads the global OJ watermark best-effort: a missing port or a
// failed read only omits the display field, never fails the list.
func (s *Service) dataSyncedAt(ctx context.Context) *time.Time {
	if s.sync == nil {
		return nil
	}
	at, err := s.sync.GlobalLastSuccessAt(ctx)
	if err != nil {
		s.logger.Warn("task: read sync watermark failed", "err", err)
		return nil
	}
	return at
}

// listCreated lists tasks created by the caller with a status filter.
func (s *Service) listCreated(ctx context.Context, actor Actor, query ListQuery, limit int) (ListPage, error) {
	statuses, err := normalizeStatuses(query.Status)
	if err != nil {
		return ListPage{}, err
	}
	tasks, err := s.tasks.ListByCreator(ctx, CreatorTaskQuery{
		CreatorID: actor.ID, Statuses: statuses,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID,
		Limit: limit + 1,
	})
	if err != nil {
		return ListPage{}, err
	}
	return s.buildPage(ctx, actor, tasks, limit, false)
}

// listMine lists tasks assigned to the caller through user/class/team targets.
func (s *Service) listMine(ctx context.Context, actor Actor, query ListQuery, limit int) (ListPage, error) {
	classIDs, teamIDs, err := s.myTaskScope(ctx, actor.ID)
	if err != nil {
		return ListPage{}, err
	}
	tasks, err := s.tasks.ListForMember(ctx, MemberTaskQuery{
		UserID: actor.ID, ClassIDs: classIDs, TeamIDs: teamIDs,
		Statuses:        []string{domain.StatusActive},
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID,
		Limit: limit + 1,
	})
	if err != nil {
		return ListPage{}, err
	}
	return s.buildPage(ctx, actor, tasks, limit, true)
}

// buildPage batches items/targets/creators and judges only the caller's rows
// (one Judge call per row — the single entry, R-W4-1).
func (s *Service) buildPage(ctx context.Context, actor Actor, tasks []domain.Task, limit int, withProgress bool) (ListPage, error) {
	page := ListPage{Rows: make([]ListRow, 0, limit)}
	hasMore := len(tasks) > limit
	if hasMore {
		tasks = tasks[:limit]
	}
	if len(tasks) == 0 {
		return page, nil
	}
	taskIDs := make([]string, 0, len(tasks))
	creatorIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		taskIDs = append(taskIDs, task.ID)
		creatorIDs = append(creatorIDs, task.CreatorID)
	}
	itemsByTask, err := s.itemsByTasks(ctx, taskIDs)
	if err != nil {
		return ListPage{}, err
	}
	targetsByTask, err := s.targetsByTasks(ctx, taskIDs)
	if err != nil {
		return ListPage{}, err
	}
	res := s.newResolver()
	creators, err := res.usersByIDs(ctx, creatorIDs)
	if err != nil {
		return ListPage{}, err
	}
	for _, task := range tasks {
		row, err := s.buildRow(ctx, actor, res, task, itemsByTask[task.ID], targetsByTask[task.ID], creators, withProgress)
		if err != nil {
			return ListPage{}, err
		}
		page.Rows = append(page.Rows, row)
	}
	last := tasks[len(tasks)-1]
	page.HasMore = hasMore
	if hasMore {
		page.NextBeforeCreatedAt = &last.CreatedAt
		page.NextBeforeID = last.ID
	}
	return page, nil
}

func (s *Service) buildRow(
	ctx context.Context,
	actor Actor,
	res *resolver,
	task domain.Task,
	items []domain.Item,
	targets []domain.Target,
	creators map[string]User,
	withProgress bool,
) (ListRow, error) {
	scope, err := res.resolve(ctx, targets)
	if err != nil {
		return ListRow{}, err
	}
	task.Items = items
	task.Targets = scope.Targets
	view := taskView(task, creators[task.CreatorID].Name, s.clock.Now())
	view.Targets = targetViewsFromScope(scope.Targets, scope.MembersByTarget)
	row := ListRow{Task: view}
	if !withProgress {
		return row, nil
	}
	member := domain.Member{UserID: actor.ID, Name: actor.Name, Role: string(actor.Role)}
	judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
	if err != nil {
		return ListRow{}, err
	}
	progress, ok := judgement.ProgressOf(actor.ID)
	row.MyProgress = progressView(task.ID, actor.ID, items, progress, ok)
	return row, nil
}

// targetsByTasks batches target loading (no per-task N+1).
func (s *Service) targetsByTasks(ctx context.Context, taskIDs []string) (map[string][]domain.Target, error) {
	grouped := make(map[string][]domain.Target, len(taskIDs))
	if len(taskIDs) == 0 {
		return grouped, nil
	}
	targets, err := s.targets.ListByTasks(ctx, taskIDs)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		grouped[target.TaskID] = append(grouped[target.TaskID], target)
	}
	return grouped, nil
}
