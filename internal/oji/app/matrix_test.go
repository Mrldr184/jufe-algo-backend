package app_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/problem"
)

// ── fakes ───────────────────────────────────────────────────────────

type testClock struct{ now time.Time }

func (c testClock) Now() time.Time                  { return c.now }
func (c testClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type fakeAggregates struct {
	agg ojdataapp.ContestAggregates
	err error
}

func (f fakeAggregates) GetContestAggregates(context.Context, string) (ojdataapp.ContestAggregates, error) {
	return f.agg, f.err
}

type fakeAccounts struct {
	handles map[string]string
	err     error
	calls   int
}

func (f *fakeAccounts) HandlesByUserIDs(context.Context, string, []string) (map[string]string, error) {
	f.calls++
	return f.handles, f.err
}

type fakeSource struct {
	platform string
	snapshot app.MatrixSnapshot
	err      error
	fetches  int
}

func (f *fakeSource) Platform() string { return f.platform }

func (f *fakeSource) Fetch(context.Context, app.MatrixContest) (app.MatrixSnapshot, error) {
	f.fetches++
	return f.snapshot, f.err
}

func (f *fakeSource) TTL(time.Time, app.MatrixContest) time.Duration { return time.Minute }

type fakeRankSource struct {
	fetch func(handle string) (int, bool, error)
	mu    sync.Mutex
	curr  int
	max   int
}

func (f *fakeRankSource) FetchRank(_ context.Context, _ app.MatrixContest, handle string) (int, bool, error) {
	f.mu.Lock()
	f.curr++
	if f.curr > f.max {
		f.max = f.curr
	}
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.curr--
		f.mu.Unlock()
	}()
	if f.fetch != nil {
		return f.fetch(handle)
	}
	return 0, false, nil
}

// siteAggregates builds a CodeForces site aggregate with three rows.
func siteAggregates(platform string) ojdataapp.ContestAggregates {
	return ojdataapp.ContestAggregates{
		ContestID: "contest-1", Platform: platform, ExternalContestID: "1900",
		StartAt: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
		Problems: []ojdataapp.MatrixProblem{
			{ProblemKey: "1900-A", ProblemName: "A", ACCount: 2},
			{ProblemKey: "1900-B", ProblemName: "B", ACCount: 1},
		},
		Rows: []ojdataapp.MatrixRow{
			{UserID: "u1", Username: "u1", Name: "U1", ACCount: 2},
			{UserID: "u2", Username: "u2", Name: "U2", ACCount: 1},
			{UserID: "u3", Username: "u3", Name: "U3", ACCount: 0},
		},
	}
}

func newMatrixService(t *testing.T, agg ojdataapp.ContestAggregates, accounts app.PlatformAccountReader,
	sources map[string]app.MatrixSource, ranks map[string]app.RankSource) *app.MatrixService {
	t.Helper()
	return app.NewMatrixService(fakeAggregates{agg: agg}, accounts, sources, ranks,
		testClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}, nil)
}

func matrixActor() authz.Principal { return authz.Principal{UserID: "viewer", Role: authz.RoleStudent} }

// ── tests ───────────────────────────────────────────────────────────

func TestGetRequiresPrincipal(t *testing.T) {
	service := newMatrixService(t, siteAggregates(app.PlatformCodeforces), &fakeAccounts{}, nil, nil)
	_, err := service.Get(context.Background(), authz.Principal{}, "contest-1")
	if payload := problem.FromError(err); payload.Status != 401 {
		t.Fatalf("status = %d, want 401", payload.Status)
	}
}

func TestGetPropagatesAggregateReaderError(t *testing.T) {
	service := app.NewMatrixService(fakeAggregates{err: problem.ErrNotFound("比赛不存在。")},
		&fakeAccounts{}, nil, nil, testClock{}, nil)
	_, err := service.Get(context.Background(), matrixActor(), "missing")
	if payload := problem.FromError(err); payload.Status != 404 {
		t.Fatalf("status = %d, want 404", payload.Status)
	}
}

