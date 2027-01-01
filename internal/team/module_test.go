package team

import (
	"context"
	"strings"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/authz"
)

// TestCreateTeamWithoutIDsReturnsExplicitError pins the nil-generator contract:
// wiring without platform/ids must fail with a configuration error, not panic.
func TestCreateTeamWithoutIDsReturnsExplicitError(t *testing.T) {
	module := New(Deps{})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{
		UserID: "0192f0c4-7a3b-7c4d-8e9f-0000000000a1", Name: "管理员", Role: authz.RoleAdmin,
	})
	_, err := module.Private.PostTeam(ctx, privateapi.PostTeamRequestObject{
		Body: &privateapi.PostTeamJSONRequestBody{Name: "测试队"},
	})
	if err == nil {
		t.Fatal("expected an explicit error when the id generator is unconfigured")
	}
	if !strings.Contains(err.Error(), "team: id generator is not configured") {
		t.Fatalf("err = %v, want id generator configuration error", err)
	}
}
