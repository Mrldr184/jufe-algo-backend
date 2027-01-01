package testutil

// Request-context helpers for handler tests: production resolves the session
// principal once in the platform router; these build the same context directly.

import (
	"context"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// PrincipalContext attaches a resolved caller to ctx; an empty user id leaves
// the request anonymous (no principal in the context), matching the router.
func PrincipalContext(ctx context.Context, principal authz.Principal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if principal.UserID == "" {
		return ctx
	}
	return authz.WithPrincipal(ctx, principal)
}

// CallerContext attaches an optional trace id and resolved caller to ctx;
// an empty userID leaves the request anonymous.
func CallerContext(ctx context.Context, userID, role, name, traceID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if traceID != "" {
		ctx = problem.WithTraceID(ctx, traceID)
	}
	if userID == "" {
		return ctx
	}
	return authz.WithPrincipal(ctx, authz.Principal{
		UserID: userID, Role: authz.Role(role), Name: name,
	})
}
