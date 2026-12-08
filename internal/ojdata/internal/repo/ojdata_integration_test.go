//go:build integration

package repo_test

// Real-PostgreSQL integration tests for the OJD write/read path.
//
// Run:
//
//	JUFE_TEST_POSTGRES_DSN="postgres://postgres:dev@127.0.0.1:55432/postgres?sslmode=disable" \
//	  go test -tags=integration ./internal/ojdata/internal/repo/ -run Integration -v
//
// PR CI provisions no database, so the build tag keeps this out of the PR gate.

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

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

type itClock struct{ now time.Time }

func (c itClock) Now() time.Time { return c.now }

type itIDs struct{}

func (itIDs) NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// newStack boots a throwaway database, applies the baseline migration and wires
// the real db.DB transaction facade into the ingest use case.
func newStack(t *testing.T, now time.Time) (*app.IngestService, *repo.Repo, *pgxpool.Pool) {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJD ingest idempotency / zero-fake-row")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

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
	store := repo.New(database.Pool())
	ingest := app.NewIngestService(store, database, itClock{now: now}, itIDs{})
	return ingest, store, database.Pool()
}

func newUser(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	username := "it_ojd_" + id.String()[:8]
	if _, err := pool.Exec(ctx, `INSERT INTO iam.users (id, username, name, role, status, password_hash)
VALUES ($1, $2, 'IT', 'STUDENT', 'ACTIVE', 'x')`, id, username); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id.String()
}

func countRows(t *testing.T, pool *pgxpool.Pool, table, userID string) int {
	t.Helper()
	var count int
	query := "SELECT count(*) FROM ojdata." + table + " WHERE user_id = $1::uuid"
	if err := pool.QueryRow(context.Background(), query, userID).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

func statsSnapshot(t *testing.T, store *repo.Repo, userID string) map[string]app.PlatformStatRow {
	t.Helper()
	rows, err := store.PlatformStats(context.Background(), userID)
	if err != nil {
		t.Fatalf("platform stats: %v", err)
	}
	out := make(map[string]app.PlatformStatRow, len(rows))
	for _, row := range rows {
		out[row.Platform] = row
	}
	return out
}

// submissionsBatch builds a deterministic batch for CodeForces.
func submissionsBatch() []app.NewSubmission {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	return []app.NewSubmission{
		{Platform: "CodeForces", ExternalSubmitID: "1001", ProblemKey: "1679-B", ProblemName: "B",
			Verdict: "AC", Language: "Go", SubmittedAt: at},
		{Platform: "CodeForces", ExternalSubmitID: "1002", ProblemKey: "1679-B", ProblemName: "B",
			Verdict: "WRONG_ANSWER", Language: "Go", SubmittedAt: at.Add(time.Minute)},
		{Platform: "CodeForces", ExternalSubmitID: "1003", ProblemKey: "1679-A", ProblemName: "A",
			Verdict: "AC", Language: "Go", SubmittedAt: at.Add(2 * time.Minute)},
	}
}

// TestIntegrationIngestIsIdempotent proves "twice == once" for rows and totals.
func TestIntegrationIngestIsIdempotent(t *testing.T) {
	ingest, store, pool := newStack(t, time.Date(2026, 1, 1, 12, 0, 0, 0, domain.Shanghai))
	ctx := context.Background()
	userID := newUser(t, pool)
	batch := app.IngestInput{UserID: userID, Platform: "CodeForces",
		FullHistory: true, Submissions: submissionsBatch()}

	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	firstStats := statsSnapshot(t, store, userID)
	firstSubs, firstSolved := countRows(t, pool, "submissions", userID), countRows(t, pool, "solved_problems", userID)

	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("second ingest (replay): %v", err)
	}
	secondStats := statsSnapshot(t, store, userID)
	if firstSubs != countRows(t, pool, "submissions", userID) {
		t.Fatalf("replay changed submissions rows: %d -> %d", firstSubs, countRows(t, pool, "submissions", userID))
	}
	if firstSolved != countRows(t, pool, "solved_problems", userID) {
		t.Fatalf("replay changed solved rows: %d -> %d", firstSolved, countRows(t, pool, "solved_problems", userID))
	}
	if firstSubs != 3 || firstSolved != 2 {
		t.Fatalf("unexpected first-run rows: submissions=%d solved=%d", firstSubs, firstSolved)
	}
	first, second := firstStats["CODEFORCES"], secondStats["CODEFORCES"]
	if second.TotalSubmits != first.TotalSubmits || second.ACSubmits != first.ACSubmits || second.TotalAC != first.TotalAC {
		t.Fatalf("replay changed stats: first=%+v second=%+v", first, second)
	}
	if second.TotalSubmits != 3 || second.ACSubmits != 2 || second.TotalAC != 2 {
		t.Fatalf("unexpected stats: %+v", second)
	}
}

