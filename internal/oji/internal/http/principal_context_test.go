package http

// Request-context seam for the private OJI handler tests.
//
// In production the platform router resolves the session user into a principal
// once per private request (authz.WithPrincipal); the handlers only read it back
// (authz.FromContext). These helpers build that context directly, so no test needs
// a session or role fake.

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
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

// TestBindingHandlersRequireResolvedPrincipal verifies the handlers still answer
// the contract 401 when the platform router never resolved a caller.
func TestBindingHandlersRequireResolvedPrincipal(t *testing.T) {
	h := NewBindingHandler(nil, nil)
	ctx := context.Background()
	calls := []struct {
		name string
		call func() error
	}{
		{"PostOJAccount", func() error {
			_, err := h.PostOJAccount(ctx, privateapi.PostOJAccountRequestObject{})
			return err
		}},
		{"GetOJAccounts", func() error {
			_, err := h.GetOJAccounts(ctx, privateapi.GetOJAccountsRequestObject{})
			return err
		}},
		{"PatchOJAccount", func() error {
			_, err := h.PatchOJAccount(ctx, privateapi.PatchOJAccountRequestObject{})
			return err
		}},
		{"DeleteOJAccount", func() error {
			_, err := h.DeleteOJAccount(ctx, privateapi.DeleteOJAccountRequestObject{})
			return err
		}},
	}
	for _, tc := range calls {
		err := tc.call()
		boundary := problem.AsError(err)
		if boundary == nil || boundary.Status != 401 || boundary.Code != problem.Unauthenticated {
			t.Fatalf("%s error = %v, want 401/%s", tc.name, err, problem.Unauthenticated)
		}
	}
}
