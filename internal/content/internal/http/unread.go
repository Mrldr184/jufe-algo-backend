package http

// Unread badge counters (GET /api/content/unread-counts).
//
// The message center (broadcasts) is retired: its three operations are no longer in
// the contract, so this file is the only CNT handler left with a broadcast-shaped
// response. The broadcasts counter keeps reporting legacy delivery rows (the count
// SQL and service are retained); nothing can create new ones any more.

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
)

// GetContentUnreadCounts implements GET /api/content/unread-counts.
func (h *PrivateHandler) GetContentUnreadCounts(ctx context.Context, _ privateapi.GetContentUnreadCountsRequestObject) (privateapi.GetContentUnreadCountsResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := h.service.UnreadCounts(ctx, actor)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.GetContentUnreadCounts200JSONResponse(privateapi.ContentUnreadCounts{
		Messages: counts.Messages, Broadcasts: counts.Broadcasts, Total: counts.Total,
	}), nil
}
