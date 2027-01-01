package http

import (
	"context"
	"net/url"

	privateapi "jufe-algo/api/gen/go/private"
	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// GetBulletins implements GET /api/bulletins (pinned-first keyset page).
func (h *PrivateHandler) GetBulletins(ctx context.Context, request privateapi.GetBulletinsRequestObject) (privateapi.GetBulletinsResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := contentapp.ValidateActor(principal); err != nil {
		return nil, err
	}
	limit, err := h.limit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	before, err := h.bulletinBefore(request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	page, err := h.service.ListBulletins(ctx, before, limit)
	if err != nil {
		return nil, mapError(err)
	}
	next, err := h.nextBulletinCursor(page.Next)
	if err != nil {
		return nil, err
	}
	links := h.links("/api/bulletins", url.Values{}, limit, httpkit.StrOr(request.Params.Cursor), next)
	items := make([]privateapi.BulletinListItem, 0, len(page.Items))
	for _, bulletin := range page.Items {
		items = append(items, toAPIBulletinListItem(bulletin))
	}
	return privateapi.GetBulletins200JSONResponse(privateapi.BulletinsPage{
		Items: items, Self: links.Self, First: links.First, Last: links.Last,
		Next: links.Next, Prev: links.Prev,
	}), nil
}

// PostBulletin implements POST /api/bulletins (staff only; 201 + Location).
func (h *PrivateHandler) PostBulletin(ctx context.Context, request privateapi.PostBulletinRequestObject) (privateapi.PostBulletinResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	isPinned := request.Body.IsPinned != nil && *request.Body.IsPinned
	bulletin, err := h.service.CreateBulletin(ctx, actor, contentapp.CreateBulletinInput{
		Title: request.Body.Title, ContentMD: request.Body.ContentMd, IsPinned: isPinned,
	})
	if err != nil {
		return nil, mapError(err)
	}
	location := "/api/bulletins/" + bulletin.ID.String()
	return privateapi.PostBulletin201JSONResponse{
		Body:    toAPIBulletin(bulletin),
		Headers: privateapi.PostBulletin201ResponseHeaders{Location: &location},
	}, nil
}

// GetBulletin implements GET /api/bulletins/{id} (includes content_md).
func (h *PrivateHandler) GetBulletin(ctx context.Context, request privateapi.GetBulletinRequestObject) (privateapi.GetBulletinResponseObject, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := contentapp.ValidateActor(principal); err != nil {
		return nil, err
	}
	bulletin, err := h.service.GetBulletin(ctx, request.Id)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.GetBulletin200JSONResponse(toAPIBulletin(bulletin)), nil
}

// PatchBulletin implements PATCH /api/bulletins/{id} (present means update).
func (h *PrivateHandler) PatchBulletin(ctx context.Context, request privateapi.PatchBulletinRequestObject) (privateapi.PatchBulletinResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	updated, err := h.service.UpdateBulletin(ctx, actor, request.Id, contentapp.BulletinPatch{
		Title: request.Body.Title, ContentMD: request.Body.ContentMd, IsPinned: request.Body.IsPinned,
	})
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.PatchBulletin200JSONResponse(toAPIBulletin(updated)), nil
}

// DeleteBulletin implements DELETE /api/bulletins/{id} (physical delete, 204).
func (h *PrivateHandler) DeleteBulletin(ctx context.Context, request privateapi.DeleteBulletinRequestObject) (privateapi.DeleteBulletinResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.service.DeleteBulletin(ctx, actor, request.Id); err != nil {
		return nil, mapError(err)
	}
	return privateapi.DeleteBulletin204Response{}, nil
}
