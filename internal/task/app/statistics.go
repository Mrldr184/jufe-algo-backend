package app

import (
	"context"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/task/internal/domain"
)

// Statistics returns the aggregate completion view; archived tasks read the
// snapshot (08 §2.11 #4).
func (s *Service) Statistics(ctx context.Context, actor Actor, taskID string) (TaskStatistics, error) {
	task, err := s.tasks.Get(ctx, taskID)
	if err != nil {
		return TaskStatistics{}, err
	}
	// Permission is task-level in both modes: 学生 403 even when they are a
	// member (08 §0.1 task.stats_export), archived or not.
	if err := s.authorizeStatistics(ctx, actor, task); err != nil {
		return TaskStatistics{}, err
	}
	if task.Status == domain.StatusArchived {
		return s.archivedStatistics(ctx, task.ID)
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
		StartAt: task.StartAt, DueAt: task.DueAt,
		TotalMembers: len(scope.Members), CompletedMembers: completed,
		CompletionRate: percentFloat(completed, len(scope.Members)),
		Items:          itemStatistics(scope.Items, judgement),
		GeneratedAt:    s.clock.Now(),
	}, nil
}

// archivedStatistics renders the frozen statistics (no re-judging).
func (s *Service) archivedStatistics(ctx context.Context, taskID string) (TaskStatistics, error) {
	snapshot, err := s.archivedSnapshot(ctx, taskID)
	if err != nil {
		return TaskStatistics{}, err
	}
	completed := snapshot.CompletedCount()
	total := snapshot.MemberCount()
	items := make([]ItemStatistics, 0, len(snapshot.Items))
	for _, item := range snapshot.Items {
		items = append(items, ItemStatistics{
			ItemID: item.ItemID, Type: item.Type, Sort: snapshotItemSort(snapshot, item.ItemID),
			Label: displaySnapshotTitle(item), Done: item.Progress.Done,
		})
	}
	return TaskStatistics{
		TaskID: snapshot.Task.ID, TaskTitle: snapshot.Task.Title,
		Status: domain.StatusArchived, StartAt: snapshot.Task.StartAt, DueAt: snapshot.Task.DueAt,
		TotalMembers: total, CompletedMembers: completed,
		CompletionRate: percentFloat(completed, total), Items: items,
		FromSnapshot: true, GeneratedAt: snapshot.ArchivedAt,
	}, nil
}

// snapshotItemSort keeps the frozen item order (index of the item in the snapshot).
func snapshotItemSort(snapshot domain.Snapshot, itemID string) int {
	for index, item := range snapshot.Items {
		if item.ItemID == itemID {
			return index
		}
	}
	return 0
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
