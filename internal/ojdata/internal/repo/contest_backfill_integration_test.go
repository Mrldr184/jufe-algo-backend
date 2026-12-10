//go:build integration

package repo_test

// Contest backfill integration: the calendar is projected into contests, contests
// missing from the calendar are inferred from submissions, and every stored contest
// gets participation rows aggregated from the real submissions (08 §2.16).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
)

func TestIntegrationContestBackfillCalendarAndSubmissions(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	_, store, pool, database := newStackWithDB(t, now)
	ctx := context.Background()

	// Calendar rows: one contest that also has submissions, one that never will.
	cfStart := now.Add(-72 * time.Hour)
	cfEnd := cfStart.Add(2 * time.Hour)
	itInsertCalendar(t, pool, "CODEFORCES", "1900", "Codeforces Round 1900",
		"https://codeforces.com/contest/1900", cfStart, cfEnd)
	atStart := now.Add(-48 * time.Hour)
	atEnd := atStart.Add(100 * time.Minute)
	itInsertCalendar(t, pool, "ATCODER", "abc999", "AtCoder Beginner Contest 999",
		"https://atcoder.jp/contests/abc999", atStart, atEnd)

	// A contest already stored by another writer: inference must never overwrite it.
	at380Start := now.Add(-24 * time.Hour)
	itInsertContest(t, pool, "ATCODER", "abc380", "AtCoder Beginner Contest 380",
		at380Start, at380Start.Add(100*time.Minute))

	userA := uuid.New().String()
	userB := uuid.New().String()

	// CF 1900: user A submits 4 problems (3 AC), user B 1 problem.
	itInsertSubmission(t, pool, userA, "CODEFORCES", "s1", "1900-A", "AC", cfStart.Add(10*time.Minute), "1900")
	itInsertSubmission(t, pool, userA, "CODEFORCES", "s2", "1900-B", "WRONG_ANSWER", cfStart.Add(20*time.Minute), "1900")
	itInsertSubmission(t, pool, userA, "CODEFORCES", "s3", "1900-B", "AC", cfStart.Add(30*time.Minute), "1900")
	itInsertSubmission(t, pool, userA, "CODEFORCES", "s4", "1900-C", "AC", cfStart.Add(40*time.Minute), "1900")
	itInsertSubmission(t, pool, userA, "CODEFORCES", "s4b", "1900-D", "WRONG_ANSWER", cfStart.Add(45*time.Minute), "1900")
	itInsertSubmission(t, pool, userB, "CODEFORCES", "s5", "1900-A", "AC", cfStart.Add(50*time.Minute), "1900")
	// AT abc380 already stored: only the participation rows are derived.
	itInsertSubmission(t, pool, userA, "ATCODER", "s6", "abc380_a", "AC", at380Start.Add(5*time.Minute), "abc380")
	itInsertSubmission(t, pool, userA, "ATCODER", "s7", "abc380_b", "WRONG_ANSWER", at380Start.Add(6*time.Minute), "abc380")
	// NowCoder 555 has no calendar row and no stored contest: full inference.
	ncStart := now.Add(-30 * time.Hour)
	itInsertSubmission(t, pool, userA, "NOWCODER", "s8", "nc555_a", "AC", ncStart.Add(time.Minute), "555")
	itInsertSubmission(t, pool, userA, "NOWCODER", "s9", "nc555_b", "AC", ncStart.Add(2*time.Minute), "555")
	itInsertSubmission(t, pool, userA, "NOWCODER", "s10", "nc555_b", "WRONG_ANSWER", ncStart.Add(3*time.Minute), "555")
	// Practice submissions carry an empty contest_id and must stay out of the backfill.
	itInsertSubmission(t, pool, userA, "NOWCODER", "s11", "nc-practice", "AC", now, "")

	service := app.NewContestBackfillService(store, database, part2Clock{now: now})
	run, err := service.Run(ctx)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if run.Projected != 2 || run.Inferred != 1 || run.Participations != 4 {
		t.Fatalf("run = %+v, want projected=2 inferred=1 participations=4", run)
	}

	// Calendar projection carries the real title/url/window and an unknown total.
	name, url, start, end, total := itContestRow(t, pool, "CODEFORCES", "1900")
	if name != "Codeforces Round 1900" || url != "https://codeforces.com/contest/1900" {
		t.Errorf("projected contest = %q %q", name, url)
	}
	if !start.Equal(cfStart) || end == nil || !end.Equal(cfEnd) || total != 0 {
		t.Errorf("projected contest window/total = %v..%v %d", start, end, total)
	}
	if name, _, _, _, _ := itContestRow(t, pool, "ATCODER", "abc999"); name != "AtCoder Beginner Contest 999" {
		t.Errorf("calendar-only contest name = %q", name)
	}

	// A stored contest keeps its official name (ON CONFLICT DO NOTHING).
	if name, _, _, _, _ := itContestRow(t, pool, "ATCODER", "abc380"); name != "AtCoder Beginner Contest 380" {
		t.Errorf("stored contest name was overwritten: %q", name)
	}

	// Inferred contest: deterministic synthetic name + submission-derived window.
	name, _, start, end, total = itContestRow(t, pool, "NOWCODER", "555")
	if name != "NowCoder 555" {
		t.Errorf("inferred contest name = %q, want %q", name, "NowCoder 555")
	}
	if !start.Equal(ncStart.Add(time.Minute)) || end == nil || !end.Equal(ncStart.Add(3*time.Minute)) || total != 2 {
		t.Errorf("inferred contest window/total = %v..%v %d", start, end, total)
	}

	// Participation: AC = distinct AC problems, total = distinct submitted problems.
	assertParticipation := func(platform, ext, userID string, wantRank, wantAC, wantTotal int32) {
		t.Helper()
		rank, ac, total := itParticipation(t, pool, platform, ext, userID)
		if rank != wantRank || ac != wantAC || total != wantTotal {
			t.Errorf("%s/%s participation = rank %d ac %d total %d, want %d/%d/%d",
				platform, ext, rank, ac, total, wantRank, wantAC, wantTotal)
		}
	}
	assertParticipation("CODEFORCES", "1900", userA, 0, 3, 4)
	assertParticipation("CODEFORCES", "1900", userB, 0, 1, 1)
	assertParticipation("ATCODER", "abc380", userA, 0, 1, 2)
	assertParticipation("NOWCODER", "555", userA, 0, 2, 2)

	// Replay: nothing new is inserted, the same rows are updated, no duplicates.
	replay, err := service.Run(ctx)
	if err != nil {
		t.Fatalf("replay Run: %v", err)
	}
	if replay.Projected != 0 || replay.Inferred != 0 {
		t.Fatalf("replay = %+v, want no new contests", replay)
	}
	if got := itCount(t, pool, "SELECT count(*) FROM ojdata.contests"); got != 4 {
		t.Fatalf("contests after replay = %d, want 4", got)
	}
	if got := itCount(t, pool, "SELECT count(*) FROM ojdata.contest_participations"); got != 4 {
		t.Fatalf("participations after replay = %d, want 4", got)
	}

	// Rank guard: a known (official) rank survives the backfill's rank=0 rows.
	if _, err := pool.Exec(ctx, `UPDATE ojdata.contest_participations SET rank = 42
		WHERE user_id = $1 AND contest_id = (SELECT id FROM ojdata.contests WHERE platform = 'CODEFORCES' AND external_contest_id = '1900')`, uuid.MustParse(userA)); err != nil {
		t.Fatalf("seed official rank: %v", err)
	}
	if _, err := service.Run(ctx); err != nil {
		t.Fatalf("run after rank seed: %v", err)
	}
	assertParticipation("CODEFORCES", "1900", userA, 42, 3, 4)

	// The migration exists in a freshly migrated database.
	if got := itCount(t, pool, "SELECT count(*) FROM pg_indexes WHERE schemaname = 'ojdata' AND indexname = 'idx_submissions_platform_contest'"); got != 1 {
		t.Fatalf("backfill index count = %d, want 1 (migration 00002)", got)
	}
}

