package app

import (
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
