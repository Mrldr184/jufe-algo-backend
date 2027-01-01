// Package http adapts the CNT use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never inspect roles themselves; domain failures are
// translated once through app.AsProblem and rendered by the composition root's
// ErrorEncoder.
package http

import (
	"context"

	"github.com/google/uuid"

	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// PrivateHandler implements the CNT operations of the generated private
// StrictServerInterface. cmd/server embeds it next to the other domain handlers
// (each domain only implements its own operation subset).
type PrivateHandler struct {
	service *contentapp.Service
	clock   contentapp.Clock
}

// NewPrivateHandler wires the CNT private handler.
func NewPrivateHandler(service *contentapp.Service, clk contentapp.Clock) *PrivateHandler {
	return &PrivateHandler{service: service, clock: clk}
}

// actor returns the caller the platform router resolved for this request. The
// domain keys users by uuid, so a non-uuid id is simply not a session.
func (h *PrivateHandler) actor(ctx context.Context) (contentapp.Actor, error) {
	principal, err := authz.FromContext(ctx)
	if err != nil {
		return contentapp.Actor{}, err
	}
	id, err := uuid.Parse(principal.UserID)
	if err != nil {
		return contentapp.Actor{}, problem.ErrUnauthenticated("请先登录。")
	}
	return contentapp.Actor{ID: id, Name: principal.Name, Role: principal.Role}, nil
}

// mapError translates CNT rule failures; authz/infra errors pass through.
func mapError(err error) error {
	return contentapp.AsProblem(err)
}

// limit resolves the contract limit (1..100, default 20).
func (h *PrivateHandler) limit(raw *int) (int, error) {
	return httpkit.DefaultLimits().ResolveOptional(raw)
}

// currentCursor dereferences an optional opaque cursor.
func currentCursor(raw *string) string {
	if raw == nil {
		return ""
	}
	return *raw
}
