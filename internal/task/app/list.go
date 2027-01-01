package app

import (
	"context"
	"time"

	"jufe-algo/internal/task/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// List implements getTasks visibility: staff see every task, everyone else sees
// the tasks assigned to them (current user/class/team targets, 《任务》).
func (s *Service) List(ctx context.Context, actor authz.Principal, query ListQuery) (ListPage, error) {
	if err := validateTargetFilter(query); err != nil {
		return ListPage{}, err
	}
	statuses, err := normalizeStatuses(query.Status)
	if err != nil {
		return ListPage{}, err
	}
	if (query.BeforeCreatedAt == nil) != (query.BeforeID == "") {
		return ListPage{}, domain.Unprocessable("分页游标非法")
	}
	limit := normalizeLimit(query.Limit)
	tasks, err := s.listTasks(ctx, actor, query, statuses, limit)
	if err != nil {
		return ListPage{}, err
	}
	rows, page, err := s.buildRows(ctx, actor, tasks, limit)
	if err != nil {
		return ListPage{}, err
	}
	page.Rows = rows
	page.DataSyncedAt = s.dataSyncedAt(ctx)
	return page, nil
}

// validateTargetFilter requires target_type and target_id to be supplied together.
func validateTargetFilter(query ListQuery) error {
	if (query.TargetType == "") != (query.TargetID == "") {
		return domain.Unprocessable("target_type 与 target_id 必须同时提供")
	}
	switch query.TargetType {
	case "", domain.TargetTypeClass, domain.TargetTypeTeam, domain.TargetTypeUser:
		return nil
	default:
		return domain.Unprocessable("target_type 仅支持 CLASS/TEAM/USER")
	}
}

// listTasks fetches one page (limit+1 to detect the next page).
func (s *Service) listTasks(ctx context.Context, actor authz.Principal, query ListQuery, statuses []string, limit int) ([]domain.Task, error) {
	if isStaff(actor) {
		return s.tasks.ListAll(ctx, AllTaskQuery{
			Statuses: statuses, CreatorID: query.CreatorID,
			TargetType: query.TargetType, TargetID: query.TargetID,
			BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID,
			Limit: limit + 1,
		})
	}
	classIDs, teamIDs, err := s.myTaskScope(ctx, actor.UserID)
	if err != nil {
		return nil, err
	}
	return s.tasks.ListForMember(ctx, MemberTaskQuery{
		UserID: actor.UserID, ClassIDs: classIDs, TeamIDs: teamIDs,
		Statuses: statuses, TargetType: query.TargetType, TargetID: query.TargetID,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID,
		Limit: limit + 1,
	})
}

// buildRows batches items/targets/creators and judges only when the caller is a
// member (my_completed stays null otherwise, contract Task.my_completed).
func (s *Service) buildRows(ctx context.Context, actor authz.Principal, tasks []domain.Task, limit int) ([]ListRow, ListPage, error) {
	page := ListPage{}
	hasMore := len(tasks) > limit
	if hasMore {
		tasks = tasks[:limit]
	}
	rows := make([]ListRow, 0, len(tasks))
	if len(tasks) == 0 {
		return rows, page, nil
	}
	taskIDs := make([]string, 0, len(tasks))
	creatorIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		taskIDs = append(taskIDs, task.ID)
		creatorIDs = append(creatorIDs, task.CreatorID)
	}
	itemsByTask, err := s.itemsByTasks(ctx, taskIDs)
	if err != nil {
		return nil, page, err
	}
	targetsByTask, err := s.targetsByTasks(ctx, taskIDs)
	if err != nil {
		return nil, page, err
	}
	res := s.newResolver()
	creators, err := res.usersByIDs(ctx, creatorIDs)
	if err != nil {
		return nil, page, err
	}
	for _, task := range tasks {
		view, err := s.buildRow(ctx, actor, res, task, itemsByTask[task.ID], targetsByTask[task.ID], creators)
		if err != nil {
			return nil, page, err
		}
		rows = append(rows, ListRow{Task: view})
	}
	last := tasks[len(tasks)-1]
	page.HasMore = hasMore
	if hasMore {
		page.NextBeforeCreatedAt = &last.CreatedAt
		page.NextBeforeID = last.ID
	}
	return rows, page, nil
}

func (s *Service) buildRow(
	ctx context.Context,
	actor authz.Principal,
	res *resolver,
	task domain.Task,
	items []domain.Item,
	targets []domain.Target,
	creators map[string]User,
) (TaskView, error) {
	// ARCHIVED rows are rendered from the frozen snapshot only (R-W4-4):
	// resolving CLASS/TEAM now would leak renamed classes / new members into a
	// historical row and contradicts detail/statistics/progress behaviour.
	if task.Status == domain.StatusArchived {
		return s.archivedListRow(ctx, actor, task, creators)
	}
	scope, err := res.resolve(ctx, targets)
	if err != nil {
		return TaskView{}, err
	}
	task.Items = items
	task.Targets = scope.Targets
	view := taskView(task, creators[task.CreatorID].Name, s.clock.Now())
	view.Targets = targetViewsFromScope(scope.Targets, scope.MembersByTarget)
	view.MyCompleted = s.completedFlag(ctx, actor, task, scope.Members)
	return view, nil
}

// archivedListRow renders one ARCHIVED row from task_archives.snapshot without
// any ORG/TEAM resolution (frozen targets/items + frozen my_completed).
func (s *Service) archivedListRow(ctx context.Context, actor authz.Principal, task domain.Task, creators map[string]User) (TaskView, error) {
	snapshot, err := s.archivedSnapshot(ctx, task.ID)
	if err != nil {
		return TaskView{}, err
	}
	view := snapshotTaskView(snapshot)
	view.CreatorName = creators[task.CreatorID].Name
	view.Targets = snapshotTargetViews(snapshot)
	view.Items = itemViews(snapshotItems(snapshot))
	if progress, ok := snapshot.ProgressOf(actor.UserID); ok {
		completed := progress.Completed
		view.MyCompleted = &completed
	}
	return view, nil
}

// completedFlag computes my_completed for an ACTIVE row: nil when not a member.
func (s *Service) completedFlag(ctx context.Context, actor authz.Principal, task domain.Task, members []domain.Member) *bool {
	member, ok := memberByID(members, actor.UserID)
	if !ok {
		return nil
	}
	judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
	if err != nil {
		s.logger.Warn("task: judge list row failed", "task_id", task.ID, "err", err)
		return nil
	}
	completed := judgement.Completed(actor.UserID)
	return &completed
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
