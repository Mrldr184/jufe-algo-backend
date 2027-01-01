package http

import (
	"net/url"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
	"jufe-algo/internal/team/internal/domain"
)

// mapError translates TEAM domain errors into problem+json errors exactly once
// (app.AsProblem); *problem.Error values pass through untouched.
func mapError(err error) error { return teamapp.AsProblem(err) }

// viewOfDetail reuses the list projection for a detail response.
func viewOfDetail(detail teamapp.TeamDetail) teamapp.TeamView {
	return teamapp.TeamView{
		Team: detail.Team, Leader: detail.Leader,
		MemberCount: detail.MemberCount, MyRole: detail.MyRole,
	}
}

// mapTeam renders the contract Team projection.
func mapTeam(view teamapp.TeamView) (privateapi.Team, error) {
	id, err := uuid.Parse(view.Team.ID)
	if err != nil {
		return privateapi.Team{}, problem.ErrInternal("团队 ID 非法。")
	}
	leaderID, err := uuid.Parse(view.Leader.ID)
	if err != nil {
		return privateapi.Team{}, problem.ErrInternal("组长 ID 非法。")
	}
	updatedAt := view.Team.UpdatedAt
	out := privateapi.Team{
		Id:           openapi_types.UUID(id),
		Name:         view.Team.Name,
		Intro:        view.Team.Intro,
		Announcement: view.Team.Announcement,
		Leader: privateapi.TeamLeaderRef{
			Id: openapi_types.UUID(leaderID), Name: view.Leader.Name,
		},
		MemberCount: view.MemberCount,
		Status:      privateapi.TeamStatus(view.Team.Status),
		CreatedAt:   view.Team.CreatedAt,
		UpdatedAt:   &updatedAt,
	}
	if view.MyRole != "" {
		role := privateapi.TeamMyRole(view.MyRole)
		out.MyRole = &role
	}
	return out, nil
}

// mapMembers renders the contract member list.
func mapMembers(members []teamapp.MemberView) ([]privateapi.TeamMember, error) {
	items := make([]privateapi.TeamMember, 0, len(members))
	for _, member := range members {
		userID, err := uuid.Parse(member.User.ID)
		if err != nil {
			return nil, problem.ErrInternal("成员 ID 非法。")
		}
		items = append(items, privateapi.TeamMember{
			UserId:   openapi_types.UUID(userID),
			Username: member.User.Username,
			Name:     member.User.Name,
			Role:     privateapi.TeamRole(member.Role),
			JoinedAt: member.JoinedAt,
		})
	}
	return items, nil
}

// mapApplication renders one contract TeamApplication.
func mapApplication(view teamapp.ApplicationView) (privateapi.TeamApplication, error) {
	id, err := uuid.Parse(view.Application.ID)
	if err != nil {
		return privateapi.TeamApplication{}, problem.ErrInternal("申请 ID 非法。")
	}
	teamID, err := uuid.Parse(view.Application.TeamID)
	if err != nil {
		return privateapi.TeamApplication{}, problem.ErrInternal("团队 ID 非法。")
	}
	userID, err := uuid.Parse(view.Applicant.ID)
	if err != nil {
		return privateapi.TeamApplication{}, problem.ErrInternal("申请人 ID 非法。")
	}
	out := privateapi.TeamApplication{
		Id:       openapi_types.UUID(id),
		TeamId:   openapi_types.UUID(teamID),
		TeamName: view.TeamName,
		User: privateapi.TeamApplicationUser{
			Id: openapi_types.UUID(userID), Username: view.Applicant.Username, Name: view.Applicant.Name,
		},
		Status:            privateapi.TeamApplicationStatus(view.Application.Status),
		ReviewedAt:        view.Application.ReviewedAt,
		ViewedByApplicant: view.Application.ViewedByApplicant,
		CreatedAt:         view.Application.CreatedAt,
	}
	if view.Application.Reason != "" {
		reason := view.Application.Reason
		out.Reason = &reason
	}
	if view.Application.ReviewerID != "" {
		reviewerID, parseErr := uuid.Parse(view.Application.ReviewerID)
		if parseErr != nil {
			return privateapi.TeamApplication{}, problem.ErrInternal("审批人 ID 非法。")
		}
		reviewer := openapi_types.UUID(reviewerID)
		out.ReviewerId = &reviewer
	}
	return out, nil
}

// mapApplications renders a page of applications.
func mapApplications(views []teamapp.ApplicationView) ([]privateapi.TeamApplication, error) {
	items := make([]privateapi.TeamApplication, 0, len(views))
	for _, view := range views {
		item, err := mapApplication(view)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// mapDecision turns the contract's APPROVE/REJECT into the domain states.
func mapDecision(decision privateapi.TeamApplicationDecision) (string, error) {
	switch decision {
	case privateapi.TeamApplicationDecisionAPPROVE:
		return domain.ApplicationApproved, nil
	case privateapi.TeamApplicationDecisionREJECT:
		return domain.ApplicationRejected, nil
	default:
		return "", problem.ErrInvalid("decision 必须是 APPROVE 或 REJECT。")
	}
}

// mapBadge renders the two contract red-dot counters.
func mapBadge(badge teamapp.Badge) privateapi.TeamBadgeCounts {
	return privateapi.TeamBadgeCounts{
		PendingApplications: badge.PendingApplications,
		ApplicationUpdates:  badge.ApplicationUpdates,
	}
}

// teamsBaseURL keeps the list filters on page links; httpkit.BuildLinks owns
// limit and cursor.
func teamsBaseURL(params privateapi.GetTeamsParams) *url.URL {
	values := url.Values{}
	if params.Keyword != nil && *params.Keyword != "" {
		values.Set("keyword", *params.Keyword)
	}
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	return &url.URL{Path: "/api/teams", RawQuery: values.Encode()}
}

// applicationsBaseURL keeps scope/status on page links; httpkit.BuildLinks owns
// limit and cursor.
func applicationsBaseURL(params privateapi.GetTeamApplicationsParams) *url.URL {
	values := url.Values{}
	scope := "MINE"
	if params.Scope != nil {
		scope = string(*params.Scope)
	}
	values.Set("scope", scope)
	if params.Status != nil {
		values.Set("status", string(*params.Status))
	}
	return &url.URL{Path: "/api/team-applications", RawQuery: values.Encode()}
}
