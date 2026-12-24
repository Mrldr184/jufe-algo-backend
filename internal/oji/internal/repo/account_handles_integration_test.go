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

// TestIntegrationListAccountHandles locks the public-profile projection: SERVER
// bindings from platform_accounts merge with the handle recorded on an effective
// plugin authorization, sorted by platform and exposing only platform+username.
// Legacy plugin rows in platform_accounts, pending/expired/revoked or blank grants,
// and unknown or invalid users never appear; revoke/unbind are visible on next read.
func TestIntegrationListAccountHandles(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI public account handles")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	accounts := repo.NewAccountRepo(func(context.Context) ojirepo.DBTX { return pool })

	now := time.Now().UTC()
	future := now.Add(24 * time.Hour)
	past := now.Add(-time.Second)
	revokedAt := now.Add(-time.Hour)
	insertAuth := func(userID, platform, status, account string, expiresAt, revoked *time.Time) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `
			INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, expires_at, revoked_at, account)
			VALUES ($1::uuid, $2::uuid, $3, $4, 'oj.sync', $5, $6, $7)`,
			id, userID, platform, status, expiresAt, revoked, account); err != nil {
			t.Fatalf("insert plugin authorization %s/%s: %v", platform, status, err)
		}
		return id
	}

	// 1) Active plugin handles merge with SERVER bindings; legacy plugin rows are ignored.
	user := uuid.NewString()
	insertBoundAccount(t, ctx, pool, user, "CODEFORCES", "Tourist")
	insertBoundAccount(t, ctx, pool, user, "ATCODER", "legacy_at")
	insertBoundAccount(t, ctx, pool, user, "LUOGU", "legacy_luogu")
	insertAuth(user, "ATCODER", "ACTIVE", "chokudai", &future, nil)
	insertAuth(user, "LUOGU", "ACTIVE", "123456", &future, nil)
	insertAuth(user, "QOJ", "ACTIVE", "qoj_expired", &past, nil)
	want := []app.AccountHandle{
		{Platform: "ATCODER", Username: "chokudai"},
		{Platform: "CODEFORCES", Username: "Tourist"},
		{Platform: "LUOGU", Username: "123456"},
	}
	got, err := accounts.ListAccountHandles(ctx, user)
	if err != nil {
		t.Fatalf("ListAccountHandles: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListAccountHandles = %v, want %v (server bindings + active plugin handles, sorted by platform)", got, want)
	}
	reads, err := app.NewReader(nil, accounts, accounts).ListAccountHandles(ctx, user)
	if err != nil || !slices.Equal(reads, want) {
		t.Fatalf("Reader.ListAccountHandles = (%v, %v), want %v", reads, err, want)
	}

	// 2) PENDING / REVOKED / blank-account grants stay hidden even when account is set.
	hidden := uuid.NewString()
	insertAuth(hidden, "QOJ", "PENDING", "pending_qoj", &future, nil)
	insertAuth(hidden, "LUOGU", "REVOKED", "revoked_luogu", &future, &revokedAt)
	insertAuth(hidden, "ATCODER", "ACTIVE", "", &future, nil)
	if got, err = accounts.ListAccountHandles(ctx, hidden); err != nil || len(got) != 0 {
		t.Fatalf("inactive/blank grants = (%v, %v), want none", got, err)
	}

	// 3) Duplicate ACTIVE rows (dirty data): the newest live representative wins.
	dup := uuid.NewString()
	olderID := insertAuth(dup, "LUOGU", "ACTIVE", "111111", &future, nil)
	if _, err := pool.Exec(ctx, `UPDATE oj.plugin_authorizations SET created_at = now() - interval '1 hour' WHERE id = $1::uuid`, olderID); err != nil {
		t.Fatalf("age older authorization: %v", err)
	}
	insertAuth(dup, "LUOGU", "ACTIVE", "222222", &future, nil)
	got, err = accounts.ListAccountHandles(ctx, dup)
	if err != nil || !slices.Equal(got, []app.AccountHandle{{Platform: "LUOGU", Username: "222222"}}) {
		t.Fatalf("duplicate active rows = (%v, %v), want newest LUOGU 222222", got, err)
	}

	// 4) Unknown or malformed user ids stay empty.
	for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
		got, err = accounts.ListAccountHandles(ctx, id)
		if err != nil || len(got) != 0 {
			t.Fatalf("ListAccountHandles(%q) = (%v, %v), want empty", id, got, err)
		}
	}

	// 5) Rebind, revoke and unbind are reflected on the next read (no cache).
	if _, err := pool.Exec(ctx, `UPDATE oj.platform_accounts SET username = 'TouristNew' WHERE user_id = $1::uuid AND platform = 'CODEFORCES'`, user); err != nil {
		t.Fatalf("rebind handle: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	afterRebind := []app.AccountHandle{
		{Platform: "ATCODER", Username: "chokudai"},
		{Platform: "CODEFORCES", Username: "TouristNew"},
		{Platform: "LUOGU", Username: "123456"},
	}
	if err != nil || !slices.Equal(got, afterRebind) {
		t.Fatalf("after rebind = (%v, %v), want %v", got, err, afterRebind)
	}
	if _, err := pool.Exec(ctx, `UPDATE oj.plugin_authorizations SET status = 'REVOKED', revoked_at = now() WHERE user_id = $1::uuid AND platform = 'LUOGU'`, user); err != nil {
		t.Fatalf("revoke plugin authorization: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	afterRevoke := []app.AccountHandle{
		{Platform: "ATCODER", Username: "chokudai"},
		{Platform: "CODEFORCES", Username: "TouristNew"},
	}
	if err != nil || !slices.Equal(got, afterRevoke) {
		t.Fatalf("after revoke = (%v, %v), want %v", got, err, afterRevoke)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM oj.platform_accounts WHERE user_id = $1::uuid AND platform = 'CODEFORCES'`, user); err != nil {
		t.Fatalf("unbind CF handle: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	if err != nil || !slices.Equal(got, []app.AccountHandle{{Platform: "ATCODER", Username: "chokudai"}}) {
		t.Fatalf("after unbind CF = (%v, %v), want only ATCODER", got, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM oj.plugin_authorizations WHERE user_id = $1::uuid AND platform = 'ATCODER'`, user); err != nil {
		t.Fatalf("unbind ATCODER authorization: %v", err)
	}
	got, err = accounts.ListAccountHandles(ctx, user)
	if err != nil || len(got) != 0 {
		t.Fatalf("after unbind all = (%v, %v), want empty", got, err)
	}
}
