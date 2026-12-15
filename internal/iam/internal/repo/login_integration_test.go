//go:build integration

package repo_test

// Real-PostgreSQL integration test for the W2-03 login path (task-31 §F).
//
// It proves the Argon2id round trip end to end: internal/adm/seed writes a hash with
// ADR-017 parameters, and the IAM login path verifies the very same password. A unit
// test with a fake verifier cannot catch hash-format/parameter drift, which is exactly
// the kind of regression that would lock every admin out.
//
// Run: go test -tags=integration ./internal/iam/internal/repo/ -run Integration -v
// Requires the jufe-pg container (127.0.0.1:55432). Creates and drops algo_test_*.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexedwards/argon2id"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/iam/internal/domain"
	"jufe-algo/internal/iam/internal/repo"
	"jufe-algo/test/testutil"
)

const (
	itUsername = "it_login_admin"
	itPassword = "integration-pass-1234" //gitleaks:allow（测试夹具，非真实凭据）
)

// TestIntegrationSeedAdminLogin is the required seed -> login round trip.
func TestIntegrationSeedAdminLogin(t *testing.T) {

	// L3 gate: this test needs a real PostgreSQL and must skip (with a visible reason)
	// when nobody opted in — PR CI provisions no database (《测试怎么做》).
	_ = testutil.RequirePostgres(t, "IAM login Argon2id round trip")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pool := integrationPool(t, ctx)
	defer pool.Close()

	// 1) Real seed writes the ADMIN row with an ADR-017 Argon2id hash.
	result, err := seed.Run(ctx, pool, seed.Params{
		Username: itUsername,
		Name:     "IT 登录管理员",
		Password: itPassword,
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	if !result.Created {
		t.Fatalf("seed did not create the admin (result=%+v)", result)
	}

	// 2) The login projection finds it by lower(username).
	users := repo.NewUserRepo(pool)
	user, err := users.FindForLogin(ctx, itUsername)
	if err != nil {
		t.Fatalf("find for login: %v", err)
	}
	if user.Status != domain.StatusActive {
		t.Fatalf("status = %q, want ACTIVE", user.Status)
	}
	if user.Role != domain.RoleAdmin {
		t.Fatalf("role = %q, want ADMIN", user.Role)
	}

	// 3) The seeded hash verifies the seeded password (the round trip).
	match, err := argon2id.ComparePasswordAndHash(itPassword, user.PasswordHash)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if !match {
		t.Fatal("seeded password must verify against the seeded hash")
	}
	wrong, err := argon2id.ComparePasswordAndHash("wrong-password-1234", user.PasswordHash)
	if err != nil {
		t.Fatalf("compare wrong: %v", err)
	}
	if wrong {
		t.Fatal("wrong password matched")
	}

	// 4) Username lookup is case-insensitive (unique index is on lower(username)).
	upper, err := users.FindForLogin(ctx, "IT_LOGIN_ADMIN")
	if err != nil {
		t.Fatalf("case-insensitive lookup: %v", err)
	}
	if upper.ID != user.ID {
		t.Fatalf("case-insensitive lookup returned %s, want %s", upper.ID, user.ID)
	}

	// 5) Soft delete hides the row from login (uniform credentials error).
	if _, err := pool.Exec(ctx, "UPDATE iam.users SET deleted_at = now() WHERE id = $1", result.UserID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, err := users.FindForLogin(ctx, itUsername); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("soft-deleted user must be rejected, got %v", err)
	}
}

// integrationPool creates a scratch database, applies the baseline migration and
// returns a pool. It never touches the shared evidence databases.
func integrationPool(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	migration := filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql")
	sqlBytes, err := os.ReadFile(migration)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := pool.Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return pool
}
