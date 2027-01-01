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

func (c itClock) Now() time.Time                  { return c.now }
func (c itClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type itIDs struct{}

func (itIDs) New() (uuid.UUID, error) {
	return uuid.NewV7()
}

// newStack boots a throwaway database, applies the full migration chain (00005
// drops the derived tables and creates platform_snapshots + the two views) and
// wires the real db.DB transaction facade into the ingest use case.
func newStack(t *testing.T, now time.Time) (*app.IngestService, *repo.Repo, *pgxpool.Pool) {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJD ingest idempotency / zero-fake-row")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(database.Close)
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
	firstSubs, firstSolved := countRows(t, pool, "submissions", userID), countRows(t, pool, "v_solved_problems", userID)

	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("second ingest (replay): %v", err)
	}
	secondStats := statsSnapshot(t, store, userID)
	if firstSubs != countRows(t, pool, "submissions", userID) {
		t.Fatalf("replay changed submissions rows: %d -> %d", firstSubs, countRows(t, pool, "submissions", userID))
	}
	if firstSolved != countRows(t, pool, "v_solved_problems", userID) {
		t.Fatalf("replay changed solved rows: %d -> %d", firstSolved, countRows(t, pool, "v_solved_problems", userID))
	}
	if firstSubs != 3 || firstSolved != 2 {
		t.Fatalf("unexpected first-run rows: submissions=%d solved=%d", firstSubs, firstSolved)
	}
	first, second := firstStats["CODEFORCES"], secondStats["CODEFORCES"]
	if second.Submits != first.Submits || second.ACSubmits != first.ACSubmits || second.Solved != first.Solved {
		t.Fatalf("replay changed stats: first=%+v second=%+v", first, second)
	}
	if second.Submits != 3 || second.ACSubmits != 2 || second.Solved != 2 {
		t.Fatalf("unexpected stats: %+v", second)
	}
}

// TestIntegrationIngestCorrectsJudgingVerdict covers 《数据从哪里来》 的条件 upsert：
// 抓到时还在评测的行以 UNKNOWN 立即入库（用户看得到、三数暂不计 AC）；平台判完后同一
// 唯一键被改正为真实 verdict，不新增重复行；已是终态的行不会被后续 payload（抖动、
// 重放、再抓到的 pending）覆盖。
func TestIntegrationIngestCorrectsJudgingVerdict(t *testing.T) {
	ingest, store, pool := newStack(t, time.Date(2026, 1, 1, 12, 0, 0, 0, domain.Shanghai))
	ctx := context.Background()
	userID := newUser(t, pool)
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	run := func(verdict string) {
		_, err := ingest.Ingest(ctx, app.IngestInput{UserID: userID, Platform: "CodeForces",
			FullHistory: true, Submissions: []app.NewSubmission{{Platform: "CodeForces",
				ExternalSubmitID: "judging-1", ProblemKey: "1679-B", ProblemName: "B. Stone Age",
				Verdict: verdict, Language: "Go", SubmittedAt: at}}})
		if err != nil {
			t.Fatalf("ingest(%q): %v", verdict, err)
		}
	}
	verdictOf := func() string {
		var verdict string
		if err := pool.QueryRow(ctx, `SELECT verdict FROM ojdata.submissions WHERE user_id = $1::uuid`,
			userID).Scan(&verdict); err != nil {
			t.Fatalf("read verdict: %v", err)
		}
		return verdict
	}
	codeforcesTotals := func() app.PlatformStatRow {
		return statsSnapshot(t, store, userID)["CODEFORCES"]
	}

	// 1) 评测中：立即入库并显示 UNKNOWN；提交数计入，AC / 已解决不计。
	run("TESTING")
	if got := countRows(t, pool, "submissions", userID); got != 1 {
		t.Fatalf("submissions rows = %d, want 1（评测中也要立即可见）", got)
	}
	if got := verdictOf(); got != "UNKNOWN" {
		t.Fatalf("verdict = %q, want UNKNOWN", got)
	}
	if totals := codeforcesTotals(); totals.Submits != 1 || totals.ACSubmits != 0 || totals.Solved != 0 {
		t.Fatalf("totals = %+v, want 1 submit / 0 AC / 0 solved（UNKNOWN 不计 AC）", totals)
	}

	// 2) 判完：同一唯一键改正为 AC，行数不变。
	run("OK")
	if got := countRows(t, pool, "submissions", userID); got != 1 {
		t.Fatalf("submissions rows = %d, want 1（改正旧行，不是新增重复）", got)
	}
	if got := verdictOf(); got != "AC" {
		t.Fatalf("verdict = %q, want AC", got)
	}
	if totals := codeforcesTotals(); totals.Submits != 1 || totals.ACSubmits != 1 || totals.Solved != 1 {
		t.Fatalf("totals = %+v, want 1/1/1（改正后计入三数）", totals)
	}

	// 3) 已是终态：后续抓到的其它 verdict 不得覆盖（首写终态优先）。
	run("WRONG_ANSWER")
	if got := verdictOf(); got != "AC" {
		t.Fatalf("verdict = %q, want AC（终态永不被覆盖）", got)
	}

	// 4) 重放 pending 不把终态降级回 UNKNOWN。
	run("TESTING")
	if got := verdictOf(); got != "AC" {
		t.Fatalf("verdict = %q, want AC（pending 不得覆盖终态）", got)
	}
	if got := countRows(t, pool, "submissions", userID); got != 1 {
		t.Fatalf("submissions rows = %d, want 1（重放幂等）", got)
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
	}
	if _, err := ingest.Ingest(ctx, batch); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if subs := countRows(t, pool, "submissions", userID); subs != 0 {
		t.Fatalf("LeetCode wrote %d synthetic submission rows; must be 0", subs)
	}
	if solved := countRows(t, pool, "v_solved_problems", userID); solved != 0 {
		t.Fatalf("LeetCode wrote %d synthetic solved rows; must be 0", solved)
	}
	stats := statsSnapshot(t, store, userID)["LEETCODE"]
	if stats.Solved != 120 || stats.Submits != 300 {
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

	if got := run(100, 300); got.Solved != 100 {
		t.Fatalf("first total_ac = %d", got.Solved)
	}
	if got := run(80, 250); got.Solved != 100 || got.Submits != 300 {
		t.Fatalf("GREATEST failed on lower replay: %+v", got)
	}
	if got := run(140, 350); got.Solved != 140 || got.Submits != 350 {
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
	totals, err := store.PeriodTotals(ctx, userID, from, to)
	if err != nil {
		t.Fatalf("count week ac: %v", err)
	}
	if ac := totals.Solved; ac != 1 {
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
