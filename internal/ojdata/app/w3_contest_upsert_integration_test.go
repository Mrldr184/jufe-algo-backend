package app_test

// L3 acceptance for the contest / participation write path (《数据从哪里来》, 06 W3a-04).
//
// These tests run only when JUFE_TEST_POSTGRES_DSN is set (PR tier skips them).
// They cover the real SQL, the real transaction facade and the DB constraints:
//   · UNIQUE(platform, external_contest_id) keeps a replay at one row;
//   · ON CONFLICT updates display fields but leaves created_at untouched;
//   · old contests/participations are never deleted (只 upsert 不删);
//   · contest_participations PK(contest_id,user_id) upsert is idempotent;
//   · a batch that fails mid-way rolls back the contests it already wrote;
//   · LeetCode ac_count != 0 is rejected with 422 and writes nothing.

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/test/testutil"
)

type mutableContestClock struct{ now time.Time }

func (c *mutableContestClock) Now() time.Time                  { return c.now }
func (c *mutableContestClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type contestWriteStack struct {
	service *app.ContestWriteService
	pool    *pgxpool.Pool
	clock   *mutableContestClock
}

func newContestWriteStack(t *testing.T) *contestWriteStack {
	t.Helper()
	testutil.RequirePostgres(t, "OJD contest/participation upsert")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(database.Close)
	clock := &mutableContestClock{now: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)}
	service := app.NewContestWriteService(repo.New(database.Pool()), database, clock)
	return &contestWriteStack{service: service, pool: database.Pool(), clock: clock}
}

func (s *contestWriteStack) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

type storedContest struct {
	ID                uuid.UUID
	Platform          string
	ExternalContestID string
	Name              string
	URL               string
	StartAt           time.Time
	EndAt             *time.Time
	TotalCount        int32
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (s *contestWriteStack) loadContest(t *testing.T, contestID string) storedContest {
	t.Helper()
	const query = `SELECT id, platform, external_contest_id, name, url, start_at, end_at,
	       total_count, created_at, updated_at
	FROM ojdata.contests WHERE id = $1`
	var out storedContest
	err := s.pool.QueryRow(context.Background(), query, contestID).
		Scan(&out.ID, &out.Platform, &out.ExternalContestID, &out.Name, &out.URL,
			&out.StartAt, &out.EndAt, &out.TotalCount, &out.CreatedAt, &out.UpdatedAt)
	if err != nil {
		t.Fatalf("load contest %s: %v", contestID, err)
	}
	return out
}

func (s *contestWriteStack) loadParticipation(t *testing.T, contestID, userID string) (rank, acCount, totalCount int32) {
	t.Helper()
	const query = `SELECT rank, ac_count, total_count FROM ojdata.contest_participations
	WHERE contest_id = $1 AND user_id = $2`
	if err := s.pool.QueryRow(context.Background(), query, contestID, userID).
		Scan(&rank, &acCount, &totalCount); err != nil {
		t.Fatalf("load participation %s/%s: %v", contestID, userID, err)
	}
	return rank, acCount, totalCount
}

func TestIntegrationContestUpsertIsIdempotent(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	userID := uuid.NewString()
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	input := app.ContestUpsertInput{
		Contests: []app.ContestInput{
			{Platform: "CodeForces", ExternalContestID: "1900", Name: "Round 1900",
				URL: "https://codeforces.com/contest/1900", StartAt: start, EndAt: &end, TotalCount: 6},
			{Platform: "AtCoder", ExternalContestID: "abc-1", Name: "ABC 1",
				StartAt: start.Add(24 * time.Hour), DurationSeconds: 3600, TotalCount: 8},
		},
		Participations: []app.ContestParticipationRef{{
			Platform: "CodeForces", ExternalContestID: "1900",
			Participation: app.Participation{UserID: userID, Rank: 12, ACCount: 4, TotalCount: 6},
		}},
	}

	first, err := stack.service.UpsertContests(ctx, input)
	if err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if len(first.IDs) != 2 {
		t.Fatalf("first ids = %v, want 2", first.IDs)
	}
	if got := stack.count(t, "ojdata.contests"); got != 2 {
		t.Fatalf("contests = %d, want 2", got)
	}
	if got := stack.count(t, "ojdata.contest_participations"); got != 1 {
		t.Fatalf("participations = %d, want 1", got)
	}
	created := stack.loadContest(t, first.IDs[0])
	derived := stack.loadContest(t, first.IDs[1])
	if derived.EndAt == nil || !derived.EndAt.Equal(start.Add(24*time.Hour+time.Hour)) {
		t.Fatalf("duration-derived end_at = %v", derived.EndAt)
	}

	// Replay with changed display fields, one hour later on the injected clock.
	stack.clock.now = stack.clock.now.Add(time.Hour)
	input.Contests[0].Name = "Round 1900 (updated)"
	input.Contests[0].TotalCount = 7
	input.Participations[0].Rank = 3
	second, err := stack.service.UpsertContests(ctx, input)
	if err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if len(second.IDs) != 2 || second.IDs[0] != first.IDs[0] || second.IDs[1] != first.IDs[1] {
		t.Fatalf("ids changed on replay: %v -> %v", first.IDs, second.IDs)
	}
	if got := stack.count(t, "ojdata.contests"); got != 2 {
		t.Fatalf("contests = %d after replay, want 2 (unique key)", got)
	}
	if got := stack.count(t, "ojdata.contest_participations"); got != 1 {
		t.Fatalf("participations = %d after replay, want 1 (primary key)", got)
	}
	updated := stack.loadContest(t, first.IDs[0])
	if updated.Name != "Round 1900 (updated)" || updated.TotalCount != 7 {
		t.Fatalf("display fields not updated: %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("created_at changed: %s -> %s", created.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.Equal(stack.clock.now) {
		t.Fatalf("updated_at = %s, want %s", updated.UpdatedAt, stack.clock.now)
	}
	rank, acCount, totalCount := stack.loadParticipation(t, first.IDs[0], userID)
	if rank != 3 || acCount != 4 || totalCount != 6 {
		t.Fatalf("participation = (%d,%d,%d), want (3,4,6)", rank, acCount, totalCount)
	}

	// A third replay still changes nothing structurally.
	if _, err := stack.service.UpsertContests(ctx, input); err != nil {
		t.Fatalf("third upsert: %v", err)
	}
	if got := stack.count(t, "ojdata.contests"); got != 2 {
		t.Fatalf("contests = %d after third replay, want 2", got)
	}
}

func TestIntegrationContestUpsertOnlyUpsertsNeverDeletes(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	first, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "QOJ", ExternalContestID: "q-1",
			Name: "QOJ 1", StartAt: start}},
	})
	if err != nil {
		t.Fatalf("upsert first: %v", err)
	}
	second, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "NowCoder", ExternalContestID: "nc-1",
			Name: "牛客 1", StartAt: start.Add(time.Hour)}},
	})
	if err != nil {
		t.Fatalf("upsert second: %v", err)
	}
	if got := stack.count(t, "ojdata.contests"); got != 2 {
		t.Fatalf("contests = %d, want 2", got)
	}
	// Replaying only the first contest must not remove the other row.
	if _, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "QOJ", ExternalContestID: "q-1",
			Name: "QOJ 1 renamed", StartAt: start}},
	}); err != nil {
		t.Fatalf("replay first: %v", err)
	}
	if got := stack.count(t, "ojdata.contests"); got != 2 {
		t.Fatalf("contests = %d after replay, want 2 (upsert never deletes)", got)
	}
	if got := stack.loadContest(t, second.IDs[0]); got.ExternalContestID != "nc-1" {
		t.Fatalf("untouched contest disappeared: %+v", got)
	}
	kept := stack.loadContest(t, first.IDs[0])
	if kept.Name != "QOJ 1 renamed" {
		t.Fatalf("replay did not update the name: %+v", kept)
	}
	if kept.EndAt != nil {
		t.Fatalf("end_at = %v, want NULL when the fetcher supplies no duration/end", kept.EndAt)
	}
}

