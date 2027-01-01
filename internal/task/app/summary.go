package app

import (
	"context"
	"strings"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// TargetSummary returns class/team/user task-completion counts (《统计怎么算》 / B7).
func (s *Service) TargetSummary(ctx context.Context, actor authz.Principal, rawType, targetID string, query TargetSummaryQuery) (TargetSummaryPage, error) {
	targetType, err := normalizeTargetType(rawType)
	if err != nil {
		return TargetSummaryPage{}, err
	}
	statuses, err := normalizeStatuses(query.Status)
	if err != nil {
		return TargetSummaryPage{}, err
	}
	if (query.BeforeCreatedAt == nil) != (query.BeforeID == "") {
		return TargetSummaryPage{}, domain.Unprocessable("分页游标非法")
	}
	name, err := s.targetObjectName(ctx, targetType, targetID)
	if err != nil {
		return TargetSummaryPage{}, err
	}
	if err := s.authorizeTargetSummary(ctx, actor, targetType, targetID); err != nil {
		return TargetSummaryPage{}, err
	}
	limit := normalizeLimit(query.Limit)
	tasks, err := s.tasks.ListByTarget(ctx, TargetTaskQuery{
		TargetType: targetType, TargetID: targetID, Statuses: statuses,
		BeforeCreatedAt: query.BeforeCreatedAt, BeforeID: query.BeforeID, Limit: limit + 1,
	})
	if err != nil {
		return TargetSummaryPage{}, err
	}
	page := TargetSummaryPage{TargetName: name}
	hasMore := len(tasks) > limit
	if hasMore {
		tasks = tasks[:limit]
	}
	scope, err := s.newResolver().resolve(ctx, []domain.Target{{Type: targetType, TargetID: targetID}})
	if err != nil {
		return TargetSummaryPage{}, err
	}
	for _, task := range tasks {
		row, err := s.targetSummaryRow(ctx, task, scope.Members)
		if err != nil {
			return TargetSummaryPage{}, err
		}
		page.Rows = append(page.Rows, row)
	}
	page.HasMore = hasMore
	if hasMore {
		last := tasks[len(tasks)-1]
		page.NextBeforeCreatedAt = &last.CreatedAt
		page.NextBeforeID = last.ID
	}
	return page, nil
}

// targetSummaryRow builds one row; archived tasks read their snapshot.
func (s *Service) targetSummaryRow(ctx context.Context, task domain.Task, members []domain.Member) (TargetSummaryRow, error) {
	row := TargetSummaryRow{
		TaskID: task.ID, Title: task.Title, Status: task.Status,
		DueAt: task.DueAt, CreatedAt: task.CreatedAt,
	}
	if task.Status == domain.StatusArchived {
		snapshot, err := s.archivedSnapshot(ctx, task.ID)
		if err != nil {
			return TargetSummaryRow{}, err
		}
		row.ItemCount = len(snapshot.Items)
		row.TotalMembers = snapshot.MemberCount()
		row.DoneMembers = snapshot.CompletedCount()
		row.CompletionRate = percentFloat(row.DoneMembers, row.TotalMembers)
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
	row.CompletionRate = percentFloat(row.DoneMembers, row.TotalMembers)
	return row, nil
}

// authorizeTargetSummary: staff, or a member of the object (《任务》).
func (s *Service) authorizeTargetSummary(ctx context.Context, actor authz.Principal, targetType, targetID string) error {
	if isStaff(actor) {
		return nil
	}
	allowed, err := s.isTargetMember(ctx, actor.UserID, targetType, targetID)
	if err != nil {
		return err
	}
	if !allowed {
		return problem.ErrForbidden("无权查看该对象的任务汇总")
	}
	return nil
}

// isTargetMember reports whether the user belongs to the CLASS/TEAM/USER target.
func (s *Service) isTargetMember(ctx context.Context, userID, targetType, targetID string) (bool, error) {
	switch targetType {
	case domain.TargetTypeUser:
		return userID == targetID, nil
	case domain.TargetTypeClass:
		brief, ok, err := s.classes.GetClassBrief(ctx, targetID)
		if err != nil || !ok {
			return false, err
		}
		members, err := s.classes.ListClassMembers(ctx, brief.ID, brief.Type)
		if err != nil {
			return false, err
		}
		return containsString(members, userID), nil
	case domain.TargetTypeTeam:
		members, err := s.teams.ListTeamMembers(ctx, targetID)
		if err != nil {
			return false, err
		}
		return containsString(members, userID), nil
	default:
		return false, nil
	}
}

func normalizeTargetType(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case domain.TargetTypeClass:
		return domain.TargetTypeClass, nil
	case domain.TargetTypeTeam:
		return domain.TargetTypeTeam, nil
	case domain.TargetTypeUser:
		return domain.TargetTypeUser, nil
	default:
		// Path-parameter enum: a malformed value is a request-shape error -> 400
		// (R30-5). Body enums keep their 422 semantics elsewhere.
		return "", problem.ErrInvalid("targetType 仅支持 CLASS/TEAM/USER")
	}
}

// targetObjectName validates the target exists (archived class/disbanded team
// still counts as existing) and returns its display name.
func (s *Service) targetObjectName(ctx context.Context, targetType, targetID string) (string, error) {
	switch targetType {
	case domain.TargetTypeClass:
		brief, ok, err := s.classes.GetClassBrief(ctx, targetID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", domain.NotFound("班级不存在")
		}
		return brief.Name, nil
	case domain.TargetTypeTeam:
		brief, ok, err := s.teams.TeamBrief(ctx, targetID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", domain.NotFound("团队不存在")
		}
		return brief.Name, nil
	default:
		users, err := s.users.GetUsersByIDs(ctx, []string{targetID})
		if err != nil {
			return "", err
		}
		if len(users) == 0 {
			return "", domain.NotFound("用户不存在")
		}
		return users[0].Name, nil
	}
}
