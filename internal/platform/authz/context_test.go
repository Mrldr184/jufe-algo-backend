package authz_test

import (
	"context"
	"net/http"
	"testing"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TestPrincipalContextRoundTrip pins the one contract every domain handler relies
// on: what the platform router stores, authz.FromContext hands back unchanged.
func TestPrincipalContextRoundTrip(t *testing.T) {
	stored := authz.Principal{UserID: "0192f0c4-7a3b-7c4d-8e9f-0123456789ab", Role: authz.RoleAdmin, Name: "审计管理员"}
	ctx := authz.WithPrincipal(context.Background(), stored)

	got, err := authz.FromContext(ctx)
	if err != nil {
		t.Fatalf("FromContext: %v", err)
	}
	if got != stored {
		t.Fatalf("principal = %+v, want %+v", got, stored)
	}
}

// TestFromContextAbsentIsUnauthenticated: a request that never went through the
// private login gate (public surface, a mis-mounted middleware, a bare test ctx)
// reads as the contract 401, never as an anonymous-but-authorized caller.
func TestFromContextAbsentIsUnauthenticated(t *testing.T) {
	got, err := authz.FromContext(context.Background())
	if got != (authz.Principal{}) {
		t.Fatalf("principal = %+v, want the zero value", got)
	}
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Code != problem.Unauthenticated || boundary.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want 401 UNAUTHENTICATED", err)
	}
	if boundary.Detail != "请先登录。" {
		t.Fatalf("detail = %q, want 请先登录。 (errors.yaml Unauthenticated)", boundary.Detail)
	}
}

// TestFromContextIgnoresForeignValues keeps the context key private: a principal
// stored under any other key is not a principal.
func TestFromContextIgnoresForeignValues(t *testing.T) {
	ctx := context.WithValue(context.Background(), struct{}{}, authz.Principal{UserID: "u1", Role: authz.RoleAdmin})
	if _, err := authz.FromContext(ctx); problem.AsError(err) == nil || problem.AsError(err).Code != problem.Unauthenticated {
		t.Fatalf("err = %v, want UNAUTHENTICATED for a foreign context value", err)
	}
}

// TestFromContextRejectsEmptyUserID keeps a stored-but-unidentified principal
// (the zero value, a system caller) on the unauthenticated side of the gate.
func TestFromContextRejectsEmptyUserID(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{Role: authz.RoleAdmin, Name: "无 id"})
	if _, err := authz.FromContext(ctx); problem.AsError(err) == nil || problem.AsError(err).Code != problem.Unauthenticated {
		t.Fatalf("err = %v, want UNAUTHENTICATED for a principal without a user id", err)
	}
}

// TestWithPrincipalNests keeps the last stored principal authoritative when a
// handler re-wraps an already authenticated context.
func TestWithPrincipalNests(t *testing.T) {
	inner := authz.WithPrincipal(context.Background(), authz.Principal{UserID: "u1", Role: authz.RoleStudent})
	outer := authz.WithPrincipal(inner, authz.Principal{UserID: "u2", Role: authz.RoleTeacher})

	got, err := authz.FromContext(outer)
	if err != nil || got.UserID != "u2" || got.Role != authz.RoleTeacher {
		t.Fatalf("principal = %+v (%v), want u2/TEACHER", got, err)
	}
}
