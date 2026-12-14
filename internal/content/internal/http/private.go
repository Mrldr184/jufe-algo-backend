// Package http adapts the CNT use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never inspect roles themselves; domain failures are
// translated once through app.AsProblem and rendered by the composition root's
// ErrorEncoder.
package http

import (
	"context"

	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// SessionReader is the narrow session seam (implemented by *session.Manager).
type SessionReader interface {
	UserID(ctx context.Context) string
}

// PrivateHandler implements the CNT operations of the generated private
// StrictServerInterface. cmd/server embeds it next to the other domain handlers
// (each domain only implements its own operation subset).
type PrivateHandler struct {
	sessions SessionReader
	service  *contentapp.Service
	clock    contentapp.Clock
}

// NewPrivateHandler wires the CNT private handler.
func NewPrivateHandler(sessions SessionReader, service *contentapp.Service, clk contentapp.Clock) *PrivateHandler {
	return &PrivateHandler{sessions: sessions, service: service, clock: clk}
}

// actor resolves the authenticated caller (401 when anonymous or deleted).
func (h *PrivateHandler) actor(ctx context.Context) (contentapp.Actor, error) {
	userID := h.sessions.UserID(ctx)
	if userID == "" {
		return contentapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	return h.service.Identify(ctx, userID)
}

// mapError translates CNT rule failures; authz/infra errors pass through.
func mapError(err error) error {
	return contentapp.AsProblem(err)
}

// limit resolves the contract limit (1..100, default 20).
func (h *PrivateHandler) limit(raw *int) (int, error) {
	value := 0
	if raw != nil {
		value = *raw
	}
	return httpkit.DefaultLimits().Resolve(value)
}

// currentCursor dereferences an optional opaque cursor.
func currentCursor(raw *string) string {
	if raw == nil {
		return ""
	}
	return *raw
}
