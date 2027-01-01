package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	teamapp "jufe-algo/internal/team/app"
)

// GetTeamApplications implements GET /api/team-applications (MINE/REVIEW).
func (h *PrivateHandler) GetTeamApplications(ctx context.Context, request privateapi.GetTeamApplicationsRequestObject) (privateapi.GetTeamApplicationsResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := httpkit.DefaultLimits().ResolveOptionalDetail(request.Params.Limit, "limit 必须在 1..100 之间。")
	if err != nil {
		return nil, err
	}
	input := teamapp.ListApplicationsInput{Limit: limit}
	if request.Params.Scope != nil {
		input.Scope = string(*request.Params.Scope)
	}
	if request.Params.Status != nil {
		input.Status = string(*request.Params.Status)
	}
	if request.Params.Cursor != nil {
		input.Cursor = *request.Params.Cursor
	}
	page, err := h.service.ListApplications(ctx, principal, input)
	if err != nil {
		return nil, mapError(err)
	}
	items, err := mapApplications(page.Items)
	if err != nil {
		return nil, err
	}
	cursors := httpkit.PageCursors{Current: httpkit.StrOr(request.Params.Cursor)}
	if page.HasMore && page.NextCursor != "" {
		cursors.Next = page.NextCursor
	}
	links := httpkit.BuildLinks(applicationsBaseURL(request.Params), limit, cursors)
	out := privateapi.TeamApplicationsPage{
		Items: items, Self: links.Self, First: links.First,
		Prev: links.Prev, Next: links.Next, Last: links.Last,
	}
	return privateapi.GetTeamApplications200JSONResponse(out), nil
}

// PostTeamApplication implements POST /api/team-applications (201 + Location).
func (h *PrivateHandler) PostTeamApplication(ctx context.Context, request privateapi.PostTeamApplicationRequestObject) (privateapi.PostTeamApplicationResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	view, err := h.service.JoinApplication(ctx, actor, teamapp.JoinApplicationInput{
		TeamID: request.Body.TeamId.String(), Reason: httpkit.StrOr(request.Body.Reason),
	})
	if err != nil {
		return nil, mapError(err)
	}
	item, err := mapApplication(view)
	if err != nil {
		return nil, err
	}
	location := "/api/team-applications/" + view.Application.ID
	return privateapi.PostTeamApplication201JSONResponse{
		Body: item, Headers: privateapi.PostTeamApplication201ResponseHeaders{Location: &location},
	}, nil
}

// PatchTeamApplication implements PATCH /api/team-applications/{id}.
func (h *PrivateHandler) PatchTeamApplication(ctx context.Context, request privateapi.PatchTeamApplicationRequestObject) (privateapi.PatchTeamApplicationResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	decision, err := mapDecision(request.Body.Decision)
	if err != nil {
		return nil, err
	}
	view, err := h.service.ReviewApplication(ctx, actor, request.Id.String(), teamapp.ReviewInput{
		Decision: decision, Reason: httpkit.StrOr(request.Body.Reason),
	})
	if err != nil {
		return nil, mapError(err)
	}
	item, err := mapApplication(view)
	if err != nil {
		return nil, err
	}
	return privateapi.PatchTeamApplication200JSONResponse(item), nil
}

// DeleteTeamApplication implements DELETE /api/team-applications/{id} (204).
func (h *PrivateHandler) DeleteTeamApplication(ctx context.Context, request privateapi.DeleteTeamApplicationRequestObject) (privateapi.DeleteTeamApplicationResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.service.CancelApplication(ctx, actor, request.Id.String()); err != nil {
		return nil, mapError(err)
	}
	return privateapi.DeleteTeamApplication204Response{}, nil
}

// PostTeamApplicationViewed implements POST /api/team-applications/{id}/viewed.
func (h *PrivateHandler) PostTeamApplicationViewed(ctx context.Context, request privateapi.PostTeamApplicationViewedRequestObject) (privateapi.PostTeamApplicationViewedResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.service.MarkViewed(ctx, actor, request.Id.String())
	if err != nil {
		return nil, mapError(err)
	}
	item, err := mapApplication(view)
	if err != nil {
		return nil, err
	}
	return privateapi.PostTeamApplicationViewed200JSONResponse(item), nil
}

// GetTeamBadgeCounts implements GET /api/team-badge-counts (R-W4-11).
func (h *PrivateHandler) GetTeamBadgeCounts(ctx context.Context, _ privateapi.GetTeamBadgeCountsRequestObject) (privateapi.GetTeamBadgeCountsResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	badge, err := h.service.BadgeCounts(ctx, principal)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.GetTeamBadgeCounts200JSONResponse(mapBadge(badge)), nil
}
