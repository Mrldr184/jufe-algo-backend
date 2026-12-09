package app

import (
	"context"
	"strings"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/team/internal/domain"
)

// ReviewInput is the reviewer decision payload (APPROVED / REJECTED).
type ReviewInput struct {
	Decision string
	Reason   string
}

// JoinApplication creates a PENDING application (no invitation, no waitlist).
func (s *Service) JoinApplication(ctx context.Context, actor Actor, in JoinApplicationInput) (ApplicationView, error) {
	if err := authz.Authorize(actor.Principal, authz.TeamCreateApply, authz.Attrs{}); err != nil {
		return ApplicationView{}, err
	}
	reason, err := domain.ValidateApplicationReason(in.Reason)
	if err != nil {
		return ApplicationView{}, err
	}
	id, err := s.ids.NewID()
	if err != nil {
		return ApplicationView{}, err
	}
	var out domain.Application
	var teamName string
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		team, err := s.teams.Lock(txCtx, in.TeamID)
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
			return domain.FailedPrecondition("已在其他团队中，一人只能加入一个团队。")
		}
		count, err := s.members.Count(txCtx, team.ID)
		if err != nil {
			return err
		}
		if err := domain.CheckCapacity(count); err != nil {
			return err
		}
		teamName = team.Name
		out, err = s.applications.Create(txCtx, domain.Application{
			ID: id, TeamID: team.ID, UserID: actor.Principal.UserID,
			Status: domain.ApplicationPending, Reason: reason,
		})
		return err
	})
	if err != nil {
		return ApplicationView{}, err
	}
	return s.applicationView(ctx, out, teamName)
}

// ReviewApplication approves/rejects one PENDING application. The teams row is
// locked before counting members so concurrent approvals cannot exceed capacity.
func (s *Service) ReviewApplication(ctx context.Context, actor Actor, applicationID string, in ReviewInput) (ApplicationView, error) {
	decision, err := domain.ValidateDecision(in.Decision)
	if err != nil {
		return ApplicationView{}, err
	}
	if _, err := domain.ValidateApplicationReason(in.Reason); err != nil {
		return ApplicationView{}, err
	}
	current, err := s.applications.Get(ctx, applicationID)
	if err != nil {
		return ApplicationView{}, err
	}
	var out domain.Application
	var teamName string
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
		teamName = team.Name
		// The reviewer note was validated but is deliberately not persisted:
		// overwriting the applicant's reason is forbidden by the W4 ruling.
		out, err = s.applications.Decide(txCtx, ApplicationDecision{
			ID: application.ID, Status: decision,
			ReviewerID: actor.Principal.UserID, At: s.clock.Now(),
		})
		return err
	})
	if err != nil {
		return ApplicationView{}, err
	}
	// One audit row per decided application (08 §2.12 review is a management
	// write): ids + decision enum only, never the applicant's reason text.
	s.auditWrite(ctx, actor, "team.application.review", "team_application", applicationID,
		map[string]any{"applicationId": applicationID, "decision": decision})
	return s.applicationView(ctx, out, teamName)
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

// MarkViewed clears the applicant's unread flag and returns the updated row.
func (s *Service) MarkViewed(ctx context.Context, actor Actor, applicationID string) (ApplicationView, error) {
	current, err := s.applications.Get(ctx, applicationID)
	if err != nil {
		return ApplicationView{}, err
	}
	if current.UserID != actor.Principal.UserID {
		return ApplicationView{}, problem.ErrForbidden("只能操作自己的申请。")
	}
	updated, err := s.applications.MarkViewed(ctx, current.ID, actor.Principal.UserID)
	if err != nil {
		return ApplicationView{}, err
	}
	teamName := ""
	if team, teamErr := s.teams.Get(ctx, updated.TeamID); teamErr == nil {
		teamName = team.Name
	}
	return s.applicationView(ctx, updated, teamName)
}

