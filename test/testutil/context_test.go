package testutil

import (
	"context"
	"testing"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

func TestPrincipalContextAttachesCallerOnlyWhenResolved(t *testing.T) {
	principal := authz.Principal{UserID: "u1", Role: authz.RoleAdmin, Name: "管理员"}
	ctx := PrincipalContext(context.Background(), principal)
	got, err := authz.FromContext(ctx)
	if err != nil || got.UserID != "u1" || got.Role != authz.RoleAdmin || got.Name != "管理员" {
		t.Fatalf("FromContext = %+v, %v", got, err)
	}

	anonymous := PrincipalContext(context.Background(), authz.Principal{})
	if _, err := authz.FromContext(anonymous); err == nil {
		t.Fatal("anonymous context must not carry a principal")
	}
	if got, err := authz.FromContext(PrincipalContext(nil, principal)); err != nil || got.UserID != "u1" {
		t.Fatalf("nil base context = %+v, %v", got, err)
	}
}

func TestCallerContextCombinesTraceAndPrincipal(t *testing.T) {
	ctx := CallerContext(context.Background(), "u2", string(authz.RoleTeacher), "教师甲", "trace-2")
	if problem.TraceID(ctx) != "trace-2" {
		t.Fatalf("TraceID = %q, want trace-2", problem.TraceID(ctx))
	}
	got, err := authz.FromContext(ctx)
	if err != nil || got.UserID != "u2" || got.Role != authz.RoleTeacher || got.Name != "教师甲" {
		t.Fatalf("FromContext = %+v, %v", got, err)
	}

	anonymous := CallerContext(context.Background(), "", "ADMIN", "", "trace-3")
	if problem.TraceID(anonymous) != "trace-3" {
		t.Fatalf("anonymous TraceID = %q, want trace-3", problem.TraceID(anonymous))
	}
	if _, err := authz.FromContext(anonymous); err == nil {
		t.Fatal("anonymous caller must not carry a principal")
	}

	noTrace := CallerContext(nil, "u3", string(authz.RoleStudent), "", "")
	if problem.TraceID(noTrace) != "" {
		t.Fatalf("TraceID = %q, want empty", problem.TraceID(noTrace))
	}
	if got, err := authz.FromContext(noTrace); err != nil || got.UserID != "u3" {
		t.Fatalf("FromContext = %+v, %v", got, err)
	}
}
