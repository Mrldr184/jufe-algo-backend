package app

import (
	"context"
	"time"

	"jufe-algo/internal/culture/internal/domain"
)

// ListHonors implements GET /api/culture/honors (awarded_on DESC, id DESC).
func (s *Service) ListHonors(ctx context.Context, pageSize int, beforeAwardedOn *time.Time, beforeID string) (HonorPage, error) {
	rows, err := s.honors.List(ctx, HonorFilter{
		BeforeAwardedOn: beforeAwardedOn, BeforeID: beforeID, PageSize: pageSize + 1,
	})
	if err != nil {
		return HonorPage{}, AsProblem(err)
	}
	hasMore := len(rows) > pageSize
	if hasMore {
		rows = rows[:pageSize]
	}
	views, err := s.honorViews(ctx, rows)
	if err != nil {
		return HonorPage{}, err
	}
	return HonorPage{Items: views, HasMore: hasMore}, nil
}

// GetHonor implements GET /api/culture/honors/{id}.
func (s *Service) GetHonor(ctx context.Context, honorID string) (HonorView, error) {
	honor, err := s.honors.Get(ctx, honorID)
	if err != nil {
		return HonorView{}, AsProblem(err)
	}
	return s.honorView(ctx, honor)
}

// honorView resolves one entry's member display rows.
func (s *Service) honorView(ctx context.Context, honor domain.Honor) (HonorView, error) {
	views, err := s.honorViews(ctx, []domain.Honor{honor})
	if err != nil {
		return HonorView{}, err
	}
	if len(views) == 0 {
		return HonorView{}, nil
	}
	return views[0], nil
}

// honorViews batch-resolves member display names through IAM (no N+1).
func (s *Service) honorViews(ctx context.Context, honors []domain.Honor) ([]HonorView, error) {
	ids := collectMemberIDs(honors)
	byID := make(map[string]UserSummary, len(ids))
	if len(ids) > 0 && s.iam != nil {
		summaries, err := s.iam.GetUsersByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, summary := range summaries {
			byID[summary.ID] = summary
		}
	}
	views := make([]HonorView, 0, len(honors))
	for _, honor := range honors {
		members := make([]domain.HonorMember, 0, len(honor.MemberUserIDs))
		for _, userID := range honor.MemberUserIDs {
			members = append(members, domain.HonorMember{UserID: userID, Name: displayName(byID[userID])})
		}
		views = append(views, HonorView{Honor: honor, Members: members})
	}
	return views, nil
}

// collectMemberIDs unions member ids across a page in first-seen order.
func collectMemberIDs(honors []domain.Honor) []string {
	seen := make(map[string]struct{})
	ids := make([]string, 0)
	for _, honor := range honors {
		for _, id := range honor.MemberUserIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}

// displayName returns nil for a deleted/unknown member (contract: name nullable).
func displayName(summary UserSummary) *string {
	name := summary.Name
	if name == "" {
		name = summary.Username
	}
	if name == "" {
		return nil
	}
	return &name
}
