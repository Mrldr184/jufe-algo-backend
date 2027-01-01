// Package http adapts the CNT use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never inspect roles themselves; domain failures are
// translated once through app.AsProblem and rendered by the composition root's
// ErrorEncoder.
package http

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/httpkit"
)

// PrivateHandler implements the CNT operations of the generated private
// StrictServerInterface. cmd/server embeds it next to the other domain handlers
// (each domain only implements its own operation subset).
type PrivateHandler struct {
	service *contentapp.Service
	clock   clock.Clock
}

// NewPrivateHandler wires the CNT private handler.
func NewPrivateHandler(service *contentapp.Service, clk clock.Clock) *PrivateHandler {
	return &PrivateHandler{service: service, clock: clk}
}

// mapError translates CNT rule failures; authz/infra errors pass through.
func mapError(err error) error {
	return contentapp.AsProblem(err)
}

// limit resolves the contract limit (1..100, default 20).
func (h *PrivateHandler) limit(raw *int) (int, error) {
	return httpkit.DefaultLimits().ResolveOptional(raw)
}

// Unread badge counters (GET /api/content/unread-counts).
//
// The message center (broadcasts) is retired: its three operations are not in
// the contract, so this file is the only CNT handler left with a broadcast-shaped
// response. The broadcasts counter keeps reporting legacy delivery rows (the count
// SQL and service are retained); nothing creates new ones.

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
