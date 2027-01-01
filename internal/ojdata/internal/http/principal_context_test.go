package http

// Request-context seam for the OJD handler tests.
//
// In production the platform router resolves the session user into a principal
// once per private request (authz.WithPrincipal); the handlers only read it back
// (requestPrincipal). This helper builds that context directly, so no test needs
// a principal resolver fake.

import (
	"context"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/test/testutil"
)

// studentContext is the request context of a STUDENT caller.
func studentContext(userID string) context.Context {
	return testutil.PrincipalContext(context.Background(), authz.Principal{UserID: userID, Role: authz.RoleStudent})
}
