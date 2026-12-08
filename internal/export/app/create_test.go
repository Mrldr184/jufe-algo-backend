package app

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// stubOrg is the ORG read port for the assistant-scope tests; only GetUserOrg
// participates in export.create_class_team_task.
type stubOrg struct {
	org   UserOrg
	err   error
	calls int
}

func (s *stubOrg) GetClassBrief(context.Context, string) (ClassBrief, error) {
	return ClassBrief{}, s.err
}

func (s *stubOrg) ListClassMembers(context.Context, string, string) ([]string, error) {
	return nil, s.err
}

func (s *stubOrg) GetUserOrg(context.Context, string) (UserOrg, error) {
	s.calls++
	return s.org, s.err
}

// TestAuthorizeCreateAssistantScopeIsElectiveOnly pins 08 §0.1's
// 「助教限本人选班班」: an ASSISTANT may export only their own ELECTIVE class.
// Belonging to the target administrative class is not enough (the previous
// admin-or-elective predicate was too wide).
func TestAuthorizeCreateAssistantScopeIsElectiveOnly(t *testing.T) {
	assistantID := uuid.New()
	electiveID := uuid.New()
	adminClassID := uuid.New()
	anotherElectiveID := uuid.New()

	classInput := func(target uuid.UUID) domain.CreateInput {
		return domain.CreateInput{TargetType: domain.TargetClass, TargetID: &target, Format: domain.FormatCSV}
	}
	assistant := Actor{ID: assistantID, Role: authz.RoleAssistant}

	t.Run("own elective class is allowed", func(t *testing.T) {
		stub := &stubOrg{org: UserOrg{AdminClassID: adminClassID.String(), ElectiveClassID: electiveID.String()}}
		service := &Service{deps: Deps{Org: stub}}
		if err := service.authorizeCreate(context.Background(), assistant, classInput(electiveID)); err != nil {
			t.Fatalf("own elective class must be allowed: %v", err)
		}
		if stub.calls != 1 {
			t.Fatalf("org reads = %d, want 1", stub.calls)
		}
	})

	t.Run("administrative class is denied even when the assistant belongs to it", func(t *testing.T) {
		stub := &stubOrg{org: UserOrg{AdminClassID: adminClassID.String(), ElectiveClassID: electiveID.String()}}
		service := &Service{deps: Deps{Org: stub}}
		err := service.authorizeCreate(context.Background(), assistant, classInput(adminClassID))
		if statusOf(err) != 403 {
			t.Fatalf("administrative class = %v, want 403", err)
		}
	})

	t.Run("another elective class is denied", func(t *testing.T) {
		service := &Service{deps: Deps{Org: &stubOrg{org: UserOrg{ElectiveClassID: anotherElectiveID.String()}}}}
		err := service.authorizeCreate(context.Background(), assistant, classInput(electiveID))
		if statusOf(err) != 403 {
			t.Fatalf("foreign elective class = %v, want 403", err)
		}
	})

	t.Run("no elective class is denied", func(t *testing.T) {
		service := &Service{deps: Deps{Org: &stubOrg{org: UserOrg{AdminClassID: adminClassID.String()}}}}
		err := service.authorizeCreate(context.Background(), assistant, classInput(adminClassID))
		if statusOf(err) != 403 {
			t.Fatalf("assistant without elective class = %v, want 403", err)
		}
	})

	t.Run("org read failure is propagated", func(t *testing.T) {
		boom := errors.New("org unavailable")
		service := &Service{deps: Deps{Org: &stubOrg{err: boom}}}
		if err := service.authorizeCreate(context.Background(), assistant, classInput(electiveID)); !errors.Is(err, boom) {
			t.Fatalf("org error = %v, want %v", err, boom)
		}
	})

	t.Run("admin and teacher are not restricted", func(t *testing.T) {
		for _, role := range []authz.Role{authz.RoleAdmin, authz.RoleTeacher} {
			service := &Service{deps: Deps{}}
			actor := Actor{ID: uuid.New(), Role: role}
			if err := service.authorizeCreate(context.Background(), actor, classInput(adminClassID)); err != nil {
				t.Fatalf("%s class export = %v, want allowed", role, err)
			}
		}
	})

	t.Run("student class export is denied", func(t *testing.T) {
		service := &Service{deps: Deps{}}
		actor := Actor{ID: uuid.New(), Role: authz.RoleStudent}
		err := service.authorizeCreate(context.Background(), actor, classInput(adminClassID))
		if statusOf(err) != 403 {
			t.Fatalf("student class export = %v, want 403", err)
		}
	})
}

func statusOf(err error) int {
	if boundary := problem.AsError(err); boundary != nil {
		return boundary.Status
	}
	return 0
}
