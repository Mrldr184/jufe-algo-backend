package http

// Handler-level principal tests (no database).
//
// The actor resolver is the seam between the session cookie and the use cases:
// it must produce the REAL operator (id / name snapshot / role / request id) and
// must fail closed. These tests use fake session + user-reader ports; the six
// management handlers are exercised end-to-end in private_sec_integration_test.go.

import (
	"context"
	"errors"
	"testing"

	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

const (
	testActorID   = "0192f0c4-7a3b-7c4d-8e9f-0000000000a1"
	testRequestID = "req-org-actor-1"
)

// stubSession implements SessionReader.
type stubSession struct{ userID string }

func (s stubSession) UserID(context.Context) string { return s.userID }

// stubUsers implements orgapp.UserReader.
type stubUsers struct {
	summaries []orgapp.UserSummary
	err       error
}

func (s stubUsers) GetUsersByIDs(context.Context, []string) ([]orgapp.UserSummary, error) {
	return s.summaries, s.err
}

func newPrincipalHandler(sessionID string, users orgapp.UserReader) *PrivateHandler {
	return &PrivateHandler{sessions: stubSession{userID: sessionID}, users: users}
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
	ctx := problem.WithTraceID(context.Background(), testRequestID)
	h := newPrincipalHandler(testActorID, stubUsers{summaries: []orgapp.UserSummary{{
		ID: testActorID, Username: "sec_admin", Name: "审计管理员", Role: "ADMIN", Status: "ACTIVE",
	}}})

	actor, err := h.actor(ctx)
	if err != nil {
		t.Fatalf("actor: %v", err)
	}
	if actor.ID != testActorID {
		t.Fatalf("actor.ID = %q, want %q", actor.ID, testActorID)
	}
	if actor.Name != "审计管理员" {
		t.Fatalf("actor.Name = %q, want the name snapshot", actor.Name)
	}
	if actor.Role != "ADMIN" {
		t.Fatalf("actor.Role = %q, want ADMIN", actor.Role)
	}
	if actor.RequestID != testRequestID {
		t.Fatalf("actor.RequestID = %q, want %q (request context id)", actor.RequestID, testRequestID)
	}
}

func TestActorFallsBackToUsernameWhenNameEmpty(t *testing.T) {
	ctx := context.Background()
	h := newPrincipalHandler(testActorID, stubUsers{summaries: []orgapp.UserSummary{{
		ID: testActorID, Username: "sec_admin", Role: "ADMIN", Status: "ACTIVE",
	}}})

	actor, err := h.actor(ctx)
	if err != nil {
		t.Fatalf("actor: %v", err)
	}
	if actor.Name != "sec_admin" {
		t.Fatalf("actor.Name = %q, want the username fallback", actor.Name)
	}
}

func TestActorRejectsAnonymousSession(t *testing.T) {
	h := newPrincipalHandler("", stubUsers{})
	_, err := h.actor(context.Background())
	requireProblem(t, err, 401, problem.Unauthenticated)
}

func TestActorRejectsUnknownSessionUser(t *testing.T) {
	h := newPrincipalHandler(testActorID, stubUsers{summaries: nil})
	_, err := h.actor(context.Background())
	requireProblem(t, err, 401, problem.Unauthenticated)
}

func TestActorFailsClosedWithoutUserReader(t *testing.T) {
	h := newPrincipalHandler(testActorID, nil)
	_, err := h.actor(context.Background())
	requireProblem(t, err, 503, problem.Unavailable)
}

func TestActorPropagatesReaderFailure(t *testing.T) {
	boom := errors.New("reader down")
	h := newPrincipalHandler(testActorID, stubUsers{err: boom})
	if _, err := h.actor(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("actor error = %v, want the reader failure", err)
	}
}

// TestAuthorizeMatrix covers 《权限与可见性》: classes.write / roster.write are ADMIN-only.
func TestAuthorizeMatrix(t *testing.T) {
	t.Parallel()
	ctx := problem.WithTraceID(context.Background(), testRequestID)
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
			h := newPrincipalHandler(testActorID, stubUsers{summaries: []orgapp.UserSummary{{
				ID: testActorID, Username: "op_" + role.name, Name: "操作者", Role: role.role, Status: "ACTIVE",
			}}})
			for _, action := range actions {
				actor, err := h.authorize(ctx, action)
				if role.wantCode == "" {
					if err != nil {
						t.Fatalf("%s must be allowed: %v", action, err)
					}
					if actor.ID != testActorID || actor.Role != role.role {
						t.Fatalf("%s actor = %+v", action, actor)
					}
					continue
				}
				requireProblem(t, err, role.status, role.wantCode)
				if actor.ID != "" {
					t.Fatalf("%s must not leak an actor on denial", action)
				}
			}
		})
	}
	// Anonymous callers are 401, not 403.
	h := newPrincipalHandler("", stubUsers{})
	_, err := h.authorize(ctx, authz.ClassesWrite)
	requireProblem(t, err, 401, problem.Unauthenticated)
}
