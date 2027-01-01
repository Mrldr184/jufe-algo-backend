package http

// Request-context seam for the private OJI handler tests.
//
// In production the platform router resolves the session user into a principal
// once per private request (authz.WithPrincipal); the handlers only read it back
// (authz.FromContext). These helpers build that context directly, so no test needs
// a session or role fake.

import (
	"context"

	"jufe-algo/internal/platform/authz"
)

// studentContext is the request context of a STUDENT caller; an empty userID is
// an anonymous request (no principal in the context at all).
func studentContext(userID string) context.Context {
	if userID == "" {
		return context.Background()
	}
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: userID, Role: authz.RoleStudent})
}

// actorContext is the request context of an arbitrary resolved caller.
func actorContext(principal authz.Principal) context.Context {
	return authz.WithPrincipal(context.Background(), principal)
}
