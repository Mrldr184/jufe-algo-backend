package app

import (
	"context"
	"encoding/json"
	"time"

	"jufe-algo/internal/task/internal/domain"
)

// taskScope is one task's loaded items, resolved targets and current members.
type taskScope struct {
	Items           []domain.Item
	Targets         []domain.Target
	Members         []domain.Member
	MembersByTarget map[string][]string
}

// archiveLocked freezes the task snapshot then flips ACTIVE->ARCHIVED (CAS).
// It MUST run inside the transaction that already holds the task row lock
// (R-W4-5): checks committed before the lock are in the snapshot, checks that
// arrive after the archive hit the CAS/409 path.
func (s *Service) archiveLocked(ctx context.Context, task domain.Task, archivedBy string, archivedAt time.Time) error {
	scope, err := s.loadScope(ctx, task.ID)
	if err != nil {
		return err
	}
	task.Items = scope.Items
	task.Targets = scope.Targets
	judgement, err := s.judge.Judge(ctx, task, scope.Members)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(domain.BuildSnapshot(task, scope.Members, judgement, archivedAt))
	if err != nil {
		return err
	}
	if err := s.archives.Insert(ctx, task.ID, payload, archivedBy, archivedAt); err != nil {
		return err
	}
	_, ok, err := s.tasks.MarkArchived(ctx, task.ID, archivedBy, archivedAt)
	if err != nil {
		return err
	}
	if !ok {
		return domain.FailedPrecondition("任务已被归档，请刷新后重试")
	}
	return nil
}

// loadScope loads items/targets/members for one task with a fresh request-local
// resolver (single-task use cases: detail/progress/statistics/archive).
func (s *Service) loadScope(ctx context.Context, taskID string) (taskScope, error) {
	return s.loadScopeWith(ctx, s.newResolver(), taskID)
}

// loadScopeWith is the batch variant sharing one resolver across list rows.
func (s *Service) loadScopeWith(ctx context.Context, res *resolver, taskID string) (taskScope, error) {
	items, err := s.items.ListByTask(ctx, taskID)
	if err != nil {
		return taskScope{}, err
	}
	rows, err := s.targets.ListByTask(ctx, taskID)
	if err != nil {
		return taskScope{}, err
	}
	scope, err := res.resolve(ctx, rows)
	if err != nil {
		return taskScope{}, err
	}
	return taskScope{
		Items: items, Targets: scope.Targets, Members: scope.Members,
		MembersByTarget: scope.MembersByTarget,
	}, nil
}

func (s *Service) newResolver() *resolver {
	return newResolver(s.classes, s.teams, s.users)
}

// Members resolves the task's current ACTIVE members (cross-domain Reader/export).
func (s *Service) Members(ctx context.Context, taskID string) ([]domain.Member, error) {
	scope, err := s.loadScope(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return scope.Members, nil
}

// Snapshot returns the frozen archive snapshot of a task (empty when none).
func (s *Service) Snapshot(ctx context.Context, taskID string) (domain.Snapshot, bool, error) {
	return s.archives.Get(ctx, taskID)
}

// archivedSnapshot loads the frozen snapshot of an archived task.
func (s *Service) archivedSnapshot(ctx context.Context, taskID string) (domain.Snapshot, error) {
	snapshot, ok, err := s.archives.Get(ctx, taskID)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if !ok {
		return domain.Snapshot{}, domain.NotFound("任务归档快照不存在")
	}
	return snapshot, nil
}

// snapshotItems rebuilds item metadata from a snapshot (progress views need it).
func snapshotItems(snapshot domain.Snapshot) []domain.Item {
	items := make([]domain.Item, 0, len(snapshot.Items))
	for _, item := range snapshot.Items {
		items = append(items, domain.Item{
			ID: item.ItemID, Type: item.Type, Platform: item.Platform,
			ProblemKey: item.ProblemKey, ProblemName: item.ProblemName,
			ProblemURL: item.ProblemURL, TargetCount: item.TargetCount,
			ManualTitle: item.ManualTitle, ManualDesc: item.ManualDesc,
		})
	}
	return items
}
