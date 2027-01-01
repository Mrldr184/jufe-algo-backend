package app_test

// Contest / participation write path: use-case level acceptance (《数据从哪里来》).
//
// Covered here (no database):
//   · platform enum normalization and input trimming;
//   · end_at derivation from duration / optional end_at;
//   · validation errors (400) and the LeetCode ac_count=0 semantic error (422);
//   · same-batch duplicate contests/participations collapse to the last row;
//   · contests + participations are written in exactly one WithTx;
//   · unknown contests surface as NOT_FOUND and transaction errors propagate.
//
// The real PostgreSQL upsert/idempotency/rollback assertions live in
// w3_contest_upsert_integration_test.go (skipped without a DSN).

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/problem"
)

// ── fakes ─────────────────────────────────────────────────────────────

type fakeContestWriteRepo struct {
	contests       map[string]app.ContestWrite
	ids            map[string]string
	byID           map[string]app.ContestRef
	participations map[string]app.Participation

	contestWrites []app.ContestWrite
	partWrites    []fakeParticipationWrite

	upsertContestErr       error
	upsertParticipationErr error
}

type fakeParticipationWrite struct {
	contestID string
	row       app.Participation
}

func newFakeContestWriteRepo() *fakeContestWriteRepo {
	return &fakeContestWriteRepo{
		contests:       map[string]app.ContestWrite{},
		ids:            map[string]string{},
		byID:           map[string]app.ContestRef{},
		participations: map[string]app.Participation{},
	}
}

func contestStoreKey(platform, externalID string) string {
	return platform + "|" + externalID
}

func (f *fakeContestWriteRepo) seedContest(id, platform, externalID string) {
	f.ids[contestStoreKey(platform, externalID)] = id
	f.byID[id] = app.ContestRef{ID: id, Platform: platform, ExternalContestID: externalID}
}

func (f *fakeContestWriteRepo) UpsertContest(_ context.Context, contest app.ContestWrite, _ time.Time) (string, error) {
	f.contestWrites = append(f.contestWrites, contest)
	if f.upsertContestErr != nil {
		return "", f.upsertContestErr
	}
	key := contestStoreKey(contest.Platform, contest.ExternalContestID)
	id, ok := f.ids[key]
	if !ok {
		id = fmt.Sprintf("contest-%d", len(f.ids)+1)
		f.ids[key] = id
		f.byID[id] = app.ContestRef{ID: id, Platform: contest.Platform, ExternalContestID: contest.ExternalContestID}
	}
	f.contests[key] = contest
	return id, nil
}

func (f *fakeContestWriteRepo) UpsertContestParticipation(_ context.Context, contestID string, row app.Participation) error {
	f.partWrites = append(f.partWrites, fakeParticipationWrite{contestID: contestID, row: row})
	if f.upsertParticipationErr != nil {
		return f.upsertParticipationErr
	}
	f.participations[contestID+"|"+row.UserID] = row
	return nil
}

func (f *fakeContestWriteRepo) ContestRefByID(_ context.Context, contestID string) (app.ContestRef, error) {
	if ref, ok := f.byID[contestID]; ok {
		return ref, nil
	}
	return app.ContestRef{}, app.ErrContestNotFound
}

func (f *fakeContestWriteRepo) ContestRefByExternal(_ context.Context, platform, externalID string) (app.ContestRef, error) {
	if id, ok := f.ids[contestStoreKey(platform, externalID)]; ok {
		return f.byID[id], nil
	}
	return app.ContestRef{}, app.ErrContestNotFound
}

type fakeContestTx struct {
	calls int
	err   error
}

func (t *fakeContestTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	t.calls++
	if t.err != nil {
		return t.err
	}
	return fn(ctx)
}

type fakeContestClock struct{ now time.Time }

