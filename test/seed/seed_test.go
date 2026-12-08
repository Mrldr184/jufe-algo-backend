package seed_test

// A2 — internal/adm/seed coverage (task-29 A2). This is the one production path that
// creates an ADMIN, and it holds the only Argon2id parameters in the system; a silent
// regression here would ship weak password hashes.
//
// Spec: ADR-017（Argon2id m=64MiB,t=3,p=2,salt16,key32；密码 10..128）、
// 08 §2.3-2（seed 可重复执行、已有则跳过）、06 W1-B19（serve 不建账号）。

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/argon2id"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/test/testutil"
)

const goodPassword = "correct-horse-battery-staple-2026" //gitleaks:allow（测试夹具，非真实凭据）

// newSeededPool returns a pool on a migrated throwaway database.
func migratedPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	bin := testutil.Binary(t)
	testutil.MigrateDatabase(t, bin, testutil.ModuleRoot(t), dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool, dsn
}

// phcParams extracts the m/t/p tuple from a PHC string.
var phcPattern = regexp.MustCompile(`^\$argon2id\$v=(\d+)\$m=(\d+),t=(\d+),p=(\d+)\$([A-Za-z0-9+/=]+)\$([A-Za-z0-9+/=]+)$`)

// TestSeedHashesPasswordWithADR017Params covers A2①: the stored hash verifies with the
// official library and its PHC parameters equal the ADR-017 values exactly.
func TestSeedHashesPasswordWithADR017Params(t *testing.T) {
	pool, _ := migratedPool(t)
	ctx := context.Background()

	result, err := seed.Run(ctx, pool, seed.Params{
		Username: "jufe_admin",
		Name:     "管理员",
		Password: goodPassword,
	})
	if err != nil {
		t.Fatalf("seed.Run: %v", err)
	}
	if !result.Created {
		t.Fatalf("first seed run must create the ADMIN, got Created=false")
	}

	var storedHash string
	if err := pool.QueryRow(ctx, "SELECT password_hash FROM iam.users WHERE username = $1", "jufe_admin").Scan(&storedHash); err != nil {
		t.Fatalf("read password_hash: %v", err)
	}

	matches := phcPattern.FindStringSubmatch(storedHash)
	if matches == nil {
		t.Fatalf("password_hash is not a PHC argon2id string: %q (ADR-017 requires PHC)", storedHash)
	}
	if matches[1] != "19" {
		t.Fatalf("argon2 version = %s, want 19", matches[1])
	}
	if matches[2] != "65536" {
		t.Errorf("memory m = %s KiB, want 65536 (64 MiB per ADR-017)", matches[2])
	}
	if matches[3] != "3" {
		t.Errorf("iterations t = %s, want 3 (ADR-017)", matches[3])
	}
	if matches[4] != "2" {
		t.Errorf("parallelism p = %s, want 2 (ADR-017)", matches[4])
	}

	ok, err := argon2id.ComparePasswordAndHash(goodPassword, storedHash)
	if err != nil {
		t.Fatalf("ComparePasswordAndHash: %v", err)
	}
	if !ok {
		t.Fatalf("stored hash does not verify the seeded password")
	}
	wrong, err := argon2id.ComparePasswordAndHash(goodPassword+"x", storedHash)
	if err != nil {
		t.Fatalf("ComparePasswordAndHash (wrong): %v", err)
	}
	if wrong {
		t.Fatalf("stored hash accepted a wrong password")
	}
	// The plaintext must never be stored or logged anywhere in the row.
	if strings.Contains(storedHash, goodPassword) {
		t.Fatalf("password_hash contains the plaintext password")
	}

	// The created row must be an active ADMIN (08 §2.3-2).
	var role, status string
	var isTest bool
	if err := pool.QueryRow(ctx, "SELECT role, status, is_test FROM iam.users WHERE username = $1", "jufe_admin").
		Scan(&role, &status, &isTest); err != nil {
		t.Fatalf("read role/status: %v", err)
	}
	if role != "ADMIN" {
		t.Fatalf("role = %q, want ADMIN", role)
	}
	if status != "ACTIVE" {
		t.Fatalf("status = %q, want ACTIVE", status)
	}
	if isTest {
		t.Fatalf("seeded ADMIN must not be a test account")
	}
}

