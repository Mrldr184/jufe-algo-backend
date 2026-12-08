//go:build integration

package repo_test

// Real-PostgreSQL coverage for the TASK judging read port (08 §2.11-2):
//   * SolvedKeys sees ACs earned before a task was assigned and filters by
//     platform + key set;
//   * CountDistinctACInWindow uses a half-open [from, to) window, dedupes
//     (platform, problem_key), and never counts LEETCODE;
//   * both calls are batch reads and unknown users simply have no entry.
//
// Run:
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
//	  go test -p 1 -tags=integration ./internal/ojdata/internal/repo/ -run TaskJudge -v

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func insertSolvedRow(t *testing.T, pool *pgxpool.Pool, userID, platform, key string, firstAC time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
VALUES ($1::uuid, $2::text, $3::text, '', $4::timestamptz)`, userID, platform, key, firstAC)
	if err != nil {
		t.Fatalf("insert solved %s/%s: %v", platform, key, err)
	}
}

func insertSubmissionRow(t *testing.T, pool *pgxpool.Pool, userID, platform, externalID, key, verdict string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
INSERT INTO ojdata.submissions (id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at)
VALUES ($1::uuid, $2::uuid, $3::text, $4::text, $5::text, $6::text, $7::timestamptz)`,
		uuid.New(), userID, platform, externalID, key, verdict, at)
	if err != nil {
		t.Fatalf("insert submission %s/%s: %v", platform, externalID, err)
	}
}

func TestIntegrationTaskJudgeSolvedKeys(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	_, store, pool := newStack(t, now)
	ctx := context.Background()
	alice := newUser(t, pool)
	bob := newUser(t, pool)
	missing := uuid.NewString()

	// first_ac_at is deliberately long before "assignment": SolvedKeys has no time
	// filter, so pre-assignment ACs must be visible.
	beforeAssignment := now.Add(-30 * 24 * time.Hour)
	insertSolvedRow(t, pool, alice, "CODEFORCES", "1-A", beforeAssignment)
	insertSolvedRow(t, pool, alice, "CODEFORCES", "1-B", beforeAssignment.Add(time.Hour))
	insertSolvedRow(t, pool, alice, "ATCODER", "abc-100", beforeAssignment)
	insertSolvedRow(t, pool, bob, "CODEFORCES", "2-C", beforeAssignment)

	got, err := store.SolvedKeys(ctx, []string{alice, bob, missing}, "CODEFORCES",
		[]string{"1-A", "1-B", "2-C", "9-Z"})
	if err != nil {
		t.Fatalf("solved keys: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("unknown user must have no entry, got %v", got)
	}
	if !got[alice]["1-A"] || !got[alice]["1-B"] || got[alice]["2-C"] || got[alice]["9-Z"] {
		t.Fatalf("alice keys = %v", got[alice])
	}
	if len(got[bob]) != 1 || !got[bob]["2-C"] {
		t.Fatalf("bob keys = %v", got[bob])
	}

	atcoder, err := store.SolvedKeys(ctx, []string{alice}, "ATCODER", []string{"abc-100"})
	if err != nil {
		t.Fatalf("solved keys atcoder: %v", err)
	}
	if !atcoder[alice]["abc-100"] {
		t.Fatalf("platform filter dropped an AC: %v", atcoder)
	}

	empty, err := store.SolvedKeys(ctx, []string{missing}, "CODEFORCES", []string{"1-A"})
	if err != nil {
		t.Fatalf("solved keys unknown user: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("unknown user should be absent, got %v", empty)
	}
}

func TestIntegrationTaskJudgeCountDistinctACInWindow(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	_, store, pool := newStack(t, now)
	ctx := context.Background()
	alice := newUser(t, pool)
	bob := newUser(t, pool)
	missing := uuid.NewString()

	from := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)

	// Half-open window: from is inside, to and anything before from are outside.
	insertSubmissionRow(t, pool, alice, "CODEFORCES", "a1", "100-A", "AC", from)
	insertSubmissionRow(t, pool, alice, "CODEFORCES", "a2", "100-A", "AC", from.Add(time.Hour))
	insertSubmissionRow(t, pool, alice, "CODEFORCES", "a3", "100-B", "AC", to)
	insertSubmissionRow(t, pool, alice, "CODEFORCES", "a4", "100-C", "AC", to.Add(-time.Second))
	insertSubmissionRow(t, pool, alice, "CODEFORCES", "a5", "100-D", "AC", from.Add(-time.Second))
	insertSubmissionRow(t, pool, alice, "ATCODER", "a6", "abc-1", "AC", from.Add(2*time.Hour))
	// Fixture only: production ingest never writes LeetCode submissions, but the
	// SQL must exclude them even if a row exists (zero-fake-row does not rely on
	// the writer). 08 §2.11-2: LeetCode is not a COUNT option.
	insertSubmissionRow(t, pool, alice, "LEETCODE", "a7", "two-sum", "AC", from.Add(3*time.Hour))

	insertSubmissionRow(t, pool, bob, "CODEFORCES", "b1", "200-A", "WRONG_ANSWER", from.Add(time.Hour))
	insertSubmissionRow(t, pool, bob, "CODEFORCES", "b2", "200-B", "AC", from.Add(time.Hour))

	got, err := store.CountDistinctACInWindow(ctx, []string{alice, bob, missing}, from, to)
	if err != nil {
		t.Fatalf("count ac: %v", err)
	}
	// alice: 100-A (twice, one distinct) + 100-C + ATCODER abc-1 = 3.
	if got[alice] != 3 {
		t.Fatalf("alice distinct AC = %d, want 3 (%v)", got[alice], got)
	}
	if got[bob] != 1 {
		t.Fatalf("bob distinct AC = %d, want 1 (%v)", got[bob], got)
	}
	if _, ok := got[missing]; ok {
		t.Fatalf("unknown user must be absent: %v", got)
	}

	onlyMissing, err := store.CountDistinctACInWindow(ctx, []string{missing}, from, to)
	if err != nil {
		t.Fatalf("count ac unknown user: %v", err)
	}
	if len(onlyMissing) != 0 {
		t.Fatalf("unknown user should yield an empty map, got %v", onlyMissing)
	}
}