func (c fakeContestClock) Now() time.Time                  { return c.now }
func (c fakeContestClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func newFakeContestWriter(t *testing.T, now time.Time) (*app.ContestWriteService, *fakeContestWriteRepo, *fakeContestTx) {
	t.Helper()
	repo := newFakeContestWriteRepo()
	tx := &fakeContestTx{}
	service := app.NewContestWriteService(repo, tx, fakeContestClock{now: now})
	return service, repo, tx
}

func requireProblemCode(t *testing.T, err error, code string) {
	t.Helper()
	boundary := problem.AsError(err)
	if boundary == nil {
		t.Fatalf("err = %v, want problem code %s", err, code)
	}
	if boundary.Code != code {
		t.Fatalf("problem code = %s (%s), want %s", boundary.Code, boundary.Detail, code)
	}
}

// ── contests ──────────────────────────────────────────────────────────

func TestContestUpsertNormalizesAndDerivesEndAt(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	service, repo, tx := newFakeContestWriter(t, now)
	cst := time.FixedZone("CST", 8*60*60)
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, cst)
	providedEnd := start.Add(10 * time.Hour)

	result, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{
			Platform: "cf", ExternalContestID: " 1900 ", Name: " Round 1900 ",
			URL: " https://codeforces.com/contest/1900 ", StartAt: start,
			EndAt: &providedEnd, DurationSeconds: 7200, TotalCount: 6,
		}},
	})
	if err != nil {
		t.Fatalf("UpsertContests: %v", err)
	}
	if tx.calls != 1 || len(repo.contestWrites) != 1 || len(result.IDs) != 1 {
		t.Fatalf("tx=%d writes=%d ids=%v, want one of each", tx.calls, len(repo.contestWrites), result.IDs)
	}
	got := repo.contestWrites[0]
	if got.Platform != "CODEFORCES" || got.ExternalContestID != "1900" {
		t.Fatalf("platform key = %s/%s", got.Platform, got.ExternalContestID)
	}
	if got.Name != "Round 1900" || got.URL != "https://codeforces.com/contest/1900" {
		t.Fatalf("display fields = %q / %q", got.Name, got.URL)
	}
	if !got.StartAt.Equal(start) {
		t.Fatalf("start_at = %s, want %s", got.StartAt, start)
	}
	wantEnd := start.Add(2 * time.Hour)
	if got.EndAt == nil || !got.EndAt.Equal(wantEnd) {
		t.Fatalf("end_at = %v, want derived %s (duration overrides provided end)", got.EndAt, wantEnd)
	}
	if got.TotalCount != 6 {
		t.Fatalf("total_count = %d, want 6", got.TotalCount)
	}
}

func TestContestUpsertKeepsOptionalEndAt(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, _ := newFakeContestWriter(t, start)
	if _, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "AtCoder", ExternalContestID: "abc-1",
			Name: "ABC 1", StartAt: start, TotalCount: 0}},
	}); err != nil {
		t.Fatalf("UpsertContests: %v", err)
	}
	if repo.contestWrites[0].EndAt != nil {
		t.Fatalf("end_at = %v, want nil when neither end nor duration is supplied", repo.contestWrites[0].EndAt)
	}
}

func TestContestUpsertDeduplicatesByUniqueKeyLastWins(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, _ := newFakeContestWriter(t, start)
	result, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{
			{Platform: "CodeForces", ExternalContestID: "1900", Name: "first", StartAt: start, TotalCount: 1},
			{Platform: "cf", ExternalContestID: "1900", Name: "last", StartAt: start, TotalCount: 2},
		},
	})
	if err != nil {
		t.Fatalf("UpsertContests: %v", err)
	}
	if len(result.IDs) != 1 || len(repo.contestWrites) != 1 {
		t.Fatalf("ids=%v writes=%d, want one deduped contest", result.IDs, len(repo.contestWrites))
	}
	if got := repo.contestWrites[0]; got.Name != "last" || got.TotalCount != 2 {
		t.Fatalf("surviving row = %+v, want the last duplicate", got)
	}
}

func TestContestUpsertRejectsInvalidInput(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	endBefore := start.Add(-time.Hour)
	valid := app.ContestInput{Platform: "CodeForces", ExternalContestID: "1",
		Name: "C", StartAt: start, TotalCount: 1}
	tests := []struct {
		name   string
		mutate func(*app.ContestInput)
	}{
		{"unknown platform", func(c *app.ContestInput) { c.Platform = "bogus" }},
		{"empty external id", func(c *app.ContestInput) { c.ExternalContestID = " " }},
		{"empty name", func(c *app.ContestInput) { c.Name = " " }},
		{"zero start", func(c *app.ContestInput) { c.StartAt = time.Time{} }},
		{"negative duration", func(c *app.ContestInput) { c.DurationSeconds = -1 }},
		{"negative total", func(c *app.ContestInput) { c.TotalCount = -1 }},
		{"end before start", func(c *app.ContestInput) { c.EndAt = &endBefore }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, repo, tx := newFakeContestWriter(t, start)
			input := valid
			tt.mutate(&input)
			_, err := service.UpsertContests(context.Background(),
				app.ContestUpsertInput{Contests: []app.ContestInput{input}})
			requireProblemCode(t, err, problem.InvalidArgument)
			if tx.calls != 0 || len(repo.contestWrites) != 0 {
				t.Fatalf("invalid input reached the repository: tx=%d writes=%d", tx.calls, len(repo.contestWrites))
			}
		})
	}
}

