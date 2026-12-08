//go:build integration

package repo_test

// OJD account-deletion purger (08 §2.18 / 06 W2-07): inside the caller's
// transaction, delete ALL OJD rows of one user, leave other users untouched, and
// stay idempotent.
//
// Run:
//   JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" //     go test -p 1 -tags=integration ./internal/ojdata/internal/repo/ -run UserDataPurger -v

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedUserOJDData inserts one row per OJD table plus a second platform for the
// five (user, platform) tables, so a full-user purge is distinguishable from the
// platform purge.
func seedUserOJDData(t *testing.T, pool *pgxpool.Pool, userID string) {
	t.Helper()
	ctx := context.Background()
	uid := uuid.MustParse(userID)
	contestID := uuid.New()
	if _, err := pool.Exec(ctx, `
INSERT INTO ojdata.contests (id, platform, external_contest_id, name, start_at, end_at)
VALUES ($1, 'CODEFORCES', $2, 'IT', now(), now())`, contestID, "uc-"+contestID.String()); err != nil {
		t.Fatalf("insert contest: %v", err)
	}
	type exec struct {
		sql  string
		args []any
	}
	statements := []exec{
		{`INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
VALUES ($1, $2, 'CODEFORCES', $3, '1-A', 'A', 'AC', 'Go', now())`,
			[]any{uuid.New(), uid, uuid.NewString()}},
		{`INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at)
VALUES ($1, $2, 'ATCODER', $3, 'abc-1', 'A', 'AC', 'Go', now())`,
			[]any{uuid.New(), uid, uuid.NewString()}},
		{`INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
VALUES ($1, 'CODEFORCES', '1-A', 'A', now())`, []any{uid}},
		{`INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
VALUES ($1, 'ATCODER', 'abc-1', 'A', now())`, []any{uid}},
		{`INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits)
VALUES ($1, 'CODEFORCES', 1, 1, 1)`, []any{uid}},
		{`INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits)
VALUES ($1, 'ATCODER', 1, 1, 1)`, []any{uid}},
		{`INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits)
VALUES ($1, 'CODEFORCES', current_date, 1)`, []any{uid}},
		{`INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits)
VALUES ($1, 'ATCODER', current_date, 1)`, []any{uid}},
		{`INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
VALUES ($1, $2, 1, 1, 1)`, []any{contestID, uid}},
		{`INSERT INTO ojdata.achievement_unlocks (user_id, achievement_key, unlocked_at)
VALUES ($1, 'it-ach', now())`, []any{uid}},
	}
	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("insert user data: %v", err)
		}
	}
}

// userOJDCounts counts the six tables the account-deletion purger owns.
func userOJDCounts(t *testing.T, pool *pgxpool.Pool, userID string) map[string]int {
	t.Helper()
	ctx := context.Background()
	uid := uuid.MustParse(userID)
	specs := map[string]string{
		"submissions":            "SELECT count(*) FROM ojdata.submissions WHERE user_id = $1",
		"solved_problems":        "SELECT count(*) FROM ojdata.solved_problems WHERE user_id = $1",
		"platform_stats":         "SELECT count(*) FROM ojdata.platform_stats WHERE user_id = $1",
		"platform_daily_stats":   "SELECT count(*) FROM ojdata.platform_daily_stats WHERE user_id = $1",
		"contest_participations": "SELECT count(*) FROM ojdata.contest_participations WHERE user_id = $1",
		"achievement_unlocks":    "SELECT count(*) FROM ojdata.achievement_unlocks WHERE user_id = $1",
	}
	counts := make(map[string]int, len(specs))
	for name, query := range specs {
		var n int
		if err := pool.QueryRow(ctx, query, uid).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		counts[name] = n
	}
	return counts
}

func seededUserOJDCounts() map[string]int {
	return map[string]int{
		"submissions": 2, "solved_problems": 2, "platform_stats": 2,
		"platform_daily_stats": 2, "contest_participations": 1, "achievement_unlocks": 1,
	}
}

func TestIntegrationUserDataPurgerScopeTxAndIdempotency(t *testing.T) {
	database, store, pool := newPurgeStack(t)
	ctx := context.Background()
	userA, userB := newUser(t, pool), newUser(t, pool)
	seedUserOJDData(t, pool, userA)
	seedUserOJDData(t, pool, userB)

	want := seededUserOJDCounts()
	if got := userOJDCounts(t, pool, userB); !reflect.DeepEqual(got, want) {
		t.Fatalf("user B fixture = %v, want %v", got, want)
	}

	// Production path: the purge runs inside IAM's deletion transaction.
	if err := database.WithTx(ctx, func(txCtx context.Context) error {
		return store.DeleteUserData(txCtx, userA)
	}); err != nil {
		t.Fatalf("purge user A: %v", err)
	}
	for table, n := range userOJDCounts(t, pool, userA) {
		if n != 0 {
			t.Fatalf("purged user A still has %s=%d", table, n)
		}
	}
	if got := userOJDCounts(t, pool, userB); !reflect.DeepEqual(got, want) {
		t.Fatalf("user B changed by A's purge: %v, want %v", got, want)
	}

	// Idempotent retry: deleting nothing is success.
	if err := database.WithTx(ctx, func(txCtx context.Context) error {
		return store.DeleteUserData(txCtx, userA)
	}); err != nil {
		t.Fatalf("second purge must be a no-op, got %v", err)
	}

	// Caller-transaction contract: an outer rollback restores every row.
	seedUserOJDData(t, pool, userA)
	sentinel := errors.New("force rollback")
	err := database.WithTx(ctx, func(txCtx context.Context) error {
		if err := store.DeleteUserData(txCtx, userA); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("rollback tx error = %v, want sentinel", err)
	}
	if got := userOJDCounts(t, pool, userA); !reflect.DeepEqual(got, want) {
		t.Fatalf("rollback did not restore user A: %v, want %v", got, want)
	}
}