func TestGetCodeforcesMergesOfficialRanks(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "Alice", "u2": "bob", "u3": "carol"}}
	source := &fakeSource{platform: app.PlatformCodeforces, snapshot: app.MatrixSnapshot{
		Problems:          []app.MatrixProblem{{Key: "1900-A", Name: "A"}, {Key: "1900-B", Name: "B"}, {Key: "1900-C", Name: "C"}},
		OfficialRanks:     map[string]int{"alice": 5},
		OfficialAvailable: true,
	}}
	service := newMatrixService(t, siteAggregates(app.PlatformCodeforces), accounts,
		map[string]app.MatrixSource{app.PlatformCodeforces: source}, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if len(matrix.Problems) != 3 || matrix.Problems[2].Key != "1900-C" {
		t.Fatalf("problems = %+v, want the official order A,B,C", matrix.Problems)
	}
	if matrix.Problems[0].ACCount != 2 || matrix.Problems[2].ACCount != 0 {
		t.Errorf("problem AC counts = %d/%d, want 2/0", matrix.Problems[0].ACCount, matrix.Problems[2].ACCount)
	}
	if !matrix.OfficialRankAvailable {
		t.Errorf("official_rank_available = false, want true")
	}
	if matrix.Rows[0].Rank != 1 || matrix.Rows[2].Rank != 3 {
		t.Errorf("site ranks = %d/%d, want 1/3", matrix.Rows[0].Rank, matrix.Rows[2].Rank)
	}
	if matrix.Rows[0].OfficialRank == nil || *matrix.Rows[0].OfficialRank != 5 {
		t.Errorf("u1 official_rank = %v, want 5 (case-insensitive handle match)", matrix.Rows[0].OfficialRank)
	}
	if matrix.Rows[1].OfficialRank != nil || matrix.Rows[2].OfficialRank != nil {
		t.Errorf("unmatched handles must stay nil, got %v/%v", matrix.Rows[1].OfficialRank, matrix.Rows[2].OfficialRank)
	}
	if !matrix.GeneratedAt.Equal(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("generated_at = %v, want the injected clock", matrix.GeneratedAt)
	}
}

func TestGetKeepsSiteRowOrderNotOfficialOrder(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "a", "u2": "b", "u3": "c"}}
	source := &fakeSource{platform: app.PlatformCodeforces, snapshot: app.MatrixSnapshot{
		OfficialRanks: map[string]int{"a": 9, "b": 2, "c": 1}, OfficialAvailable: true,
	}}
	service := newMatrixService(t, siteAggregates(app.PlatformCodeforces), accounts,
		map[string]app.MatrixSource{app.PlatformCodeforces: source}, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if matrix.Rows[0].UserID != "u1" || matrix.Rows[0].Rank != 1 {
		t.Fatalf("rows were reordered by official rank: %+v", matrix.Rows)
	}
	if *matrix.Rows[2].OfficialRank != 1 {
		t.Errorf("u3 official_rank = %v, want 1", *matrix.Rows[2].OfficialRank)
	}
}

func TestGetExternalFailureDegradesToSiteColumns(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "a"}}
	source := &fakeSource{platform: app.PlatformCodeforces, err: problem.ErrUnavailable("upstream down")}
	service := newMatrixService(t, siteAggregates(app.PlatformCodeforces), accounts,
		map[string]app.MatrixSource{app.PlatformCodeforces: source}, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("a source failure must not fail the request: %v", err)
	}
	if matrix.OfficialRankAvailable {
		t.Errorf("official_rank_available = true after a failed fetch")
	}
	if len(matrix.Problems) != 2 || matrix.Problems[0].Key != "1900-A" {
		t.Fatalf("problems = %+v, want the site columns", matrix.Problems)
	}
	for _, row := range matrix.Rows {
		if row.OfficialRank != nil {
			t.Errorf("row %s has official_rank %v after a failed fetch", row.UserID, row.OfficialRank)
		}
	}
	if accounts.calls != 0 {
		t.Errorf("account lookup ran %d times without official data", accounts.calls)
	}
}

func TestGetNowCoderNeverReportsOfficialRank(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "a"}}
	source := &fakeSource{platform: app.PlatformNowCoder, snapshot: app.MatrixSnapshot{
		Problems: []app.MatrixProblem{{Key: "A", Name: "A"}},
	}}
	service := newMatrixService(t, siteAggregates(app.PlatformNowCoder), accounts,
		map[string]app.MatrixSource{app.PlatformNowCoder: source}, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if matrix.OfficialRankAvailable {
		t.Errorf("NowCoder official_rank_available = true, want false")
	}
	for _, row := range matrix.Rows {
		if row.OfficialRank != nil {
			t.Errorf("NowCoder row %s has official_rank %v", row.UserID, row.OfficialRank)
		}
	}
	if accounts.calls != 0 {
		t.Errorf("NowCoder must not query bindings (calls=%d)", accounts.calls)
	}
}

