package app

// Service-level snapshot tests for the C0 cursors: the first page takes s.now()
// once, and every continuation page reuses cursor.Snapshot for the repository's
// bucket/phase filter and for the response phase mapping — not the current clock.

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
)

type sortTestContestRepo struct {
	rows     []ContestRow
	gotQuery ContestQuery
	gotNow   time.Time
}

func (r *sortTestContestRepo) ListContests(_ context.Context, query ContestQuery, snapshot time.Time) ([]ContestRow, error) {
	r.gotQuery, r.gotNow = query, snapshot
	return r.rows, nil
}
func (r *sortTestContestRepo) GetContest(context.Context, string) (ContestRow, error) {
	return ContestRow{}, nil
}
func (r *sortTestContestRepo) ContestMatrixProblems(context.Context, string, string) ([]MatrixProblem, error) {
	return nil, nil
}
func (r *sortTestContestRepo) ContestMatrixRows(context.Context, string, string) ([]MatrixRow, error) {
	return nil, nil
}

type sortTestCalendarRepo struct {
	rows     []CalendarEntry
	gotQuery CalendarQuery
	gotNow   time.Time
}

func (r *sortTestCalendarRepo) ListCalendar(_ context.Context, query CalendarQuery, snapshot time.Time) ([]CalendarEntry, error) {
	r.gotQuery, r.gotNow = query, snapshot
	return r.rows, nil
}
func (r *sortTestCalendarRepo) UpsertCalendarEntry(context.Context, CalendarEntry, time.Time) error {
	return nil
}

type sortTestClock struct{ now time.Time }

func (c *sortTestClock) Now() time.Time                  { return c.now }
func (c *sortTestClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func TestContestServiceSnapshotPinsCursorPage(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	endBefore := t0.Add(-time.Minute)
	endNow := t0
	endAfter := t0.Add(time.Hour)
	rows := []ContestRow{
		{ID: "finished", StartAt: t0.Add(-2 * time.Hour), EndAt: &endBefore},
		{ID: "end-now", StartAt: t0.Add(-time.Hour), EndAt: &endNow},
		{ID: "end-null", StartAt: t0.Add(-time.Hour)},
		{ID: "start-now", StartAt: t0, EndAt: &endAfter},
	}
	repo := &sortTestContestRepo{rows: rows}
	clk := &sortTestClock{now: t0}
	svc := NewContestService(repo, nil, clk)
	principal := Principal{UserID: "user-1", Role: "STUDENT"}

	page, err := svc.ListContests(context.Background(), principal, ContestQuery{UserID: "user-1", Limit: 10})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if !repo.gotNow.Equal(t0) || !page.Snapshot.Equal(t0) {
		t.Fatalf("first page snapshot: repo=%v page=%v, want %v", repo.gotNow, page.Snapshot, t0)
	}
	wantPhase := map[string]string{
		"finished": domain.PhaseFinished, "end-now": domain.PhaseRunning,
		"end-null": domain.PhaseRunning, "start-now": domain.PhaseRunning,
	}
	for _, item := range page.Items {
		if wantPhase[item.Row.ID] != item.Phase {
			t.Fatalf("first page phase(%s) = %s, want %s", item.Row.ID, item.Phase, wantPhase[item.Row.ID])
		}
	}

	// Move the clock past end-now and start-now's end; a continuation cursor from
	// the first page must keep the original snapshot for both filtering and phases.
	clk.now = t0.Add(2 * time.Hour)
	cursor := &ContestCursor{Finished: false, Snapshot: t0, StartAt: rows[0].StartAt, ID: rows[0].ID}
	page2, err := svc.ListContests(context.Background(), principal, ContestQuery{
		UserID: "user-1", Limit: 10, After: cursor,
	})
	if err != nil {
		t.Fatalf("continuation page: %v", err)
	}
	if !repo.gotNow.Equal(t0) || !page2.Snapshot.Equal(t0) {
		t.Fatalf("continuation snapshot: repo=%v page=%v, want %v (not current clock)", repo.gotNow, page2.Snapshot, t0)
	}
	if repo.gotQuery.After != cursor {
		t.Fatal("continuation query did not forward the cursor to the repository")
	}
	for _, item := range page2.Items {
		if item.Row.ID == "end-now" && item.Phase != domain.PhaseRunning {
			t.Fatalf("continuation phase(end-now) = %s, want RUNNING at pinned snapshot", item.Phase)
		}
		if item.Row.ID == "start-now" && item.Phase != domain.PhaseRunning {
			t.Fatalf("continuation phase(start-now) = %s, want RUNNING at pinned snapshot", item.Phase)
		}
	}
}

func TestCalendarServiceSnapshotPinsDefaultsAndCursor(t *testing.T) {
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	rows := []CalendarEntry{{ID: "c1", Platform: "CODEFORCES", ExternalContestID: "e1",
		StartAt: t0.Add(-time.Hour), EndAt: t0.Add(time.Hour)}}
	repo := &sortTestCalendarRepo{rows: rows}
	clk := &sortTestClock{now: t0}
	svc := NewContestService(nil, repo, clk)
	principal := Principal{UserID: "user-1", Role: "STUDENT"}

	page, err := svc.ListCalendar(context.Background(), principal, CalendarQueryView{Limit: 5})
	if err != nil {
		t.Fatalf("first calendar page: %v", err)
	}
	if !repo.gotNow.Equal(t0) || !page.Snapshot.Equal(t0) {
		t.Fatalf("first calendar snapshot: repo=%v page=%v, want %v", repo.gotNow, page.Snapshot, t0)
	}
	if !repo.gotQuery.From.Equal(t0.Add(-7*24*time.Hour)) || !repo.gotQuery.To.Equal(t0.Add(30*24*time.Hour)) {
		t.Fatalf("first calendar defaults = %v..%v", repo.gotQuery.From, repo.gotQuery.To)
	}

	clk.now = t0.Add(48 * time.Hour)
	cursor := &CalendarCursor{Finished: true, Snapshot: t0, StartAt: rows[0].StartAt,
		Platform: rows[0].Platform, ExternalID: rows[0].ExternalContestID}
	page2, err := svc.ListCalendar(context.Background(), principal, CalendarQueryView{Limit: 5, After: cursor})
	if err != nil {
		t.Fatalf("continuation calendar page: %v", err)
	}
	if !repo.gotNow.Equal(t0) || !page2.Snapshot.Equal(t0) {
		t.Fatalf("continuation calendar snapshot: repo=%v page=%v, want %v", repo.gotNow, page2.Snapshot, t0)
	}
	if !repo.gotQuery.From.Equal(t0.Add(-7*24*time.Hour)) || !repo.gotQuery.To.Equal(t0.Add(30*24*time.Hour)) {
		t.Fatalf("continuation calendar defaults = %v..%v, want snapshot-derived window", repo.gotQuery.From, repo.gotQuery.To)
	}
	if repo.gotQuery.After != cursor {
		t.Fatal("continuation calendar query did not forward the cursor to the repository")
	}
}