func TestContestUpsertEmptyInputDoesNotOpenTransaction(t *testing.T) {
	service, repo, tx := newFakeContestWriter(t, time.Now())
	result, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{})
	if err != nil {
		t.Fatalf("UpsertContests: %v", err)
	}
	if len(result.IDs) != 0 || tx.calls != 0 || len(repo.contestWrites) != 0 {
		t.Fatalf("empty batch did work: ids=%v tx=%d", result.IDs, tx.calls)
	}
}

func TestContestUpsertReturnsTransactionError(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, tx := newFakeContestWriter(t, start)
	tx.err = errors.New("tx boom")
	_, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "CodeForces", ExternalContestID: "1",
			Name: "C", StartAt: start, TotalCount: 1}},
	})
	if !errors.Is(err, tx.err) {
		t.Fatalf("err = %v, want transaction error", err)
	}
	if len(repo.contestWrites) != 0 {
		t.Fatalf("repository was called although WithTx failed")
	}
}

// ── participations ────────────────────────────────────────────────────

func TestContestUpsertWritesParticipationsInOneTransaction(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, tx := newFakeContestWriter(t, start)
	repo.seedContest("existing-atcoder", "ATCODER", "abc-1")
	userInBatch := uuid.NewString()
	userExisting := uuid.NewString()

	result, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "CodeForces", ExternalContestID: "1900",
			Name: "Round 1900", StartAt: start, TotalCount: 6}},
		Participations: []app.ContestParticipationRef{
			{Platform: "CodeForces", ExternalContestID: "1900",
				Participation: app.Participation{UserID: userInBatch, Rank: 2, ACCount: 5, TotalCount: 6}},
			{Platform: "AtCoder", ExternalContestID: "abc-1",
				Participation: app.Participation{UserID: userExisting, Rank: 10, ACCount: 1, TotalCount: 8}},
		},
	})
	if err != nil {
		t.Fatalf("UpsertContests: %v", err)
	}
	if tx.calls != 1 {
		t.Fatalf("WithTx calls = %d, want a single transaction for contests+participations", tx.calls)
	}
	if len(repo.partWrites) != 2 {
		t.Fatalf("participation writes = %d, want 2", len(repo.partWrites))
	}
	if repo.partWrites[0].contestID != result.IDs[0] {
		t.Fatalf("in-batch participation contest = %s, want %s", repo.partWrites[0].contestID, result.IDs[0])
	}
	if repo.partWrites[1].contestID != "existing-atcoder" {
		t.Fatalf("external participation contest = %s, want existing-atcoder", repo.partWrites[1].contestID)
	}
	if repo.participations["existing-atcoder|"+userExisting].Rank != 10 {
		t.Fatalf("existing contest participation not stored")
	}
}

func TestContestUpsertUnknownParticipationContestIsNotFound(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, tx := newFakeContestWriter(t, start)
	_, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "CodeForces", ExternalContestID: "1900",
			Name: "Round 1900", StartAt: start, TotalCount: 6}},
		Participations: []app.ContestParticipationRef{{Platform: "CodeForces", ExternalContestID: "missing",
			Participation: app.Participation{UserID: uuid.NewString()}}},
	})
	requireProblemCode(t, err, problem.NotFound)
	if tx.calls != 1 || len(repo.contestWrites) != 1 {
		t.Fatalf("tx=%d contest writes=%d, want the failure after the contest write (real DB rolls it back)",
			tx.calls, len(repo.contestWrites))
	}
}

func TestContestUpsertLeetCodeParticipationRejectsACCount(t *testing.T) {
	start := time.Date(2026, 2, 1, 9, 30, 0, 0, time.UTC)
	service, repo, tx := newFakeContestWriter(t, start)
	_, err := service.UpsertContests(context.Background(), app.ContestUpsertInput{
		Contests: []app.ContestInput{{Platform: "leetcode", ExternalContestID: "weekly-1",
			Name: "Weekly 1", StartAt: start}},
		Participations: []app.ContestParticipationRef{{Platform: "leetcode", ExternalContestID: "weekly-1",
			Participation: app.Participation{UserID: uuid.NewString(), ACCount: 3, TotalCount: 4}}},
	})
	requireProblemCode(t, err, problem.Unprocessable)
	if tx.calls != 0 || len(repo.contestWrites) != 0 || len(repo.partWrites) != 0 {
		t.Fatalf("LeetCode rule was checked after writing: tx=%d", tx.calls)
	}
}

