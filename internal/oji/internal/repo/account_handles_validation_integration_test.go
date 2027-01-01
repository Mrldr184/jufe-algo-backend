//go:build integration

package repo_test

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/test/testutil"
)

// TestIntegrationListAccountHandlesValidationAndOverviewParity locks two things on
// real PostgreSQL:
//  1. READ-side dirty handles (non-digit LUOGU/NOWCODER, spaces, overlong) never
//     enter ListAccountHandles even though the row stays bound;
//  2. ListAccountHandles and /api/oj/sync-overview public_account share one source
//     and one rule: for every platform the non-null public_account equals the
//     exposed AccountHandle (or both are absent).
func TestIntegrationListAccountHandlesValidationAndOverviewParity(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI public account handle rule + overview parity")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	future := now.Add(24 * time.Hour)
	user := uuid.NewString()

	insertBoundAccount(t, ctx, pool, user, "CODEFORCES", "  Tourist  ")
	insertBoundAccount(t, ctx, pool, user, "NOWCODER", "nickname")
	insertBoundAccount(t, ctx, pool, user, "LEETCODE", "bad name")
	insertAuth := func(platform, account string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, account)
			VALUES ($1::uuid, $2::uuid, $3, 'ACTIVE', 'oj.sync', $4, $5)`,
			uuid.NewString(), user, platform, future, account); err != nil {
			t.Fatalf("insert plugin authorization %s: %v", platform, err)
		}
	}
	insertAuth("LUOGU", "123456")
	insertAuth("QOJ", "qoj user")
	insertAuth("ATCODER", "ato\tcoder")

	clk := clock.NewFixed(now)
	accounts := repo.NewAccountRepoWithClock(func(context.Context) ojirepo.DBTX { return pool }, clk)
	got, err := accounts.ListAccountHandles(ctx, user)
	if err != nil {
		t.Fatalf("ListAccountHandles: %v", err)
	}
	want := []app.AccountHandle{
		{Platform: "CODEFORCES", Username: "Tourist"},
		{Platform: "LUOGU", Username: "123456"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListAccountHandles = %v, want %v (invalid server/plugin dirty handles filtered)", got, want)
	}

	service := app.NewSyncOverviewService(repo.NewOverviewRepo(pool), nil, clk)
	view, err := service.Overview(ctx, authz.Principal{UserID: user, Role: authz.RoleStudent})
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	public := make(map[string]string)
	for _, row := range view.Items {
		if row.PublicAccount != nil {
			public[row.Platform] = *row.PublicAccount
		}
		switch row.Platform {
		case "NOWCODER", "LEETCODE":
			if !row.Bound || row.BindingState != "BOUND" || row.Account == nil || row.PublicAccount != nil {
				t.Fatalf("%s invalid server row = %+v, want bound with account summary and nil public_account", row.Platform, row)
			}
		case "QOJ", "ATCODER":
			if !row.Bound || row.BindingState != "BOUND" || row.PublicAccount != nil {
				t.Fatalf("%s invalid plugin row = %+v, want bound with nil public_account", row.Platform, row)
			}
		}
	}
	fromHandles := make(map[string]string, len(got))
	for _, handle := range got {
		fromHandles[handle.Platform] = handle.Username
	}
	if !maps.Equal(public, fromHandles) {
		t.Fatalf("overview public_account = %v, ListAccountHandles = %v; must be identical", public, fromHandles)
	}
	if len(public) != 2 || public["CODEFORCES"] != "Tourist" || public["LUOGU"] != "123456" {
		t.Fatalf("public_account map = %v, want CODEFORCES=Tourist LUOGU=123456", public)
	}
}