func TestIntegrationParticipationUpsertKeepsPrimaryKeyIdempotent(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	created, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "CodeForces", ExternalContestID: "1900",
			Name: "Round 1900", StartAt: start, TotalCount: 6}},
	})
	if err != nil {
		t.Fatalf("create contest: %v", err)
	}
	contestID := created.IDs[0]
	userA, userB := uuid.NewString(), uuid.NewString()
	err = stack.service.UpsertParticipations(ctx, contestID, []app.Participation{
		{UserID: userA, Rank: 1, ACCount: 5, TotalCount: 6},
		{UserID: userB, Rank: 4, ACCount: 2, TotalCount: 6},
	})
	if err != nil {
		t.Fatalf("first participations: %v", err)
	}
	if got := stack.count(t, "ojdata.contest_participations"); got != 2 {
		t.Fatalf("participations = %d, want 2", got)
	}
	var createdAtA time.Time
	if err := stack.pool.QueryRow(context.Background(),
		"SELECT created_at FROM ojdata.contest_participations WHERE contest_id = $1 AND user_id = $2",
		contestID, userA).Scan(&createdAtA); err != nil {
		t.Fatalf("read created_at: %v", err)
	}
	if err := stack.service.UpsertParticipations(ctx, contestID, []app.Participation{
		{UserID: userA, Rank: 2, ACCount: 6, TotalCount: 6},
	}); err != nil {
		t.Fatalf("second participations: %v", err)
	}
	if got := stack.count(t, "ojdata.contest_participations"); got != 2 {
		t.Fatalf("participations = %d after replay, want 2", got)
	}
	rank, acCount, totalCount := stack.loadParticipation(t, contestID, userA)
	if rank != 2 || acCount != 6 || totalCount != 6 {
		t.Fatalf("replayed participation = (%d,%d,%d)", rank, acCount, totalCount)
	}
	var createdAtAfter time.Time
	if err := stack.pool.QueryRow(context.Background(),
		"SELECT created_at FROM ojdata.contest_participations WHERE contest_id = $1 AND user_id = $2",
		contestID, userA).Scan(&createdAtAfter); err != nil {
		t.Fatalf("read created_at after replay: %v", err)
	}
	if !createdAtAfter.Equal(createdAtA) {
		t.Fatalf("participation created_at changed on upsert: %s -> %s", createdAtA, createdAtAfter)
	}
}