func itInsertCalendar(t *testing.T, pool *pgxpool.Pool, platform, ext, title, url string, start, end time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.contest_calendar
		(id, platform, external_contest_id, title, url, start_at, duration_seconds, end_at, rule_type, kind, source)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'IT','contest','it')`,
		uuid.New(), platform, ext, title, url, start, int32(end.Sub(start)/time.Second), end); err != nil {
		t.Fatalf("insert calendar %s/%s: %v", platform, ext, err)
	}
}

func itInsertContest(t *testing.T, pool *pgxpool.Pool, platform, ext, name string, start, end time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.contests
		(id, platform, external_contest_id, name, url, start_at, end_at, total_count)
		VALUES ($1,$2,$3,$4,'',$5,$6,0)`,
		uuid.New(), platform, ext, name, start, end); err != nil {
		t.Fatalf("insert contest %s/%s: %v", platform, ext, err)
	}
}

func itInsertSubmission(t *testing.T, pool *pgxpool.Pool, userID, platform, extID, problemKey, verdict string, at time.Time, contestID string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO ojdata.submissions
		(id, user_id, platform, external_submit_id, problem_key, verdict, submitted_at, contest_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		uuid.New(), uuid.MustParse(userID), platform, extID, problemKey, verdict, at, contestID); err != nil {
		t.Fatalf("insert submission %s: %v", extID, err)
	}
}

func itContestRow(t *testing.T, pool *pgxpool.Pool, platform, ext string) (string, string, time.Time, *time.Time, int32) {
	t.Helper()
	var name, url string
	var start time.Time
	var end *time.Time
	var total int32
	if err := pool.QueryRow(context.Background(), `SELECT name, url, start_at, end_at, total_count
		FROM ojdata.contests WHERE platform = $1 AND external_contest_id = $2`, platform, ext).
		Scan(&name, &url, &start, &end, &total); err != nil {
		t.Fatalf("read contest %s/%s: %v", platform, ext, err)
	}
	return name, url, start, end, total
}

func itParticipation(t *testing.T, pool *pgxpool.Pool, platform, ext, userID string) (int32, int32, int32) {
	t.Helper()
	var rank, ac, total int32
	if err := pool.QueryRow(context.Background(), `SELECT p.rank, p.ac_count, p.total_count
		FROM ojdata.contest_participations p
		JOIN ojdata.contests c ON c.id = p.contest_id
		WHERE c.platform = $1 AND c.external_contest_id = $2 AND p.user_id = $3`,
		platform, ext, uuid.MustParse(userID)).Scan(&rank, &ac, &total); err != nil {
		t.Fatalf("read participation %s/%s: %v", platform, ext, err)
	}
	return rank, ac, total
}

func itCount(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var value int
	if err := pool.QueryRow(context.Background(), query).Scan(&value); err != nil {
		t.Fatalf("count: %v", err)
	}
	return value
}
