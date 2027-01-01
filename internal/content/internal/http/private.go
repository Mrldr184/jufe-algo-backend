// Package http adapts the CNT use cases to the generated private contract.
//
// Handlers are thin by design (《代码怎么组织》): decode -> use case -> response mapping.
// They never touch SQL and never inspect roles themselves; domain failures are
// translated once through app.AsProblem and rendered by the composition root's
// ErrorEncoder.
package http

import (
	contentapp "jufe-algo/internal/content/app"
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

// currentCursor dereferences an optional opaque cursor.
func currentCursor(raw *string) string {
	if raw == nil {
		return ""
	}
	return *raw
}
