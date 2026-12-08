package app

import (
	"context"
	"strings"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"
)

// userName resolves one display name (best effort: an empty name is rendered).
func (s *Service) userName(ctx context.Context, userID string) string {
	users, err := s.users.GetUsersByIDs(ctx, []string{userID})
	if err != nil {
		s.logger.Warn("task: resolve user name failed", "user_id", userID, "err", err)
		return ""
	}
	if len(users) == 0 {
		return ""
	}
	return users[0].Name
}

// Progress returns the caller's completion on one task; archived tasks read the
// snapshot only (R-W4-4).
func (s *Service) Progress(ctx context.Context, actor Actor, taskID string) (UserProgress, error) {
	task, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return UserProgress{}, err
	}
	if task.Status == domain.StatusArchived {
		return s.archivedProgress(ctx, actor, task.ID)
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return UserProgress{}, err
	}
	if !s.canView(actor, task, scope.Members) {
		return UserProgress{}, problem.ErrForbidden("无权查看该任务进度")
	}
	task.Items = scope.Items
	member, isMember := memberByID(scope.Members, actor.ID)
	if !isMember {
		return *progressView(task.ID, actor.ID, scope.Items, domain.Progress{UserID: actor.ID}, false), nil
	}
	judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
	if err != nil {
		return UserProgress{}, err
	}
	progress, _ := judgement.ProgressOf(actor.ID)
	return *progressView(task.ID, actor.ID, scope.Items, progress, true), nil
}

func (s *Service) archivedProgress(ctx context.Context, actor Actor, taskID string) (UserProgress, error) {
	snapshot, err := s.archivedSnapshot(ctx, taskID)
	if err != nil {
		return UserProgress{}, err
	}
	if !s.canViewSnapshot(actor, snapshot) {
		return UserProgress{}, problem.ErrForbidden("无权查看该任务进度")
	}
	items := snapshotItems(snapshot)
	progress, ok := snapshot.ProgressOf(actor.ID)
	return *progressView(taskID, actor.ID, items, progress, ok), nil
}

// Statistics returns the aggregate completion view; archived tasks read the
// snapshot (08 §2.11 #4).
func (s *Service) Statistics(ctx context.Context, actor Actor, taskID string) (TaskStatistics, error) {
	task, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return TaskStatistics{}, err
	}
	if task.Status == domain.StatusArchived {
		return s.archivedStatistics(ctx, actor, task.ID)
	}
	if err := s.authorizeStatistics(ctx, actor, task); err != nil {
		return TaskStatistics{}, err
	}
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return TaskStatistics{}, err
	}
	task.Items = scope.Items
	task.Targets = scope.Targets
	judgement, err := s.judge.Judge(ctx, task, scope.Members)
	if err != nil {
		return TaskStatistics{}, err
	}
	completed := completedCount(judgement)
	return TaskStatistics{
		TaskID: task.ID, TaskTitle: task.Title, Status: task.Status,
		TotalMembers: len(scope.Members), CompletedMembers: completed,
		CompletionRate: percent(completed, len(scope.Members)),
		Items:          itemStatistics(scope.Items, judgement, len(scope.Members)),
	}, nil
}

func (s *Service) archivedStatistics(ctx context.Context, actor Actor, taskID string) (TaskStatistics, error) {
	snapshot, err := s.archivedSnapshot(ctx, taskID)
	if err != nil {
		return TaskStatistics{}, err
	}
	if !s.canViewSnapshot(actor, snapshot) {
		return TaskStatistics{}, problem.ErrForbidden("无权查看该任务统计")
	}
	completed := snapshot.CompletedCount()
	total := snapshot.MemberCount()
	items := make([]ItemStatistics, 0, len(snapshot.Items))
	for _, item := range snapshot.Items {
		items = append(items, ItemStatistics{
			ItemID: item.ItemID, Type: item.Type, Title: displaySnapshotTitle(item),
			Done: item.Progress.Done, Total: total,
		})
	}
	return TaskStatistics{
		TaskID: snapshot.Task.ID, TaskTitle: snapshot.Task.Title,
		Status: domain.StatusArchived, TotalMembers: total, CompletedMembers: completed,
		CompletionRate: percent(completed, total), Items: items,
	}, nil
}

