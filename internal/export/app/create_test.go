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

// TestAuthorizeCreateAssistantScopeIsElectiveOnly pins 《权限与可见性》's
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
	assistant := authz.Principal{UserID: assistantID.String(), Role: authz.RoleAssistant}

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
			actor := authz.Principal{UserID: uuid.NewString(), Role: role}
			if err := service.authorizeCreate(context.Background(), actor, classInput(adminClassID)); err != nil {
				t.Fatalf("%s class export = %v, want allowed", role, err)
			}
		}
	})

	t.Run("student class export is denied", func(t *testing.T) {
		service := &Service{deps: Deps{}}
		actor := authz.Principal{UserID: uuid.NewString(), Role: authz.RoleStudent}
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

// TestAuthorizeCreateTeamTaskIsStaffOnly pins the W5-04/05 security ruling:
// TEAM/TASK targets never resolve an assistant's class scope, so an ASSISTANT is
// always denied; ADMIN/TEACHER pass the policy table's Any constraint and STUDENT
// stays denied.
func TestAuthorizeCreateTeamTaskIsStaffOnly(t *testing.T) {
	targetID := uuid.New()
	for _, target := range []domain.TargetType{domain.TargetTeam, domain.TargetTask} {
		in := domain.CreateInput{TargetType: target, TargetID: &targetID, Format: domain.FormatCSV}
		cases := []struct {
			name   string
			actor  authz.Principal
			status int // 0 = allowed
		}{
			{"assistant denied", authz.Principal{UserID: uuid.NewString(), Role: authz.RoleAssistant}, 403},
			{"student denied", authz.Principal{UserID: uuid.NewString(), Role: authz.RoleStudent}, 403},
			{"admin allowed", authz.Principal{UserID: uuid.NewString(), Role: authz.RoleAdmin}, 0},
			{"teacher allowed", authz.Principal{UserID: uuid.NewString(), Role: authz.RoleTeacher}, 0},
		}
		for _, tc := range cases {
			t.Run(string(target)+"/"+tc.name, func(t *testing.T) {
				service := &Service{deps: Deps{}}
				err := service.authorizeCreate(context.Background(), tc.actor, in)
				if tc.status == 0 {
					if err != nil {
						t.Fatalf("%s %s: unexpected error: %v", target, tc.name, err)
					}
					return
				}
				if statusOf(err) != tc.status {
					t.Fatalf("%s %s error = %v, want %d", target, tc.name, err, tc.status)
				}
			})
		}
	}
}

// TestMalformedPrincipalRejectedAsUnauthenticated preserves the old HTTP-layer
// 401 for a non-UUID caller id across every actor-taking use case.
func TestMalformedPrincipalRejectedAsUnauthenticated(t *testing.T) {
	service := &Service{deps: Deps{}}
	ctx := context.Background()
	bad := authz.Principal{UserID: "not-a-uuid", Role: authz.RoleStudent}
	calls := []struct {
		name string
		call func() error
	}{
		{"Create", func() error { _, err := service.Create(ctx, bad, domain.CreateInput{}); return err }},
		{"Replay", func() error { _, err := service.Replay(ctx, bad, uuid.New()); return err }},
		{"List", func() error { _, err := service.List(ctx, bad, nil, 20); return err }},
		{"Get", func() error { _, err := service.Get(ctx, bad, uuid.New()); return err }},
		{"Download", func() error { _, err := service.Download(ctx, bad, uuid.New()); return err }},
	}
	for _, tc := range calls {
		if err := tc.call(); statusOf(err) != 401 {
			t.Fatalf("%s error = %v, want 401", tc.name, err)
		}
	}
}

func TestListRejectsOutOfRangeLimit(t *testing.T) {
	service := &Service{deps: Deps{}}
	actor := authz.Principal{UserID: uuid.NewString(), Role: authz.RoleStudent}
	for _, limit := range []int{-1, 0, 101} {
		_, err := service.List(context.Background(), actor, nil, limit)
		payload := problem.FromError(err)
		if payload.Status != 400 || payload.Code != problem.InvalidArgument ||
			payload.Detail != "limit 必须在 1..100 之间。" {
			t.Fatalf("limit=%d error = %d/%s/%q, want 400/INVALID_ARGUMENT",
				limit, payload.Status, payload.Code, payload.Detail)
		}
	}
}

func TestIdentifyRejectsMalformedOrUnwired(t *testing.T) {
	service := &Service{deps: Deps{}}
	_, err := service.Identify(context.Background(), "not-a-uuid")
	if p := problem.FromError(err); p.Status != 401 || p.Code != problem.Unauthenticated || p.Detail != "请先登录。" {
		t.Fatalf("malformed user id = %d/%s/%q, want 401/UNAUTHENTICATED", p.Status, p.Code, p.Detail)
	}
	_, err = service.Identify(context.Background(), uuid.NewString())
	if p := problem.FromError(err); p.Status != 500 || p.Code != problem.Internal {
		t.Fatalf("unwired identity reader = %d/%s, want 500/INTERNAL", p.Status, p.Code)
	}
}
