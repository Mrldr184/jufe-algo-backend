package app

import (
	"context"

	"jufe-algo/internal/task/internal/domain"
)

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
		if containsString(members, userID) {
			return []string{teamID}, nil
		}
	}
	return []string{}, nil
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

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
