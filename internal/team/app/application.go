package app

import (
	"context"
	"strings"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team/internal/domain"
)

// ReviewInput is the reviewer decision payload.
type ReviewInput struct {
	Decision string
	Reason   string
}

// JoinApplication creates a PENDING application (no invitation, no waitlist).
func (s *Service) JoinApplication(ctx context.Context, actor Actor, teamID string) (domain.Application, error) {
	if err := authz.Authorize(actor.Principal, authz.TeamCreateApply, authz.Attrs{}); err != nil {
		return domain.Application{}, err
	}
	id, err := s.ids.NewID()
	if err != nil {
		return domain.Application{}, err
	}
	var out domain.Application
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, teamID)
		if err != nil {
			return err
		}
		if err := domain.CheckTeamActive(team); err != nil {
			return err
		}
		member, found, err := s.members.GetByUser(txCtx, actor.Principal.UserID)
		if err != nil {
			return err
		}
		if found {
			if member.TeamID == team.ID {
				return domain.FailedPrecondition("已是该团队成员。")
			}
			return domain.AlreadyExists("已在其他团队中，一人只能加入一个团队。")
		}
		out, err = s.applications.Create(txCtx, domain.Application{
			ID: id, TeamID: team.ID, UserID: actor.Principal.UserID, Status: domain.ApplicationPending,
		})
		return err
	})
	if err != nil {
		return domain.Application{}, err
	}
	return out, nil
}

// ReviewApplication approves/rejects one PENDING application. The teams row is
// locked before counting members so concurrent approvals cannot exceed capacity.
func (s *Service) ReviewApplication(ctx context.Context, actor Actor, applicationID string, in ReviewInput) (domain.Application, error) {
	decision, err := domain.ValidateDecision(in.Decision)
	if err != nil {
		return domain.Application{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if err := domain.CheckDecisionReason(decision, reason); err != nil {
		return domain.Application{}, err
	}
	current, err := s.applications.Get(ctx, applicationID)
	if err != nil {
		return domain.Application{}, err
	}
	var out domain.Application
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, current.TeamID)
		if err != nil {
			return err
		}
		if err := authz.Authorize(actor.Principal, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
			return err
		}
		if err := domain.CheckTeamActive(team); err != nil {
			return err
		}
		application, err := s.applications.Get(txCtx, applicationID)
		if err != nil {
			return err
		}
		if err := domain.CheckPending(application); err != nil {
			return err
		}
		if err := s.materializeApproval(txCtx, team.ID, application, decision); err != nil {
			return err
		}
		out, err = s.applications.Decide(txCtx, ApplicationDecision{
			ID: application.ID, Status: decision, Reason: reason,
			ReviewerID: actor.Principal.UserID, At: s.clock.Now(),
		})
		return err
	})
	if err != nil {
		return domain.Application{}, err
	}
	return out, nil
}

// materializeApproval adds the member and cancels their other pending requests.
func (s *Service) materializeApproval(ctx context.Context, teamID string, application domain.Application, decision string) error {
	if decision != domain.ApplicationApproved {
		return nil
	}
	count, err := s.members.Count(ctx, teamID)
	if err != nil {
		return err
	}
	if err := domain.CheckCapacity(count); err != nil {
		return err
	}
	if err := s.members.Insert(ctx, teamID, application.UserID, domain.MemberRoleMember); err != nil {
		return err
	}
	_, err = s.applications.CancelOthers(ctx, application.UserID, teamID, s.clock.Now())
	return err
}

// CancelApplication lets the applicant withdraw their own PENDING request.
func (s *Service) CancelApplication(ctx context.Context, actor Actor, applicationID string) (domain.Application, error) {
	current, err := s.applications.Get(ctx, applicationID)
	if err != nil {
		return domain.Application{}, err
	}
	if current.UserID != actor.Principal.UserID {
		return domain.Application{}, problem.ErrForbidden("只能操作自己的申请。")
	}
	if err := domain.CheckPending(current); err != nil {
		return domain.Application{}, err
	}
	return s.applications.Cancel(ctx, current.ID, actor.Principal.UserID, s.clock.Now())
}

// MarkViewed clears the applicant's unread flag (R-W4-11).
func (s *Service) MarkViewed(ctx context.Context, actor Actor, applicationID string) (domain.Application, error) {
	current, err := s.applications.Get(ctx, applicationID)
	if err != nil {
		return domain.Application{}, err
	}
	if current.UserID != actor.Principal.UserID {
		return domain.Application{}, problem.ErrForbidden("只能操作自己的申请。")
	}
	return s.applications.MarkViewed(ctx, current.ID, actor.Principal.UserID)
}

// ListApplications returns a team's review queue (leader/admin) or the
// caller's own applications when TeamID is empty.
func (s *Service) ListApplications(ctx context.Context, actor Actor, in ListApplicationsInput) ([]ApplicationView, error) {
	status, err := domain.ValidateApplicationStatusFilter(in.Status)
	if err != nil {
		return nil, err
	}
	var applications []domain.Application
	if in.TeamID == "" {
		applications, err = s.applications.ListByUser(ctx, actor.Principal.UserID, status)
	} else {
		team, teamErr := s.teams.Get(ctx, in.TeamID)
		if teamErr != nil {
			return nil, teamErr
		}
		if err := authz.Authorize(actor.Principal, authz.TeamReview, authz.Attrs{LeaderID: team.LeaderID}); err != nil {
			return nil, err
		}
		applications, err = s.applications.ListByTeam(ctx, team.ID, status)
	}
	if err != nil {
		return nil, err
	}
	return s.decorateApplications(ctx, applications)
}

// decorateApplications batches IAM summaries for list rows.
func (s *Service) decorateApplications(ctx context.Context, applications []domain.Application) ([]ApplicationView, error) {
	ids := make([]string, 0, len(applications))
	for _, application := range applications {
		ids = append(ids, application.UserID)
	}
	users, err := s.summariesFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	views := make([]ApplicationView, 0, len(applications))
	for _, application := range applications {
		user, ok := users[application.UserID]
		if !ok {
			user = UserSummary{ID: application.UserID}
		}
		views = append(views, ApplicationView{Application: application, Applicant: user})
	}
	return views, nil
}