func TestIntegrationParticipationUpsertNotFound(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	err := stack.service.UpsertParticipations(ctx, uuid.NewString(),
		[]app.Participation{{UserID: uuid.NewString()}})
	requireProblemCode(t, err, problem.NotFound)
	err = stack.service.UpsertParticipations(ctx, "not-a-uuid", nil)
	requireProblemCode(t, err, problem.NotFound)
	if got := stack.count(t, "ojdata.contest_participations"); got != 0 {
		t.Fatalf("participations = %d, want 0", got)
	}
}

func TestIntegrationLeetCodeParticipationRejectsACCount(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	created, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "LeetCode", ExternalContestID: "weekly-1",
			Name: "Weekly 1", StartAt: start, DurationSeconds: 5400}},
		Participations: []app.ContestParticipationRef{{
			Platform: "LeetCode", ExternalContestID: "weekly-1",
			Participation: app.Participation{UserID: uuid.NewString(), Rank: 100, ACCount: 0, TotalCount: 4},
		}},
	})
	if err != nil {
		t.Fatalf("create LeetCode contest: %v", err)
	}
	contestID := created.IDs[0]
	err = stack.service.UpsertParticipations(ctx, contestID,
		[]app.Participation{{UserID: uuid.NewString(), Rank: 1, ACCount: 3, TotalCount: 4}})
	requireProblemCode(t, err, problem.Unprocessable)
	if got := stack.count(t, "ojdata.contest_participations"); got != 1 {
		t.Fatalf("participations = %d, want 1 (invalid row must not be written)", got)
	}
	// A combined batch with a new LeetCode contest and ac_count != 0 fails before
	// the transaction opens, so the new contest must not appear.
	_, err = stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "LeetCode", ExternalContestID: "weekly-2",
			Name: "Weekly 2", StartAt: start.Add(7 * 24 * time.Hour)}},
		Participations: []app.ContestParticipationRef{{
			Platform: "LeetCode", ExternalContestID: "weekly-2",
			Participation: app.Participation{UserID: uuid.NewString(), ACCount: 1, TotalCount: 4},
		}},
	})
	requireProblemCode(t, err, problem.Unprocessable)
	if got := stack.count(t, "ojdata.contests"); got != 1 {
		t.Fatalf("contests = %d, want 1 (validation happens before the write)", got)
	}
}

func TestIntegrationContestBatchRollsBackOnUnknownParticipationContest(t *testing.T) {
	stack := newContestWriteStack(t)
	ctx := context.Background()
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	// The contest write happens first; the participation resolves an unknown
	// platform key afterwards, so the whole transaction must roll the contest back.
	_, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "CodeForces", ExternalContestID: "rollback-1",
			Name: "Rollback 1", StartAt: start}},
		Participations: []app.ContestParticipationRef{{
			Platform: "CodeForces", ExternalContestID: "does-not-exist",
			Participation: app.Participation{UserID: uuid.NewString()},
		}},
	})
	requireProblemCode(t, err, problem.NotFound)
	if got := stack.count(t, "ojdata.contests"); got != 0 {
		t.Fatalf("contests = %d after failed batch, want 0 (rollback)", got)
	}
	if got := stack.count(t, "ojdata.contest_participations"); got != 0 {
		t.Fatalf("participations = %d after failed batch, want 0", got)
	}

	// A participation-only batch can reference an already stored contest.
	created, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "AtCoder", ExternalContestID: "abc-9",
			Name: "ABC 9", StartAt: start}},
	})
	if err != nil {
		t.Fatalf("create contest: %v", err)
	}
	userID := uuid.NewString()
	if _, err := stack.service.UpsertContests(ctx, app.ContestUpsertInput{
		Participations: []app.ContestParticipationRef{{
			Platform: "ATCODER", ExternalContestID: "abc-9",
			Participation: app.Participation{UserID: userID, Rank: 8, ACCount: 2, TotalCount: 5},
		}},
	}); err != nil {
		t.Fatalf("participation-only batch: %v", err)
	}
	rank, acCount, totalCount := stack.loadParticipation(t, created.IDs[0], userID)
	if rank != 8 || acCount != 2 || totalCount != 5 {
		t.Fatalf("resolved participation = (%d,%d,%d)", rank, acCount, totalCount)
	}
}
