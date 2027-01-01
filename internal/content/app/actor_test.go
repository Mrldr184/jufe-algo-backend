package app

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

func TestValidateActor(t *testing.T) {
	if err := ValidateActor(authz.Principal{UserID: uuid.NewString()}); err != nil {
		t.Fatalf("valid principal rejected: %v", err)
	}
	err := ValidateActor(authz.Principal{UserID: "not-a-uuid"})
	p := problem.AsError(err)
	if p == nil || p.Status != 401 || p.Code != problem.Unauthenticated {
		t.Fatalf("malformed principal err = %v, want 401 UNAUTHENTICATED", err)
	}
}

func TestUseCasesRejectMalformedActor(t *testing.T) {
	ctx := context.Background()
	actor := authz.Principal{UserID: "not-a-uuid", Role: authz.RoleAdmin}
	service := &Service{}
	calls := []struct {
		name string
		call func() error
	}{
		{"CreateBroadcast", func() error {
			_, err := service.CreateBroadcast(ctx, actor, CreateBroadcastInput{Title: "t", Body: "b"})
			return err
		}},
		{"UnreadCounts", func() error {
			_, err := service.UnreadCounts(ctx, actor)
			return err
		}},
		{"ListConversations", func() error {
			_, err := service.ListConversations(ctx, actor, nil, 20)
			return err
		}},
		{"CreateBulletin", func() error {
			_, err := service.CreateBulletin(ctx, actor, CreateBulletinInput{Title: "t", ContentMD: "c"})
			return err
		}},
	}
	for _, tc := range calls {
		p := problem.AsError(tc.call())
		if p == nil || p.Status != 401 || p.Code != problem.Unauthenticated || p.Detail != "请先登录。" {
			t.Fatalf("%s error = %+v, want 401/UNAUTHENTICATED/请先登录。", tc.name, p)
		}
	}
}
