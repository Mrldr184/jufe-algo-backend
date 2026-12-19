//go:build integration

package repo_test

// Real-PostgreSQL test for the matrix handle lookup: the batch query must return
// only the requested platform's bindings and skip malformed ids instead of failing
// the whole matrix page.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/test/testutil"
)

func TestIntegrationHandlesByUserIDs(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI matrix handles")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	u1, u2 := uuid.NewString(), uuid.NewString()
	insert := func(userID, platform, username string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
			VALUES ($1, $2, $3, $4, 1, now())`,
			uuid.New(), uuid.MustParse(userID), platform, username); err != nil {
			t.Fatalf("insert binding: %v", err)
		}
	}
	insert(u1, "ATCODER", "alice_at")
	insert(u1, "CODEFORCES", "alice_cf")
	insert(u2, "CODEFORCES", "bob_cf")

	accounts := repo.NewAccountRepo(func(context.Context) ojirepo.DBTX { return pool })
	handles, err := accounts.HandlesByUserIDs(ctx, "ATCODER", []string{u1, u2, "not-a-uuid"})
	if err != nil {
		t.Fatalf("HandlesByUserIDs: %v", err)
	}
	if len(handles) != 1 || handles[u1] != "alice_at" {
		t.Fatalf("handles = %v, want only u1 -> alice_at", handles)
	}
	handles, err = accounts.HandlesByUserIDs(ctx, "CODEFORCES", []string{u1, u2})
	if err != nil {
		t.Fatalf("HandlesByUserIDs(CF): %v", err)
	}
	if len(handles) != 2 || handles[u1] != "alice_cf" || handles[u2] != "bob_cf" {
		t.Fatalf("handles = %v, want both CodeForces bindings", handles)
	}
	empty, err := accounts.HandlesByUserIDs(ctx, "NOWCODER", []string{u1})
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty platform = %v/%v, want empty/nil", empty, err)
	}
	empty, err = accounts.HandlesByUserIDs(ctx, "ATCODER", nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty input = %v/%v, want empty/nil", empty, err)
	}
}

// TestIntegrationListAccountHandles locks the public-profile projection: ordered
// by platform, only platform+username, empty for unknown/invalid users, and reads
// the current table value after a rebind or unbind.
func TestIntegrationListAccountHandles(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI public account handles")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	accounts := repo.NewAccountRepo(func(context.Context) ojirepo.DBTX { return pool })

	user := uuid.NewString()
	insertBoundAccount(t, ctx, pool, user, "CODEFORCES", "Tourist")
	insertBoundAccount(t, ctx, pool, user, "ATCODER", "chokudai")
	want := []app.AccountHandle{
		{Platform: "ATCODER", Username: "chokudai"},
		{Platform: "CODEFORCES", Username: "Tourist"},
	}
	got, err := accounts.ListAccountHandles(ctx, user)
	if err != nil {
		t.Fatalf("ListAccountHandles: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListAccountHandles = %v, want %v (按 platform 排序，仅 platform+username)", got, want)
	}

	reads, err := app.NewReader(nil, accounts, accounts).ListAccountHandles(ctx, user)
	if err != nil || !slices.Equal(reads, want) {
		t.Fatalf("Reader.ListAccountHandles = (%v, %v), want %v", reads, err, want)
	}

	for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
		got, err = accounts.ListAccountHandles(ctx, id)
		if err != nil || len(got) != 0 {
			t.Fatalf("ListAccountHandles(%q) = (%v, %v), want empty", id, got, err)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE oj.platform_accounts SET username = 'TouristNew'
		WHERE user_id = $1::uuid AND platform = 'CODEFORCES'`, user); err != nil {
		t.Fatalf("rebind handle: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	if err != nil {
		t.Fatalf("ListAccountHandles after rebind: %v", err)
	}
	if got[1].Username != "TouristNew" {
		t.Fatalf("after rebind handle = %q, want TouristNew", got[1].Username)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM oj.platform_accounts WHERE user_id = $1::uuid AND platform = 'ATCODER'`, user); err != nil {
		t.Fatalf("unbind handle: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	if err != nil {
		t.Fatalf("ListAccountHandles after unbind: %v", err)
	}
	only := []app.AccountHandle{{Platform: "CODEFORCES", Username: "TouristNew"}}
	if !slices.Equal(got, only) {
		t.Fatalf("after unbind = %v, want %v", got, only)
	}
}
