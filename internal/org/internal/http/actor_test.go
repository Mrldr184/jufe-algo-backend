package http

// Handler-level principal tests (no database).
//
// The actor is read from the request context the platform router populated
// (authz.FromContext): the handler must hand the use cases the REAL operator
// (id / name snapshot / role / request id) and must fail closed when no caller
// was resolved. These tests build that context directly; the six management
// handlers are exercised end-to-end in private_sec_integration_test.go.

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	iamapp "jufe-algo/internal/iam/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

const (
	testActorID   = "0192f0c4-7a3b-7c4d-8e9f-0000000000a1"
	testRequestID = "req-org-actor-1"
)

// stubUsers implements orgapp.UserReader (class-member rendering).
type stubUsers struct {
	summaries []orgapp.UserSummary
	err       error
}

func (s stubUsers) GetUsersByIDs(context.Context, []string) ([]orgapp.UserSummary, error) {
	return s.summaries, s.err
}

// principalContext is the request context a private handler receives in
// production: the caller the platform router resolved (empty userID = anonymous,
// i.e. no principal at all) plus the request trace id.
func principalContext(userID, role, name, requestID string) context.Context {
	ctx := context.Background()
	if requestID != "" {
		ctx = problem.WithTraceID(ctx, requestID)
	}
	if userID != "" {
		ctx = authz.WithPrincipal(ctx, authz.Principal{UserID: userID, Role: authz.Role(role), Name: name})
	}
	return ctx
}

func newPrincipalHandler(users iamapp.UserDirectory) *PrivateHandler {
	return &PrivateHandler{users: users}
}

// requireProblem asserts the boundary problem status/code.
func requireProblem(t *testing.T, err error, status int, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected problem %d %s, got nil", status, code)
	}
	p := problem.AsError(err)
	if p == nil {
		t.Fatalf("error is not a problem error: %v", err)
	}
	if p.Status != status || p.Code != code {
		t.Fatalf("problem = %d/%s, want %d/%s (err=%v)", p.Status, p.Code, status, code, err)
	}
}

func TestActorResolvesRealSessionPrincipal(t *testing.T) {
	ctx := principalContext(testActorID, "ADMIN", "审计管理员", testRequestID)
	h := newPrincipalHandler(stubUsers{summaries: []orgapp.UserSummary{{
		ID: testActorID, Username: "sec_admin", Name: "审计管理员", Role: "ADMIN", Status: "ACTIVE",
	}}})

	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if actor.UserID != testActorID {
		t.Fatalf("actor.UserID = %q, want %q", actor.UserID, testActorID)
	}
	if actor.Name != "审计管理员" {
		t.Fatalf("actor.Name = %q, want the name snapshot", actor.Name)
	}
	if actor.Role != authz.RoleAdmin {
		t.Fatalf("actor.Role = %q, want ADMIN", actor.Role)
	}
	if problem.TraceID(ctx) != testRequestID {
		t.Fatalf("problem.TraceID(ctx) = %q, want %q (request context id)", problem.TraceID(ctx), testRequestID)
	}
}

// TestActorFallsBackToUsernameWhenNameEmpty: the username fallback is decided
// upstream (IAM's reader resolves the principal), and the handler must carry that
// resolved attribution into the actor unchanged.
func TestActorFallsBackToUsernameWhenNameEmpty(t *testing.T) {
	ctx := principalContext(testActorID, "ADMIN", "sec_admin", "")
	h := newPrincipalHandler(stubUsers{summaries: []orgapp.UserSummary{{
		ID: testActorID, Username: "sec_admin", Role: "ADMIN", Status: "ACTIVE",
	}}})

	actor, err := h.authorize(ctx, authz.ClassesWrite)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if actor.Name != "sec_admin" {
		t.Fatalf("actor.Name = %q, want the username fallback", actor.Name)
	}
}

func TestActorRejectsAnonymousSession(t *testing.T) {
	h := newPrincipalHandler(stubUsers{})
	_, err := h.authorize(context.Background(), authz.ClassesWrite)
	requireProblem(t, err, 401, problem.Unauthenticated)
}

// TestActorRejectsUnknownSessionUser: a caller whose account row is gone is never
// resolved into a principal (the platform router answers 401 first); a principal
// without a user id is the same "not a session" case and must fail closed here.
func TestActorRejectsUnknownSessionUser(t *testing.T) {
	h := newPrincipalHandler(stubUsers{})
	_, err := h.authorize(principalContext("", "ADMIN", "", ""), authz.ClassesWrite)
	requireProblem(t, err, 401, problem.Unauthenticated)
}

// TestAuthorizeMatrix covers 《权限与可见性》: classes.write / roster.write are ADMIN-only.
func TestAuthorizeMatrix(t *testing.T) {
	t.Parallel()
	actions := []authz.Action{authz.ClassesWrite, authz.RosterWrite}
	roles := []struct {
		name     string
		role     string
		wantCode string
		status   int
	}{
		{"student", "STUDENT", problem.PermissionDenied, 403},
		{"assistant", "ASSISTANT", problem.PermissionDenied, 403},
		{"teacher", "TEACHER", problem.PermissionDenied, 403},
		{"admin", "ADMIN", "", 0},
	}
	for _, role := range roles {
		role := role
		t.Run(role.name, func(t *testing.T) {
			t.Parallel()
			ctx := principalContext(testActorID, role.role, "操作者", testRequestID)
			h := newPrincipalHandler(stubUsers{summaries: []orgapp.UserSummary{{
				ID: testActorID, Username: "op_" + role.name, Name: "操作者", Role: role.role, Status: "ACTIVE",
			}}})
			for _, action := range actions {
				actor, err := h.authorize(ctx, action)
				if role.wantCode == "" {
					if err != nil {
						t.Fatalf("%s must be allowed: %v", action, err)
					}
					if actor.UserID != testActorID || actor.Role != authz.Role(role.role) {
						t.Fatalf("%s actor = %+v", action, actor)
					}
					continue
				}
				requireProblem(t, err, role.status, role.wantCode)
				if actor.UserID != "" {
					t.Fatalf("%s must not leak an actor on denial", action)
				}
			}
		})
	}
	// Anonymous callers are 401, not 403.
	h := newPrincipalHandler(stubUsers{})
	_, err := h.authorize(principalContext("", "", "", testRequestID), authz.ClassesWrite)
	requireProblem(t, err, 401, problem.Unauthenticated)
}

// TestHandlersRequireResolvedPrincipal pins the 401 contract on the private
// handlers before any service or body work runs.
func TestHandlersRequireResolvedPrincipal(t *testing.T) {
	h := &PrivateHandler{}
	ctx := context.Background()
	calls := []struct {
		name string
		call func() error
	}{
		{"GetClasses", func() error {
			_, err := h.GetClasses(ctx, privateapi.GetClassesRequestObject{})
			return err
		}},
		{"GetRosterImports", func() error {
			_, err := h.GetRosterImports(ctx, privateapi.GetRosterImportsRequestObject{})
			return err
		}},
		{"GetRosterStudents", func() error {
			_, err := h.GetRosterStudents(ctx, privateapi.GetRosterStudentsRequestObject{})
			return err
		}},
	}
	for _, tc := range calls {
		requireProblem(t, tc.call(), 401, problem.Unauthenticated)
	}
}