func TestGetLeetCodeDegradesWithoutExternalSources(t *testing.T) {
	accounts := &fakeAccounts{}
	service := newMatrixService(t, siteAggregates("LEETCODE"), accounts, nil, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if matrix.OfficialRankAvailable || accounts.calls != 0 {
		t.Fatalf("LeetCode available=%v accountCalls=%d, want false/0", matrix.OfficialRankAvailable, accounts.calls)
	}
	if len(matrix.Problems) != 2 {
		t.Fatalf("problems = %d, want the site columns", len(matrix.Problems))
	}
}

func TestGetNoRowsOrNoBindingsIsUnavailable(t *testing.T) {
	empty := siteAggregates(app.PlatformCodeforces)
	empty.Rows = nil
	source := &fakeSource{platform: app.PlatformCodeforces, snapshot: app.MatrixSnapshot{OfficialAvailable: true}}
	accounts := &fakeAccounts{handles: map[string]string{}}
	service := newMatrixService(t, empty, accounts, map[string]app.MatrixSource{app.PlatformCodeforces: source}, nil)
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil || matrix.OfficialRankAvailable || accounts.calls != 0 {
		t.Fatalf("empty rows: err=%v available=%v calls=%d, want nil/false/0", err, matrix.OfficialRankAvailable, accounts.calls)
	}

	service = newMatrixService(t, siteAggregates(app.PlatformCodeforces), accounts,
		map[string]app.MatrixSource{app.PlatformCodeforces: source}, nil)
	matrix, err = service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil || matrix.OfficialRankAvailable {
		t.Fatalf("no bindings: err=%v available=%v, want nil/false", err, matrix.OfficialRankAvailable)
	}
}

func TestGetAtCoderPartialFailureKeepsSuccesses(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "h1", "u2": "h2", "u3": "h3"}}
	tasks := &fakeSource{platform: app.PlatformAtCoder, snapshot: app.MatrixSnapshot{
		Problems: []app.MatrixProblem{{Key: "abc380_a", Name: "A"}},
	}}
	ranks := &fakeRankSource{fetch: func(handle string) (int, bool, error) {
		switch handle {
		case "h1":
			return 10, true, nil
		case "h2":
			return 0, false, problem.ErrUnavailable("history unavailable")
		default:
			return 0, false, nil
		}
	}}
	service := newMatrixService(t, siteAggregates(app.PlatformAtCoder), accounts,
		map[string]app.MatrixSource{app.PlatformAtCoder: tasks},
		map[string]app.RankSource{app.PlatformAtCoder: ranks})
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !matrix.OfficialRankAvailable {
		t.Errorf("available = false, want true (one history request succeeded)")
	}
	if matrix.Rows[0].OfficialRank == nil || *matrix.Rows[0].OfficialRank != 10 {
		t.Errorf("u1 official_rank = %v, want 10", matrix.Rows[0].OfficialRank)
	}
	if matrix.Rows[1].OfficialRank != nil {
		t.Errorf("u2 official_rank = %v, want nil after its request failed", *matrix.Rows[1].OfficialRank)
	}
	if matrix.Rows[2].OfficialRank != nil {
		t.Errorf("u3 official_rank = %v, want nil when not in the contest", matrix.Rows[2].OfficialRank)
	}
}

func TestGetAtCoderAllRankFailuresIsUnavailable(t *testing.T) {
	accounts := &fakeAccounts{handles: map[string]string{"u1": "h1"}}
	ranks := &fakeRankSource{fetch: func(string) (int, bool, error) {
		return 0, false, problem.ErrUnavailable("history unavailable")
	}}
	service := newMatrixService(t, siteAggregates(app.PlatformAtCoder), accounts, nil,
		map[string]app.RankSource{app.PlatformAtCoder: ranks})
	matrix, err := service.Get(context.Background(), matrixActor(), "contest-1")
	if err != nil || matrix.OfficialRankAvailable {
		t.Fatalf("err=%v available=%v, want nil/false", err, matrix.OfficialRankAvailable)
	}
}

func TestGetAtCoderConcurrencyIsBounded(t *testing.T) {
	handles := make(map[string]string, 12)
	rows := make([]ojdataapp.MatrixRow, 0, 12)
	for i := 0; i < 12; i++ {
		userID := "u" + string(rune('a'+i))
		handles[userID] = userID
		rows = append(rows, ojdataapp.MatrixRow{UserID: userID})
	}
	agg := ojdataapp.ContestAggregates{ContestID: "c", Platform: app.PlatformAtCoder, Rows: rows}
	ranks := &fakeRankSource{fetch: func(string) (int, bool, error) {
		time.Sleep(5 * time.Millisecond)
		return 1, true, nil
	}}
	service := newMatrixService(t, agg, &fakeAccounts{handles: handles}, nil,
		map[string]app.RankSource{app.PlatformAtCoder: ranks})
	if _, err := service.Get(context.Background(), matrixActor(), "c"); err != nil {
		t.Fatalf("Get: %v", err)
	}
	ranks.mu.Lock()
	defer ranks.mu.Unlock()
	if ranks.max > 4 {
		t.Fatalf("max concurrent history requests = %d, want <= 4", ranks.max)
	}
	if ranks.max < 2 {
		t.Fatalf("max concurrent history requests = %d; the worker pool did not run in parallel", ranks.max)
	}
}

func TestMatrixPortsHaveNoWritePath(t *testing.T) {
	for _, iface := range []reflect.Type{
		reflect.TypeOf((*app.ContestAggregateReader)(nil)).Elem(),
		reflect.TypeOf((*app.PlatformAccountReader)(nil)).Elem(),
		reflect.TypeOf((*app.MatrixSource)(nil)).Elem(),
		reflect.TypeOf((*app.RankSource)(nil)).Elem(),
	} {
		for i := 0; i < iface.NumMethod(); i++ {
			name := iface.Method(i).Name
			for _, prefix := range []string{"Insert", "Upsert", "Delete", "Update", "Create", "Save", "Write"} {
				if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
					t.Errorf("%s exposes write method %s; the matrix must never persist", iface, name)
				}
			}
		}
	}
}
