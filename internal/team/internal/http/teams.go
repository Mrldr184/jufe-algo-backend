package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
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
