package http

import (
	"context"
	"net/url"

	privateapi "jufe-algo/api/gen/go/private"
	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/problem"
)

// broadcastRetryAfterSeconds is the contract's suggested polling interval.
const broadcastRetryAfterSeconds = 5

// GetBroadcasts implements GET /api/broadcasts (received default, sent for staff).
func (h *PrivateHandler) GetBroadcasts(ctx context.Context, request privateapi.GetBroadcastsRequestObject) (privateapi.GetBroadcastsResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := h.limit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	before, err := h.broadcastBefore(request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	scope := ""
	query := url.Values{}
	if request.Params.Scope != nil {
		scope = string(*request.Params.Scope)
		query.Set("scope", scope)
	}
	page, err := h.service.ListBroadcasts(ctx, actor, scope, before, limit)
	if err != nil {
		return nil, mapError(err)
	}
	next, err := h.nextBroadcastCursor(page.Next)
	if err != nil {
		return nil, err
	}
	links := h.links("/api/broadcasts", query, limit, currentCursor(request.Params.Cursor), next)
	items := make([]privateapi.BroadcastInboxItem, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, toAPIBroadcastInbox(item))
	}
	return privateapi.GetBroadcasts200JSONResponse(privateapi.BroadcastsPage{
		Items: items, Self: links.Self, First: links.First, Last: links.Last,
		Next: links.Next, Prev: links.Prev,
	}), nil
}

// nextBroadcastCursor encodes the broadcast keyset continuation.
func (h *PrivateHandler) nextBroadcastCursor(next *contentapp.BroadcastCursor) (string, error) {
	if next == nil {
		return "", nil
	}
	return h.encodeTimeCursor(next.CreatedAt, next.ID)
}

// PostBroadcast implements POST /api/broadcasts (202 + Location + Retry-After).
func (h *PrivateHandler) PostBroadcast(ctx context.Context, request privateapi.PostBroadcastRequestObject) (privateapi.PostBroadcastResponseObject, error) {
	if request.Body == nil {
		return nil, problem.ErrInvalid("请求体缺失。")
	}
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	broadcast, err := h.service.CreateBroadcast(ctx, actor, contentapp.CreateBroadcastInput{
		Title: request.Body.Title, Body: request.Body.Body,
	})
	if err != nil {
		return nil, mapError(err)
	}
	location := "/api/broadcasts/" + broadcast.ID.String()
	retryAfter := broadcastRetryAfterSeconds
	return privateapi.PostBroadcast202JSONResponse{
		Body: toAPIBroadcast(broadcast),
		Headers: privateapi.PostBroadcast202ResponseHeaders{
			Location: &location, RetryAfter: &retryAfter,
		},
	}, nil
}

// PatchBroadcastRead implements PATCH /api/broadcasts/{id}/read (idempotent).
func (h *PrivateHandler) PatchBroadcastRead(ctx context.Context, request privateapi.PatchBroadcastReadRequestObject) (privateapi.PatchBroadcastReadResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.MarkBroadcastRead(ctx, actor.ID, request.Id)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.PatchBroadcastRead200JSONResponse(privateapi.BroadcastReadResult{
		BroadcastId: result.BroadcastID, ReadAt: result.ReadAt,
	}), nil
}

// GetContentUnreadCounts implements GET /api/content/unread-counts.
func (h *PrivateHandler) GetContentUnreadCounts(ctx context.Context, _ privateapi.GetContentUnreadCountsRequestObject) (privateapi.GetContentUnreadCountsResponseObject, error) {
	actor, err := h.actor(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := h.service.UnreadCounts(ctx, actor.ID)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.GetContentUnreadCounts200JSONResponse(privateapi.ContentUnreadCounts{
		Messages: counts.Messages, Broadcasts: counts.Broadcasts, Total: counts.Total,
	}), nil
}
