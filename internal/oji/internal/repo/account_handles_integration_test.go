//go:build integration

package repo_test

// Real-PostgreSQL test for the matrix handle lookup: the batch query must return
// only the requested platform's bindings and skip malformed ids instead of failing
// the whole matrix page.

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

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