// displaySnapshotTitle mirrors Item.DisplayTitle for frozen items.
func displaySnapshotTitle(item domain.SnapshotItem) string {
	return domain.Item{
		Type: item.Type, Platform: item.Platform, ProblemKey: item.ProblemKey,
		ProblemName: item.ProblemName, TargetCount: item.TargetCount, ManualTitle: item.ManualTitle,
	}.DisplayTitle()
}

// authorizeStatistics applies task.stats_export (assistant limited to own
// elective class; the creator may always read own task statistics).
func (s *Service) authorizeStatistics(ctx context.Context, actor Actor, task domain.Task) error {
	if actor.ID == task.CreatorID {
		return nil
	}
	inScope := false
	if actor.Role == authz.RoleAssistant {
		ok, err := s.assistantOwnsTaskClass(ctx, actor.ID, task.ID)
		if err != nil {
			return err
		}
		inScope = ok
	}
	return authz.Authorize(actor.principal(), authz.TaskStatsExport, authz.Attrs{InAssistantScope: inScope})
}

// assistantOwnsTaskClass reports whether one of the task's CLASS targets is the
// assistant's own elective class (08 §0.1: 助教限本人选班班).
func (s *Service) assistantOwnsTaskClass(ctx context.Context, actorID, taskID string) (bool, error) {
	classes, err := s.classes.GetUserClasses(ctx, actorID)
	if err != nil {
		return false, err
	}
	if classes.ElectiveClassID == "" {
		return false, nil
	}
	targets, err := s.targets.ListByTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	for _, target := range targets {
		if target.Type == domain.TargetTypeClass && target.TargetID == classes.ElectiveClassID {
			return true, nil
		}
	}
	return false, nil
}

// TargetSummary returns class/team task-completion counts (08 §10.4 / B7).
func (s *Service) TargetSummary(ctx context.Context, actor Actor, rawType, targetID, rawStatus string) (TargetSummary, error) {
	targetType, err := normalizeTargetType(rawType)
	if err != nil {
		return TargetSummary{}, err
	}
	statuses, err := normalizeStatuses(rawStatus)
	if err != nil {
		return TargetSummary{}, err
	}
	name, err := s.targetObjectName(ctx, targetType, targetID)
	if err != nil {
		return TargetSummary{}, err
	}
	tasks, err := s.tasks.ListByTarget(ctx, targetType, targetID, statuses)
	if err != nil {
		return TargetSummary{}, err
	}
	summary := TargetSummary{TargetType: targetType, TargetID: targetID, TargetName: name}
	scope, err := s.newResolver().resolve(ctx, []domain.Target{{Type: targetType, TargetID: targetID}})
	if err != nil {
		return TargetSummary{}, err
	}
	for _, task := range tasks {
		row, err := s.targetSummaryRow(ctx, task, scope.Members)
		if err != nil {
			return TargetSummary{}, err
		}
		summary.Rows = append(summary.Rows, row)
	}
	return summary, nil
}

// targetSummaryRow builds one row; archived tasks read their snapshot.
func (s *Service) targetSummaryRow(ctx context.Context, task domain.Task, members []domain.Member) (TargetSummaryRow, error) {
	row := TargetSummaryRow{TaskID: task.ID, Title: task.Title, Status: task.Status, StartAt: task.StartAt, DueAt: task.DueAt}
	if task.Status == domain.StatusArchived {
		snapshot, err := s.archivedSnapshot(ctx, task.ID)
		if err != nil {
			return TargetSummaryRow{}, err
		}
		row.ItemCount = len(snapshot.Items)
		row.TotalMembers = snapshot.MemberCount()
		row.DoneMembers = snapshot.CompletedCount()
		row.CompletionRate = percent(row.DoneMembers, row.TotalMembers)
		return row, nil
	}
	items, err := s.items.ListByTask(ctx, task.ID)
	if err != nil {
		return TargetSummaryRow{}, err
	}
	task.Items = items
	judgement, err := s.judge.Judge(ctx, task, members)
	if err != nil {
		return TargetSummaryRow{}, err
	}
	row.ItemCount = len(items)
	row.TotalMembers = len(members)
	row.DoneMembers = completedCount(judgement)
	row.CompletionRate = percent(row.DoneMembers, row.TotalMembers)
	return row, nil
}

