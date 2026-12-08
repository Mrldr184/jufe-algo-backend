//go:build integration

package repo_test

// OJD PlatformDataPurger integration test (OJI unbind, 08 §2.6-3).
//
// Run:
//   JUFE_TEST_POSTGRES_DSN="postgres://postgres:dev@127.0.0.1:55432/postgres?sslmode=disable" \
//     go test -tags=integration ./internal/ojdata/internal/repo/ -run Purger -v

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

func newPurgeStack(t *testing.T) (*db.DB, *repo.Repo, *pgxpool.Pool) {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJD platform purge")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	dsn := testutil.NewTestDatabase(t)
	migration := filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql")
	sqlBytes, err := os.ReadFile(migration)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(database.Close)
	if _, err := database.Pool().Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	return database, repo.New(database.Pool()), database.Pool()
}

func insertPurgeFixtures(t *testing.T, pool *pgxpool.Pool, userID, platform string) {
	t.Helper()
	ctx := context.Background()
	uid := uuid.MustParse(userID)
	contestID := uuid.New()
	if _, err := pool.Exec(ctx, "INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at) VALUES ($1, $2, $3, 'IT', now(), now())",
		contestID, platform, "it-"+contestID.String()); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	type upsert struct {
		sql  string
		args []any
	}
	upserts := []upsert{
		{"INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at) VALUES ($1, $2, $3, $4, '1-A', 'A', 'AC', 'Go', now())",
			[]any{uuid.New(), uid, platform, uuid.NewString()}},
		{"INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at) VALUES ($1, $2, '1-A', 'A', now())",
			[]any{uid, platform}},
		{"INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits) VALUES ($1, $2, 1, 1, 1)",
			[]any{uid, platform}},
		{"INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits) VALUES ($1, $2, current_date, 1)",
			[]any{uid, platform}},
	}
	for _, u := range upserts {
		if _, err := pool.Exec(ctx, u.sql, u.args...); err != nil {
			t.Fatalf("insert fixture: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count) VALUES ($1, $2, 1, 1, 1)",
		contestID, uid); err != nil {
		t.Fatalf("insert participation: %v", err)
	}
}

func purgeCounts(t *testing.T, pool *pgxpool.Pool, userID, platform string) map[string]int {
	t.Helper()
	ctx := context.Background()
	uid := uuid.MustParse(userID)
	queries := map[string]string{
		"submissions":    "SELECT count(*) FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
		"solved":         "SELECT count(*) FROM ojdata.solved_problems WHERE user_id = $1 AND platform = $2",
		"stats":          "SELECT count(*) FROM ojdata.platform_stats WHERE user_id = $1 AND platform = $2",
		"daily":          "SELECT count(*) FROM ojdata.platform_daily_stats WHERE user_id = $1 AND platform = $2",
		"participations": "SELECT count(*) FROM ojdata.contest_participations p JOIN ojdata.contests c ON c.id = p.contest_id WHERE p.user_id = $1 AND c.platform = $2",
	}
	counts := map[string]int{}
	for name, query := range queries {
		var n int
		if err := pool.QueryRow(ctx, query, uid, platform).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

func TestIntegrationPurgerScopeAndIdempotency(t *testing.T) {
	database, store, pool := newPurgeStack(t)
	u1, u2 := newUser(t, pool), newUser(t, pool)
	insertPurgeFixtures(t, pool, u1, "CODEFORCES")
	insertPurgeFixtures(t, pool, u1, "ATCODER")
	insertPurgeFixtures(t, pool, u2, "CODEFORCES")
	insertPurgeFixtures(t, pool, u2, "ATCODER")

	// Production path: purge inside the caller's transaction.
	if err := database.WithTx(context.Background(), func(ctx context.Context) error {
		return store.PurgePlatformData(ctx, u1, "CODEFORCES")
	}); err != nil {
		t.Fatalf("purge: %v", err)
	}
	for name, n := range purgeCounts(t, pool, u1, "CODEFORCES") {
		if n != 0 {
			t.Fatalf("purged u1/CODEFORCES still has %s=%d", name, n)
		}
	}
	for name, n := range purgeCounts(t, pool, u1, "ATCODER") {
		if n != 1 {
			t.Fatalf("u1/ATCODER %s=%d, want 1 (other platform untouched)", name, n)
		}
	}
	for name, n := range purgeCounts(t, pool, u2, "CODEFORCES") {
		if n != 1 {
			t.Fatalf("u2/CODEFORCES %s=%d, want 1 (other user untouched)", name, n)
		}
	}
	// Idempotent re-run.
	if err := database.WithTx(context.Background(), func(ctx context.Context) error {
		return store.PurgePlatformData(ctx, u1, "CODEFORCES")
	}); err != nil {
		t.Fatalf("second purge must be a no-op, got %v", err)
	}
}
