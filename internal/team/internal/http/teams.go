// Package http adapts TEAM use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): resolve principal -> decode -> use
// case -> generated response type. No SQL, no business rules; domain errors are
// translated once by mapError and rendered by the composition root's encoder.
package http

import (
	"context"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
	teamapp "jufe-algo/internal/team/app"
)

// GetTeams implements GET /api/teams (keyset, keyword/status filters).
func (h *PrivateHandler) GetTeams(ctx context.Context, request privateapi.GetTeamsRequestObject) (privateapi.GetTeamsResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100 之间。")
	if err != nil {
		return nil, err
	}
	input := teamapp.ListTeamsInput{Limit: limit}
	if request.Params.Keyword != nil {
		input.Keyword = *request.Params.Keyword
	}
	if request.Params.Status != nil {
		input.Status = string(*request.Params.Status)
	}
	if request.Params.Cursor != nil {
		input.Cursor = *request.Params.Cursor
	}
	page, err := h.service.ListTeams(ctx, principal, input)
	if err != nil {
		return nil, mapError(err)
	}
	items := make([]privateapi.Team, 0, len(page.Items))
	for _, view := range page.Items {
		item, mapErr := mapTeam(view)
		if mapErr != nil {
			return nil, mapErr
		}
		items = append(items, item)
	}
	cursors := httpkit.PageCursors{Current: httpkit.StrOr(request.Params.Cursor)}
	if page.HasMore && page.NextCursor != "" {
		cursors.Next = page.NextCursor
	}
	// Forward-only keyset: prev stays null; last is the empty string (unknown).
	links := httpkit.BuildLinks(teamsBaseURL(request.Params), limit, cursors)
	out := privateapi.TeamsPage{
		Items: items, Self: links.Self, First: links.First,
		Prev: links.Prev, Next: links.Next, Last: links.Last,
	}
	return privateapi.GetTeams200JSONResponse(out), nil
}

// PostTeam implements POST /api/teams (201 + Location).
func (h *PrivateHandler) PostTeam(ctx context.Context, request privateapi.PostTeamRequestObject) (privateapi.PostTeamResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	created, err := h.service.CreateTeam(ctx, actor, teamapp.CreateTeamInput{
		Name: request.Body.Name, Intro: httpkit.StrOr(request.Body.Intro),
	})
	if err != nil {
		return nil, mapError(err)
	}
	view, err := h.teamView(ctx, actor, created.ID)
	if err != nil {
		return nil, err
	}
	location := "/api/teams/" + created.ID
	return privateapi.PostTeam201JSONResponse{
		Body: view, Headers: privateapi.PostTeam201ResponseHeaders{Location: &location},
	}, nil
}

