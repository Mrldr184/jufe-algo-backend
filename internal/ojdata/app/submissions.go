package app

// Submission read use cases (《权限与可见性》: 本人或 staff 可查; 力扣无明细).

import (
	"context"
	"strings"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// SubmissionService serves GET /api/submissions and GET /api/submissions/{id}.
type SubmissionService struct {
	repo ReadRepo
}

// NewSubmissionService builds the submission read use case.
func NewSubmissionService(repo ReadRepo) *SubmissionService {
	return &SubmissionService{repo: repo}
}

// List returns one keyset page (hasMore from a limit+1 fetch) plus the
// capability declaration.
//
// LeetCode never has history: the platform is always declared excluded so the
// client renders "no history" instead of a misleading empty success.
func (s *SubmissionService) List(ctx context.Context, principal Principal, query SubmissionQuery) ([]Submission, bool, domain.Availability, error) {
	if err := requireSelfOrStaff(principal, query.UserID); err != nil {
		return nil, false, domain.Availability{}, err
	}
	if query.Limit < 1 || query.Limit > 100 {
		return nil, false, domain.Availability{}, problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	limit := query.Limit
	query.Limit = limit + 1
	items, err := s.repo.ListSubmissions(ctx, query)
	if err != nil {
		return nil, false, domain.Availability{}, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	availability := domain.Availability{
		SubmitHistoryAvailable: true,
		ACDetailAvailable:      true,
		ExcludedPlatforms:      domain.ExcludedHistoryPlatforms(),
	}
	if ojcatalog.IsAggregateOnly(strings.ToUpper(strings.TrimSpace(query.Platform))) {
		availability.SubmitHistoryAvailable = false
	}
	return items, hasMore, availability, nil
}

// Get returns one submission; unauthorized and missing both yield 404.
func (s *SubmissionService) Get(ctx context.Context, principal Principal, submissionID string) (Submission, error) {
	submission, err := s.repo.GetSubmission(ctx, submissionID)
	if err != nil {
		return Submission{}, domain.ErrSubmissionNotFound
	}
	if err := requireSelfOrStaff(principal, submission.UserID); err != nil {
		return Submission{}, domain.ErrSubmissionNotFound
	}
	return submission, nil
}

// requireSelfOrStaff enforces 《权限与可见性》 users.read scope.
func requireSelfOrStaff(principal Principal, targetUserID string) error {
	if principal.UserID == "" {
		return domain.ErrForbiddenView
	}
	if principal.UserID == targetUserID {
		return nil
	}
	switch strings.ToUpper(principal.Role) {
	case string(authz.RoleAssistant), string(authz.RoleAdmin), string(authz.RoleTeacher):
		return nil
	}
	return domain.ErrForbiddenView
}