// TestIntegrationLeetCodeWritesNoFakeRows proves the zero-fake-row rule.
func TestIntegrationLeetCodeWritesNoFakeRows(t *testing.T) {
	ingest, store, pool := newStack(t, time.Date(2026, 1, 1, 12, 0, 0, 0, domain.Shanghai))
	ctx := context.Background()
	userID := newUser(t, pool)
	// Even if a caller supplies submission rows, LeetCode must never persist them.
	batch := app.IngestInput{UserID: userID, Platform: "LEETCODE", FullHistory: true,
		Submissions: submissionsBatch(),
		Aggregate:   &app.AggregateStat{Platform: "LEETCODE", TotalAC: 120, TotalSubmits: 300, ACSubmits: 120},
		Daily:       []app.DailyStat{{Platform: "LEETCODE", Date: time.Date(2026, 1, 1, 0, 0, 0, 0, domain.Shanghai), Submits: 7}},
	}
	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if subs := countRows(t, pool, "submissions", userID); subs != 0 {
		t.Fatalf("LeetCode wrote %d synthetic submission rows; must be 0", subs)
	}
	if solved := countRows(t, pool, "solved_problems", userID); solved != 0 {
		t.Fatalf("LeetCode wrote %d synthetic solved rows; must be 0", solved)
	}
	stats := statsSnapshot(t, store, userID)["LEETCODE"]
	if stats.TotalAC != 120 || stats.TotalSubmits != 300 {
		t.Fatalf("aggregate not applied: %+v", stats)
	}
}

// TestIntegrationAggregateUsesGreatest proves GREATEST prevents double counting
// and never lets a stale/lower payload shrink the stored totals.
func TestIntegrationAggregateUsesGreatest(t *testing.T) {
	ingest, store, pool := newStack(t, time.Date(2026, 1, 1, 12, 0, 0, 0, domain.Shanghai))
	ctx := context.Background()
	userID := newUser(t, pool)
	base := app.IngestInput{UserID: userID, Platform: "LEETCODE"}

	run := func(totalAC, totalSubmits int64) app.PlatformStatRow {
		batch := base
		batch.Aggregate = &app.AggregateStat{Platform: "LEETCODE", TotalAC: totalAC,
			TotalSubmits: totalSubmits, ACSubmits: totalAC}
		if _, err := ingest.Ingest(ctx, batch); err != nil {
			t.Fatalf("ingest: %v", err)
		}
		return statsSnapshot(t, store, userID)["LEETCODE"]
	}

	if got := run(100, 300); got.TotalAC != 100 {
		t.Fatalf("first total_ac = %d", got.TotalAC)
	}
	if got := run(80, 250); got.TotalAC != 100 || got.TotalSubmits != 300 {
		t.Fatalf("GREATEST failed on lower replay: %+v", got)
	}
	if got := run(140, 350); got.TotalAC != 140 || got.TotalSubmits != 350 {
		t.Fatalf("GREATEST failed on growth: %+v", got)
	}
}

// TestIntegrationShanghaiWeekBoundary covers the Monday 00:00 +08:00 boundary and
// the cross-year week (2026-01-01 is Thursday -> week starts 2025-12-29).
func TestIntegrationShanghaiWeekBoundary(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, domain.Shanghai) // Thursday noon
	ingest, store, pool := newStack(t, now)
	ctx := context.Background()
	userID := newUser(t, pool)

	weekAC := time.Date(2025, 12, 29, 0, 30, 0, 0, domain.Shanghai).UTC()      // Monday, inside week
	prevSunday := time.Date(2025, 12, 28, 23, 30, 0, 0, domain.Shanghai).UTC() // Sunday, previous week
	batch := app.IngestInput{UserID: userID, Platform: "CodeForces", FullHistory: true,
		Submissions: []app.NewSubmission{
			{Platform: "CodeForces", ExternalSubmitID: "w1", ProblemKey: "1-A", Verdict: "AC", SubmittedAt: weekAC},
			{Platform: "CodeForces", ExternalSubmitID: "w2", ProblemKey: "2-A", Verdict: "AC", SubmittedAt: prevSunday},
		}}
	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	from, to := domain.StartOfPeriod("WEEK", now)
	ac, err := store.CountPeriodAC(ctx, userID, from, to)
	if err != nil {
		t.Fatalf("count week ac: %v", err)
	}
	if ac != 1 {
		t.Fatalf("week ac = %d, want 1 (cross-year Monday boundary)", ac)
	}
	days, err := store.AggregateSubmitDays(ctx, userID,
		domain.StartOfDay(2025, 12, 28), weekAC.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("aggregate days: %v", err)
	}
	if days["2025-12-29"] != 1 || days["2025-12-28"] != 1 {
		t.Fatalf("Shanghai day attribution wrong: %v", days)
	}
}