// BadgeCounts counts ACTIVE tasks assigned to me by someone else that I have not
// finished (R-W4-11; self-created and archived tasks excluded).
func (s *Service) BadgeCounts(ctx context.Context, actor Actor) (int, error) {
	classIDs, teamIDs, err := s.myTaskScope(ctx, actor.ID)
	if err != nil {
		return 0, err
	}
	tasks, err := s.tasks.ListForMember(ctx, MemberTaskQuery{
		UserID: actor.ID, ClassIDs: classIDs, TeamIDs: teamIDs,
		Statuses: []string{domain.StatusActive}, Limit: 200,
	})
	if err != nil {
		return 0, err
	}
	taskIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if task.CreatorID != actor.ID {
			taskIDs = append(taskIDs, task.ID)
		}
	}
	itemsByTask, err := s.itemsByTasks(ctx, taskIDs)
	if err != nil {
		return 0, err
	}
	member := domain.Member{UserID: actor.ID, Name: actor.Name, Role: string(actor.Role)}
	count := 0
	for _, task := range tasks {
		if task.CreatorID == actor.ID {
			continue
		}
		task.Items = itemsByTask[task.ID]
		judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
		if err != nil {
			return 0, err
		}
		if !judgement.Completed(actor.ID) {
			count++
		}
	}
	return count, nil
}

// myTaskScope resolves the caller's current class/team ids (task targets use
// the current membership, so a class/team change moves tasks immediately).
func (s *Service) myTaskScope(ctx context.Context, userID string) ([]string, []string, error) {
	classes, err := s.classes.GetUserClasses(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	classIDs := make([]string, 0, 2)
	if classes.AdminClassID != "" {
		classIDs = append(classIDs, classes.AdminClassID)
	}
	if classes.ElectiveClassID != "" {
		classIDs = append(classIDs, classes.ElectiveClassID)
	}
	teamIDs, err := s.myTeamIDs(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	return classIDs, teamIDs, nil
}

// myTeamIDs finds the caller's team through the ACTIVE task targets; TEAM's
// port only lists members of a known team (R-W4-3), so TASK probes the teams
// that actually appear on tasks (one membership per user, early exit).
func (s *Service) myTeamIDs(ctx context.Context, userID string) ([]string, error) {
	teamIDs, err := s.targets.ActiveTargetIDs(ctx, domain.TargetTypeTeam)
	if err != nil {
		return nil, err
	}
	for _, teamID := range teamIDs {
		members, err := s.teams.ListTeamMembers(ctx, teamID)
		if err != nil {
			return nil, err
		}
		for _, member := range members {
			if member == userID {
				return []string{teamID}, nil
			}
		}
	}
	return []string{}, nil
}

func normalizeTargetType(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case domain.TargetTypeClass:
		return domain.TargetTypeClass, nil
	case domain.TargetTypeTeam:
		return domain.TargetTypeTeam, nil
	default:
		return "", domain.Unprocessable("targetType 仅支持 CLASS/TEAM")
	}
}

// targetObjectName validates the target exists (archived class/disbanded team
// still counts as existing) and returns its display name.
func (s *Service) targetObjectName(ctx context.Context, targetType, targetID string) (string, error) {
	if targetType == domain.TargetTypeClass {
		brief, ok, err := s.classes.GetClassBrief(ctx, targetID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", domain.NotFound("班级不存在")
		}
		return brief.Name, nil
	}
	brief, ok, err := s.teams.TeamBrief(ctx, targetID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.NotFound("团队不存在")
	}
	return brief.Name, nil
}

// itemsByTasks batches item loading for list/badge (no per-task N+1).
func (s *Service) itemsByTasks(ctx context.Context, taskIDs []string) (map[string][]domain.Item, error) {
	grouped := make(map[string][]domain.Item, len(taskIDs))
	if len(taskIDs) == 0 {
		return grouped, nil
	}
	items, err := s.items.ListByTasks(ctx, taskIDs)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		grouped[item.TaskID] = append(grouped[item.TaskID], item)
	}
	return grouped, nil
}