// ListApplications returns one keyset page for scope MINE (default) or REVIEW.
func (s *Service) ListApplications(ctx context.Context, actor Actor, in ListApplicationsInput) (ApplicationPage, error) {
	scope, err := applicationScope(in.Scope)
	if err != nil {
		return ApplicationPage{}, err
	}
	rawStatus := strings.TrimSpace(in.Status)
	status, err := applicationStatusFilter(rawStatus)
	if err != nil {
		return ApplicationPage{}, err
	}
	// F-1 ruling: REVIEW means "待我审批", so an omitted status defaults to
	// PENDING; an explicit value filters, and ALL returns the history.
	if scope == "REVIEW" && rawStatus == "" {
		status = domain.ApplicationPending
	}
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return ApplicationPage{}, err
	}
	cursorAt, cursorID, err := decodeCursor(strings.TrimSpace(in.Cursor))
	if err != nil {
		return ApplicationPage{}, err
	}
	filter := ApplicationFilter{
		Status: status, CursorCreatedAt: cursorAt, CursorID: cursorID, Limit: limit + 1,
	}
	applications, err := s.listScopedApplications(ctx, actor, scope, filter)
	if err != nil {
		return ApplicationPage{}, err
	}
	page := ApplicationPage{}
	if len(applications) > limit {
		page.HasMore = true
		applications = applications[:limit]
	}
	views, err := s.decorateApplications(ctx, applications)
	if err != nil {
		return ApplicationPage{}, err
	}
	page.Items = views
	if page.HasMore && len(applications) > 0 {
		last := applications[len(applications)-1]
		page.NextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	return page, nil
}

// listScopedApplications enforces scope access and runs the narrowed query.
func (s *Service) listScopedApplications(ctx context.Context, actor Actor, scope string, filter ApplicationFilter) ([]domain.Application, error) {
	if scope == "MINE" {
		filter.UserID = actor.Principal.UserID
		return s.applications.ListByUser(ctx, filter)
	}
	switch actor.Principal.Role {
	case authz.RoleTeacher:
		return nil, problem.ErrForbidden("教师只读，不能审批团队申请。")
	case authz.RoleAdmin:
		return s.applications.ListAll(ctx, filter)
	default:
		member, found, err := s.members.GetByUser(ctx, actor.Principal.UserID)
		if err != nil {
			return nil, err
		}
		if !found || member.Role != domain.MemberRoleLeader {
			return nil, problem.ErrForbidden("只有组长可以查看本队的入队申请。")
		}
		filter.TeamID = member.TeamID
		return s.applications.ListByTeam(ctx, filter)
	}
}

// applicationStatusFilter accepts the contract status enum plus ALL (no filter).
func applicationStatusFilter(raw string) (string, error) {
	if strings.EqualFold(raw, "ALL") {
		return "", nil
	}
	return domain.ValidateApplicationStatusFilter(raw)
}

// applicationScope normalises the contract scope enum ("" means MINE).
func applicationScope(raw string) (string, error) {
	switch raw {
	case "", "MINE":
		return "MINE", nil
	case "REVIEW":
		return "REVIEW", nil
	default:
		return "", domain.InvalidArgument("scope 必须是 MINE 或 REVIEW。")
	}
}

// applicationView joins one application row with the applicant and team name.
func (s *Service) applicationView(ctx context.Context, application domain.Application, teamName string) (ApplicationView, error) {
	users, err := s.summariesFor(ctx, []string{application.UserID})
	if err != nil {
		return ApplicationView{}, err
	}
	applicant := users[application.UserID]
	if applicant.ID == "" {
		applicant = UserSummary{ID: application.UserID}
	}
	return ApplicationView{Application: application, Applicant: applicant, TeamName: teamName}, nil
}

// decorateApplications batches IAM summaries and team names for list rows.
func (s *Service) decorateApplications(ctx context.Context, applications []domain.Application) ([]ApplicationView, error) {
	userIDs := make([]string, 0, len(applications))
	teamIDs := make([]string, 0, len(applications))
	for _, application := range applications {
		userIDs = append(userIDs, application.UserID)
		teamIDs = append(teamIDs, application.TeamID)
	}
	users, err := s.summariesFor(ctx, userIDs)
	if err != nil {
		return nil, err
	}
	teamNames := make(map[string]string, len(teamIDs))
	if len(teamIDs) > 0 {
		teams, err := s.teams.ListByIDs(ctx, teamIDs)
		if err != nil {
			return nil, err
		}
		for _, team := range teams {
			teamNames[team.ID] = team.Name
		}
	}
	views := make([]ApplicationView, 0, len(applications))
	for _, application := range applications {
		applicant := users[application.UserID]
		if applicant.ID == "" {
			applicant = UserSummary{ID: application.UserID}
		}
		views = append(views, ApplicationView{
			Application: application, Applicant: applicant, TeamName: teamNames[application.TeamID],
		})
	}
	return views, nil
}
