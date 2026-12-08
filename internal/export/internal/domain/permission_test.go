package domain_test

import (
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/export/internal/domain"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

func TestAuthorizeCreateMatrix(t *testing.T) {
	userID := uuid.New().String()
	otherID := uuid.New().String()

	cases := []struct {
		name   string
		actor  authz.Principal
		target domain.TargetType
		attrs  authz.Attrs
		status int // 0 = allowed
	}{
		{"student self export", authz.Principal{UserID: userID, Role: authz.RoleStudent}, domain.TargetUser,
			authz.Attrs{OwnerID: userID}, 0},
		{"student other export", authz.Principal{UserID: userID, Role: authz.RoleStudent}, domain.TargetUser,
			authz.Attrs{OwnerID: otherID}, 403},
		{"teacher self export", authz.Principal{UserID: userID, Role: authz.RoleTeacher}, domain.TargetUser,
			authz.Attrs{OwnerID: userID}, 403},
		{"admin other export", authz.Principal{UserID: userID, Role: authz.RoleAdmin}, domain.TargetUser,
			authz.Attrs{OwnerID: otherID}, 403},
		{"student class denied", authz.Principal{UserID: userID, Role: authz.RoleStudent}, domain.TargetClass,
			authz.Attrs{}, 403},
		{"assistant class in scope", authz.Principal{UserID: userID, Role: authz.RoleAssistant}, domain.TargetClass,
			authz.Attrs{InAssistantScope: true}, 0},
		{"assistant class out of scope", authz.Principal{UserID: userID, Role: authz.RoleAssistant}, domain.TargetClass,
			authz.Attrs{InAssistantScope: false}, 403},
		{"admin class", authz.Principal{UserID: userID, Role: authz.RoleAdmin}, domain.TargetClass,
			authz.Attrs{}, 0},
		{"teacher team", authz.Principal{UserID: userID, Role: authz.RoleTeacher}, domain.TargetTeam,
			authz.Attrs{}, 0},
		{"student team denied", authz.Principal{UserID: userID, Role: authz.RoleStudent}, domain.TargetTeam,
			authz.Attrs{}, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := domain.AuthorizeCreate(tc.actor, tc.target, tc.attrs)
			if tc.status == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || problem.AsError(err).Status != tc.status {
				t.Fatalf("status = %v, want %d", err, tc.status)
			}
		})
	}
}

func TestOwnedBy(t *testing.T) {
	id := uuid.New()
	if !domain.OwnedBy(id, id) {
		t.Fatal("owner must match")
	}
	if domain.OwnedBy(uuid.Nil, uuid.Nil) {
		t.Fatal("nil requester must never own a job")
	}
	if domain.OwnedBy(id, uuid.New()) {
		t.Fatal("different users must not match")
	}
}