// TestSeedIsIdempotent covers A2②: a second run reports the existing ADMIN and does
// not create a duplicate row.
func TestSeedIsIdempotent(t *testing.T) {
	pool, _ := migratedPool(t)
	ctx := context.Background()
	params := seed.Params{Username: "jufe_admin", Name: "管理员", Password: goodPassword}

	first, err := seed.Run(ctx, pool, params)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if !first.Created {
		t.Fatalf("first Run must create")
	}
	second, err := seed.Run(ctx, pool, params)
	if err != nil {
		t.Fatalf("second Run must succeed (idempotent), got error: %v", err)
	}
	if second.Created {
		t.Fatalf("second Run reported Created=true; seed must be idempotent")
	}
	if second.UserID != first.UserID {
		t.Fatalf("second Run returned a different user id (%s vs %s); it created a duplicate", second.UserID, first.UserID)
	}

	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM iam.users WHERE lower(username) = lower($1) AND deleted_at IS NULL", "jufe_admin").Scan(&count); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 1 {
		t.Fatalf("ADMIN rows = %d, want exactly 1 after two runs", count)
	}

	// A third run with a different password must not rewrite the existing hash:
	// seed is a bootstrap, not a password reset path.
	var before string
	if err := pool.QueryRow(ctx, "SELECT password_hash FROM iam.users WHERE username = $1", "jufe_admin").Scan(&before); err != nil {
		t.Fatalf("read hash: %v", err)
	}
	third := params
	third.Password = "another-very-long-password-2026"
	if _, err := seed.Run(ctx, pool, third); err != nil {
		t.Fatalf("third Run: %v", err)
	}
	var after string
	if err := pool.QueryRow(ctx, "SELECT password_hash FROM iam.users WHERE username = $1", "jufe_admin").Scan(&after); err != nil {
		t.Fatalf("read hash: %v", err)
	}
	if after != before {
		t.Fatalf("seed rewrote the existing password hash; it must not (08 §2.3-2)")
	}
}

// TestSeedRejectsInvalidParams covers A2③: the policy inputs fail with actionable errors
// and never create a row.
func TestSeedRejectsInvalidParams(t *testing.T) {
	pool, _ := migratedPool(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		params seed.Params
		want   string
	}{
		{"empty password", seed.Params{Username: "jufe_admin", Name: "管理员", Password: ""}, "password"},
		{"too short", seed.Params{Username: "jufe_admin", Name: "管理员", Password: "short"}, "password"},
		{"too long", seed.Params{Username: "jufe_admin", Name: "管理员", Password: strings.Repeat("a", 129)}, "password"},
		{"bad username", seed.Params{Username: "admin user", Name: "管理员", Password: goodPassword}, "username"},
		{"empty username", seed.Params{Username: "", Name: "管理员", Password: goodPassword}, "username"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := seed.Run(ctx, pool, tc.params)
			if err == nil {
				t.Fatalf("seed.Run accepted invalid params %+v", tc.params)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}

	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM iam.users").Scan(&count); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 0 {
		t.Fatalf("invalid seeds created %d user row(s); none may be written", count)
	}
}

// TestSeedRejectsNilPool covers the defensive branch: a nil pool is a programming
// error and must be reported instead of panicking.
func TestSeedRejectsNilPool(t *testing.T) {
	if _, err := seed.Run(context.Background(), nil, seed.Params{Username: "jufe_admin", Name: "管理员", Password: goodPassword}); err == nil {
		t.Fatalf("seed.Run with a nil pool returned nil error")
	}
}

// TestHasAdminMatchesSeed covers the serve-side probe used by requireAdmin.
func TestHasAdminMatchesSeed(t *testing.T) {
	pool, _ := migratedPool(t)
	ctx := context.Background()

	has, err := seed.HasAdmin(ctx, pool)
	if err != nil {
		t.Fatalf("HasAdmin: %v", err)
	}
	if has {
		t.Fatalf("HasAdmin = true on a fresh database")
	}
	if _, err := seed.Run(ctx, pool, seed.Params{Username: "jufe_admin", Name: "管理员", Password: goodPassword}); err != nil {
		t.Fatalf("seed.Run: %v", err)
	}
	has, err = seed.HasAdmin(ctx, pool)
	if err != nil {
		t.Fatalf("HasAdmin after seed: %v", err)
	}
	if !has {
		t.Fatalf("HasAdmin = false right after seeding an ADMIN")
	}
}
