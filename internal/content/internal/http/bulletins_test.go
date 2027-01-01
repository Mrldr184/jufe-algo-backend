package http

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// TestBulletinReadsRejectMalformedPrincipal pins the 401 contract for a
// non-UUID principal id on both bulletin read endpoints, before parameter
// validation or any use case work.
func TestBulletinReadsRejectMalformedPrincipal(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{
		UserID: "not-a-uuid", Name: "malformed", Role: authz.RoleAdmin,
	})
	h := &PrivateHandler{}
	cases := []struct {
		name string
		call func() error
	}{
		{"GetBulletins", func() error {
			_, err := h.GetBulletins(ctx, privateapi.GetBulletinsRequestObject{})
			return err
		}},
		{"GetBulletin", func() error {
			_, err := h.GetBulletin(ctx, privateapi.GetBulletinRequestObject{})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if err == nil {
				t.Fatal("malformed principal accepted")
			}
			p := problem.AsError(err)
			if p == nil || p.Status != 401 || p.Code != problem.Unauthenticated {
				t.Fatalf("err = %v, want 401 UNAUTHENTICATED", err)
			}
		})
	}
}