func TestUpsertParticipationsValidatesBeforeTransaction(t *testing.T) {
	validContest := uuid.NewString()
	user := uuid.NewString()
	tests := []struct {
		name      string
		contestID string
		rows      []app.Participation
		code      string
	}{
		{"bad contest id", "not-a-uuid", nil, problem.NotFound},
		{"bad user id", validContest, []app.Participation{{UserID: "nope"}}, problem.InvalidArgument},
		{"negative rank", validContest, []app.Participation{{UserID: user, Rank: -1}}, problem.InvalidArgument},
		{"negative ac_count", validContest, []app.Participation{{UserID: user, ACCount: -1}}, problem.InvalidArgument},
		{"negative total_count", validContest, []app.Participation{{UserID: user, TotalCount: -1}}, problem.InvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, _, tx := newFakeContestWriter(t, time.Now())
			err := service.UpsertParticipations(context.Background(), tt.contestID, tt.rows)
			requireProblemCode(t, err, tt.code)
			if tx.calls != 0 {
				t.Fatalf("invalid input opened a transaction: calls=%d", tx.calls)
			}
		})
	}
}

func TestUpsertParticipationsUnknownContestIsNotFound(t *testing.T) {
	service, repo, tx := newFakeContestWriter(t, time.Now())
	err := service.UpsertParticipations(context.Background(), uuid.NewString(),
		[]app.Participation{{UserID: uuid.NewString()}})
	requireProblemCode(t, err, problem.NotFound)
	if tx.calls != 1 || len(repo.partWrites) != 0 {
		t.Fatalf("tx=%d writes=%d, want one transaction and no write", tx.calls, len(repo.partWrites))
	}
}

func TestUpsertParticipationsLeetCodeACCountMustBeZero(t *testing.T) {
	service, repo, _ := newFakeContestWriter(t, time.Now())
	contestID := uuid.NewString()
	repo.seedContest(contestID, "LEETCODE", "weekly-1")
	user := uuid.NewString()
	err := service.UpsertParticipations(context.Background(), contestID,
		[]app.Participation{{UserID: user, Rank: 5, ACCount: 1, TotalCount: 4}})
	requireProblemCode(t, err, problem.Unprocessable)
	if len(repo.partWrites) != 0 {
		t.Fatalf("LeetCode ac_count=1 was written")
	}
	if err := service.UpsertParticipations(context.Background(), contestID,
		[]app.Participation{{UserID: user, Rank: 5, ACCount: 0, TotalCount: 4}}); err != nil {
		t.Fatalf("LeetCode ac_count=0 rejected: %v", err)
	}
	if len(repo.participations) != 1 {
		t.Fatalf("participation rows = %d, want 1", len(repo.participations))
	}
}

func TestUpsertParticipationsIsIdempotentAndLastWins(t *testing.T) {
	service, repo, _ := newFakeContestWriter(t, time.Now())
	contestID := uuid.NewString()
	repo.seedContest(contestID, "CODEFORCES", "1900")
	userA := uuid.NewString()
	userB := uuid.NewString()
	first := []app.Participation{
		{UserID: userA, Rank: 1, ACCount: 2, TotalCount: 3},
		{UserID: userA, Rank: 9, ACCount: 1, TotalCount: 3},
		{UserID: userB, Rank: 4, ACCount: 1, TotalCount: 3},
	}
	if err := service.UpsertParticipations(context.Background(), contestID, first); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if len(repo.participations) != 2 {
		t.Fatalf("rows = %d, want 2 after in-batch dedupe", len(repo.participations))
	}
	if got := repo.participations[contestID+"|"+userA]; got.Rank != 9 || got.ACCount != 1 {
		t.Fatalf("in-batch duplicate = %+v, want the last row", got)
	}
	if err := service.UpsertParticipations(context.Background(), contestID,
		[]app.Participation{{UserID: userA, Rank: 7, ACCount: 3, TotalCount: 3}}); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if len(repo.participations) != 2 {
		t.Fatalf("rows = %d after replay, want 2 (primary-key upsert)", len(repo.participations))
	}
	if got := repo.participations[contestID+"|"+userA]; got.Rank != 7 || got.ACCount != 3 {
		t.Fatalf("replayed row = %+v, want updated values", got)
	}
	if got := repo.participations[contestID+"|"+userB]; got.Rank != 4 {
		t.Fatalf("untouched user changed: %+v", got)
	}
}