// GetTeam implements GET /api/teams/{id}.
func (h *PrivateHandler) GetTeam(ctx context.Context, request privateapi.GetTeamRequestObject) (privateapi.GetTeamResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.teamView(ctx, principal, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.GetTeam200JSONResponse(view), nil
}

// PatchTeam implements PATCH /api/teams/{id} (leader/admin).
func (h *PrivateHandler) PatchTeam(ctx context.Context, request privateapi.PatchTeamRequestObject) (privateapi.PatchTeamResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	if _, err := h.service.UpdateTeam(ctx, actor, request.Id.String(), teamapp.UpdateTeamInput{
		Name: request.Body.Name, Intro: request.Body.Intro, Announcement: request.Body.Announcement,
	}); err != nil {
		return nil, mapError(err)
	}
	view, err := h.teamView(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.PatchTeam200JSONResponse(view), nil
}

// PostTeamDisband implements POST /api/teams/{id}/disband (confirm_name).
func (h *PrivateHandler) PostTeamDisband(ctx context.Context, request privateapi.PostTeamDisbandRequestObject) (privateapi.PostTeamDisbandResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	if _, err := h.service.Disband(ctx, actor, request.Id.String(), request.Body.ConfirmName); err != nil {
		return nil, mapError(err)
	}
	view, err := h.teamView(ctx, actor, request.Id.String())
	if err != nil {
		return nil, err
	}
	return privateapi.PostTeamDisband200JSONResponse(view), nil
}

// GetTeamMembers implements GET /api/teams/{id}/members.
func (h *PrivateHandler) GetTeamMembers(ctx context.Context, request privateapi.GetTeamMembersRequestObject) (privateapi.GetTeamMembersResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	detail, err := h.service.GetTeam(ctx, principal, request.Id.String())
	if err != nil {
		return nil, mapError(err)
	}
	items, err := mapMembers(detail.Members)
	if err != nil {
		return nil, err
	}
	return privateapi.GetTeamMembers200JSONResponse(privateapi.TeamMemberList{Items: items}), nil
}

// DeleteTeamMember implements DELETE /api/teams/{id}/members/{userId}.
func (h *PrivateHandler) DeleteTeamMember(ctx context.Context, request privateapi.DeleteTeamMemberRequestObject) (privateapi.DeleteTeamMemberResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.KickMember(ctx, actor, request.Id.String(), request.UserId.String()); err != nil {
		return nil, mapError(err)
	}
	return privateapi.DeleteTeamMember204Response{}, nil
}

// PostTeamLeave implements POST /api/teams/{id}/leave.
func (h *PrivateHandler) PostTeamLeave(ctx context.Context, request privateapi.PostTeamLeaveRequestObject) (privateapi.PostTeamLeaveResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.Leave(ctx, actor, request.Id.String()); err != nil {
		return nil, mapError(err)
	}
	return privateapi.PostTeamLeave204Response{}, nil
}

// PostTeamOwnershipTransfer implements POST /api/team-ownership-transfers.
func (h *PrivateHandler) PostTeamOwnershipTransfer(ctx context.Context, request privateapi.PostTeamOwnershipTransferRequestObject) (privateapi.PostTeamOwnershipTransferResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	teamID := request.Body.TeamId.String()
	if _, err := h.service.TransferOwnership(ctx, actor, teamID, request.Body.ToUserId.String()); err != nil {
		return nil, mapError(err)
	}
	view, err := h.teamView(ctx, actor, teamID)
	if err != nil {
		return nil, err
	}
	return privateapi.PostTeamOwnershipTransfer200JSONResponse(view), nil
}

// teamView loads and maps one team projection.
func (h *PrivateHandler) teamView(ctx context.Context, actor authz.Principal, teamID string) (privateapi.Team, error) {
	detail, err := h.service.GetTeam(ctx, actor, teamID)
	if err != nil {
		return privateapi.Team{}, mapError(err)
	}
	return mapTeam(viewOfDetail(detail))
}

// GetUserTeam implements GET /api/users/{id}/team (《团队》).
//
// Any signed-in caller may read it (team names are public). A missing or
// soft-deleted target is 404; a user without a team is 200 with team=null.
func (h *PrivateHandler) GetUserTeam(ctx context.Context, request privateapi.GetUserTeamRequestObject) (privateapi.GetUserTeamResponseObject, error) {
	if _, err := authz.FromContext(ctx); err != nil {
		return nil, err
	}
	view, found, err := h.service.GetUserTeam(ctx, request.Id.String())
	if err != nil {
		return nil, mapError(err)
	}
	out := privateapi.UserTeamResponse{}
	if found {
		team, mapErr := mapUserTeam(view)
		if mapErr != nil {
			return nil, mapErr
		}
		out.Team = &team
	}
	return privateapi.GetUserTeam200JSONResponse(out), nil
}

// mapUserTeam renders the contract user→team projection (no student id/email).
func mapUserTeam(view teamapp.UserTeamView) (privateapi.UserTeam, error) {
	id, err := uuid.Parse(view.ID)
	if err != nil {
		return privateapi.UserTeam{}, problem.ErrInternal("团队 ID 非法。")
	}
	return privateapi.UserTeam{
		Id:       openapi_types.UUID(id),
		Name:     view.Name,
		Role:     privateapi.TeamRole(view.Role),
		JoinedAt: view.JoinedAt,
	}, nil
}

// PrivateHandler implements the 16 TEAM operations of the private contract.
type PrivateHandler struct {
	service *teamapp.Service
}

// NewPrivateHandler wires the TEAM private handler; the caller of each request
// is read from the request context (authz.FromContext).
func NewPrivateHandler(service *teamapp.Service) *PrivateHandler {
	return &PrivateHandler{service: service}
}

// privateTeamOperations is the TEAM slice of privateapi.StrictServerInterface.
// The assertion makes a contract/generated-signature drift a compile error here
// instead of a broken composition root later.
type privateTeamOperations interface {
	GetTeams(context.Context, privateapi.GetTeamsRequestObject) (privateapi.GetTeamsResponseObject, error)
	PostTeam(context.Context, privateapi.PostTeamRequestObject) (privateapi.PostTeamResponseObject, error)
	GetTeam(context.Context, privateapi.GetTeamRequestObject) (privateapi.GetTeamResponseObject, error)
	PatchTeam(context.Context, privateapi.PatchTeamRequestObject) (privateapi.PatchTeamResponseObject, error)
	PostTeamDisband(context.Context, privateapi.PostTeamDisbandRequestObject) (privateapi.PostTeamDisbandResponseObject, error)
	GetTeamMembers(context.Context, privateapi.GetTeamMembersRequestObject) (privateapi.GetTeamMembersResponseObject, error)
	DeleteTeamMember(context.Context, privateapi.DeleteTeamMemberRequestObject) (privateapi.DeleteTeamMemberResponseObject, error)
	PostTeamLeave(context.Context, privateapi.PostTeamLeaveRequestObject) (privateapi.PostTeamLeaveResponseObject, error)
	PostTeamOwnershipTransfer(context.Context, privateapi.PostTeamOwnershipTransferRequestObject) (privateapi.PostTeamOwnershipTransferResponseObject, error)
	GetTeamApplications(context.Context, privateapi.GetTeamApplicationsRequestObject) (privateapi.GetTeamApplicationsResponseObject, error)
	PostTeamApplication(context.Context, privateapi.PostTeamApplicationRequestObject) (privateapi.PostTeamApplicationResponseObject, error)
	PatchTeamApplication(context.Context, privateapi.PatchTeamApplicationRequestObject) (privateapi.PatchTeamApplicationResponseObject, error)
	DeleteTeamApplication(context.Context, privateapi.DeleteTeamApplicationRequestObject) (privateapi.DeleteTeamApplicationResponseObject, error)
	PostTeamApplicationViewed(context.Context, privateapi.PostTeamApplicationViewedRequestObject) (privateapi.PostTeamApplicationViewedResponseObject, error)
	GetTeamBadgeCounts(context.Context, privateapi.GetTeamBadgeCountsRequestObject) (privateapi.GetTeamBadgeCountsResponseObject, error)
	GetUserTeam(context.Context, privateapi.GetUserTeamRequestObject) (privateapi.GetUserTeamResponseObject, error)
}

// Compile-time contract assertion (kept after the interface to keep the file readable).
var _ privateTeamOperations = (*PrivateHandler)(nil)
