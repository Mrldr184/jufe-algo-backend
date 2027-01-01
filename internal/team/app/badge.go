package app

import (
	"context"

	"jufe-algo/internal/team/internal/domain"

	"jufe-algo/internal/platform/authz"
)

// BadgeCounts is the TEAM red dot (R-W4-11).
//
// Leader: PENDING applications of their team. Everyone else: own applications
// that are no longer PENDING and still unread (viewed_by_applicant=false).
func (s *Service) BadgeCounts(ctx context.Context, actor authz.Principal) (Badge, error) {
	member, found, err := s.members.GetByUser(ctx, actor.UserID)
	if err != nil {
		return Badge{}, err
	}
	if found && member.Role == domain.MemberRoleLeader {
		count, err := s.applications.CountPendingByLeader(ctx, actor.UserID)
		if err != nil {
			return Badge{}, err
		}
		return Badge{PendingApplications: count}, nil
	}
	count, err := s.applications.CountUnreadProcessedByUser(ctx, actor.UserID)
	if err != nil {
		return Badge{}, err
	}
	return Badge{ApplicationUpdates: count}, nil
}
