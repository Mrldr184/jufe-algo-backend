package app

import (
	"context"
	"time"

	"jufe-algo/internal/task/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// badgePageSize is the keyset page used while counting; the badge must not be
// capped by a single page (>=201 unfinished tasks must all be counted).
const badgePageSize = 100

// BadgeCounts counts ACTIVE tasks assigned to me by someone else that I have not
// finished (R-W4-11; self-created and archived tasks excluded).
//
// It walks every keyset page instead of silently truncating at a fixed limit.
func (s *Service) BadgeCounts(ctx context.Context, actor authz.Principal) (int, error) {
	classIDs, teamIDs, err := s.myTaskScope(ctx, actor.UserID)
	if err != nil {
		return 0, err
	}
	count := 0
	var beforeAt *time.Time
	beforeID := ""
	for {
		tasks, err := s.tasks.ListForMember(ctx, MemberTaskQuery{
			UserID: actor.UserID, ClassIDs: classIDs, TeamIDs: teamIDs,
			Statuses:        []string{domain.StatusActive},
			BeforeCreatedAt: beforeAt, BeforeID: beforeID,
			Limit: badgePageSize,
		})
		if err != nil {
			return 0, err
		}
		pageCount, err := s.countUnfinished(ctx, actor, tasks)
		if err != nil {
			return 0, err
		}
		count += pageCount
		if len(tasks) < badgePageSize {
			return count, nil
		}
		last := tasks[len(tasks)-1]
		beforeAt = &last.CreatedAt
		beforeID = last.ID
	}
}

// countUnfinished judges one page for the caller (single Judge entry).
func (s *Service) countUnfinished(ctx context.Context, actor authz.Principal, tasks []domain.Task) (int, error) {
	if len(tasks) == 0 {
		return 0, nil
	}
	taskIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if task.CreatorID != actor.UserID {
			taskIDs = append(taskIDs, task.ID)
		}
	}
	itemsByTask, err := s.itemsByTasks(ctx, taskIDs)
	if err != nil {
		return 0, err
	}
	member := domain.Member{UserID: actor.UserID, Name: actor.Name, Role: string(actor.Role)}
	count := 0
	for _, task := range tasks {
		if task.CreatorID == actor.UserID {
			continue
		}
		task.Items = itemsByTask[task.ID]
		judgement, err := s.judge.Judge(ctx, task, []domain.Member{member})
		if err != nil {
			return 0, err
		}
		if !judgement.Completed(actor.UserID) {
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
