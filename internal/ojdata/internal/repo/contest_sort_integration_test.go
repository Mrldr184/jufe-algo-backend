//go:build integration

package repo_test

// Real-PostgreSQL regression for the C0 contests/calendar list order: bucket
// boundaries, tie direction, limit=1 keyset完整 walk, and snapshot pinning when
// the clock crosses start/end between pages. Needs JUFE_TEST_POSTGRES_DSN.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

type sortIntegrationClock struct{ now time.Time }

func (c *sortIntegrationClock) Now() time.Time                  { return c.now }
func (c *sortIntegrationClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func sortIntegrationID(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("00000000-0000-7000-8000-%012x", n))
}

func sortIntegrationTime(t time.Time) *time.Time { return &t }

func TestIntegrationContestListC0SnapshotPaging(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, store, pool, _ := newStackWithDB(t, now)
	ctx := context.Background()

	seeds := []struct {
		n        int
		name     string
		platform string
		startAt  time.Time
		endAt    *time.Time
	}{
		{1, "run-open", "CODEFORCES", now.Add(-3 * time.Hour), nil},
		{2, "run-a", "ATCODER", now.Add(-2 * time.Hour), sortIntegrationTime(now.Add(time.Hour))},
		{3, "end-now", "NOWCODER", now.Add(-30 * time.Minute), sortIntegrationTime(now)},
		{4, "start-now", "QOJ", now, sortIntegrationTime(now.Add(time.Hour))},
		{5, "up-soon", "LEETCODE", now.Add(time.Hour), sortIntegrationTime(now.Add(2 * time.Hour))},
		{6, "tie-up-a", "CODEFORCES", now.Add(2 * time.Hour), sortIntegrationTime(now.Add(3 * time.Hour))},
		{7, "tie-up-b", "CODEFORCES", now.Add(2 * time.Hour), sortIntegrationTime(now.Add(3 * time.Hour))},
		{8, "up-later", "ATCODER", now.Add(3 * time.Hour), sortIntegrationTime(now.Add(4 * time.Hour))},
		{9, "tie-fin-a", "LUOGU", now.Add(-12 * time.Hour), sortIntegrationTime(now.Add(-11 * time.Hour))},
		{10, "tie-fin-b", "LUOGU", now.Add(-12 * time.Hour), sortIntegrationTime(now.Add(-11 * time.Hour))},
		{11, "fin-new", "CODEFORCES", now.Add(-24 * time.Hour), sortIntegrationTime(now.Add(-23 * time.Hour))},
		{12, "fin-mid", "ATCODER", now.Add(-48 * time.Hour), sortIntegrationTime(now.Add(-47 * time.Hour))},
		{13, "fin-old", "CODEFORCES", now.Add(-72 * time.Hour), sortIntegrationTime(now.Add(-70 * time.Hour))},
	}
	for _, seed := range seeds {
		if _, err := pool.Exec(ctx, `INSERT INTO ojdata.contests
			(id, platform, external_contest_id, name, url, start_at, end_at)
			VALUES ($1, $2, $3, $4, '', $5, $6)`,
			sortIntegrationID(seed.n), seed.platform, seed.name, seed.name, seed.startAt, seed.endAt); err != nil {
			t.Fatalf("seed contest %s: %v", seed.name, err)
		}
	}

	wantOrder := []string{
		"run-open", "run-a", "end-now", "start-now", "up-soon",
		"tie-up-a", "tie-up-b", "up-later",
		"tie-fin-b", "tie-fin-a", "fin-new", "fin-mid", "fin-old",
	}
	wantPhase := map[string]string{
		"run-open": domain.PhaseRunning, "run-a": domain.PhaseRunning,
		"end-now": domain.PhaseRunning, "start-now": domain.PhaseRunning,
		"up-soon": domain.PhaseUpcoming, "tie-up-a": domain.PhaseUpcoming,
		"tie-up-b": domain.PhaseUpcoming, "up-later": domain.PhaseUpcoming,
	}
	clock := &sortIntegrationClock{now: now}
	svc := app.NewContestService(store, store, clock)
	principal := app.Principal{UserID: uuid.NewString(), Role: "STUDENT"}
	query := app.ContestQuery{UserID: principal.UserID, Limit: 1}

	page, err := svc.ListContests(ctx, principal, query)
	if err != nil {
		t.Fatalf("first contests page: %v", err)
	}
	if !page.Snapshot.Equal(now) {
		t.Fatalf("first snapshot = %v, want %v", page.Snapshot, now)
	}
	if len(page.Items) != 1 || page.Items[0].Row.Name != wantOrder[0] {
		t.Fatalf("first page = %+v, want only %s", page.Items, wantOrder[0])
	}
	got := []string{page.Items[0].Row.Name}
	gotPhase := []string{page.Items[0].Phase}
	last := page.Items[0]
	cursor := &app.ContestCursor{Finished: last.Phase == domain.PhaseFinished,
		Snapshot: page.Snapshot, StartAt: last.Row.StartAt, ID: last.Row.ID}

	// Cross two stage boundaries mid-scroll: the continuation cursor must keep
	// sorting and mapping phases at the first page's snapshot.
	clock.now = now.Add(2 * time.Hour)
	for i := 0; i < len(wantOrder)+2; i++ {
		page, err = svc.ListContests(ctx, principal, app.ContestQuery{UserID: principal.UserID, Limit: 1, After: cursor})
		if err != nil {
			t.Fatalf("contests page %d: %v", i+2, err)
		}
		if !page.Snapshot.Equal(now) {
			t.Fatalf("page %d snapshot = %v, want first-page %v", i+2, page.Snapshot, now)
		}
		if len(page.Items) == 0 {
			break
		}
		item := page.Items[0]
		got = append(got, item.Row.Name)
		gotPhase = append(gotPhase, item.Phase)
		cursor = &app.ContestCursor{Finished: item.Phase == domain.PhaseFinished,
			Snapshot: page.Snapshot, StartAt: item.Row.StartAt, ID: item.Row.ID}
	}
	if !slices.Equal(got, wantOrder) {
		t.Fatalf("limit=1 walk = %v, want %v", got, wantOrder)
	}
	for i, name := range got {
		want := domain.PhaseFinished
		if wantPhase[name] != "" {
			want = wantPhase[name]
		}
		if gotPhase[i] != want {
			t.Fatalf("pinned phase(%s) = %s, want %s", name, gotPhase[i], want)
		}
	}
	if got[0] != wantOrder[0] || len(got) != len(seeds) {
		t.Fatalf("walk length = %d, want %d", len(got), len(seeds))
	}

	// phase=FINISHED uses the pinned snapshot too: rows that finish later must
	// not leak into a scroll that started at `now`.
	clock.now = now
	page, err = svc.ListContests(ctx, principal, app.ContestQuery{UserID: principal.UserID, Limit: 1, Phase: "FINISHED"})
	if err != nil {
		t.Fatalf("first FINISHED page: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Row.Name != "tie-fin-b" {
		t.Fatalf("first FINISHED page = %+v, want tie-fin-b", page.Items)
	}
	finCursor := &app.ContestCursor{Finished: true, Snapshot: page.Snapshot,
		StartAt: page.Items[0].Row.StartAt, ID: page.Items[0].Row.ID}
	clock.now = now.Add(2 * time.Hour)
	finGot := []string{page.Items[0].Row.Name}
	for i := 0; i < len(seeds)+2; i++ {
		page, err = svc.ListContests(ctx, principal, app.ContestQuery{
			UserID: principal.UserID, Limit: 1, Phase: "FINISHED", After: finCursor,
		})
		if err != nil {
			t.Fatalf("FINISHED continuation %d: %v", i+2, err)
		}
		if len(page.Items) == 0 {
			break
		}
		finGot = append(finGot, page.Items[0].Row.Name)
		finCursor = &app.ContestCursor{Finished: true, Snapshot: page.Snapshot,
			StartAt: page.Items[0].Row.StartAt, ID: page.Items[0].Row.ID}
	}
	wantFinished := []string{"tie-fin-b", "tie-fin-a", "fin-new", "fin-mid", "fin-old"}
	if !slices.Equal(finGot, wantFinished) {
		t.Fatalf("FINISHED scroll at pinned snapshot = %v, want %v", finGot, wantFinished)
	}

	// platform filter is unchanged: only ATCODER rows, still in C0 order.
	clock.now = now
	atPage, err := svc.ListContests(ctx, principal, app.ContestQuery{UserID: principal.UserID, Limit: 10, Platform: "ATCODER"})
	if err != nil {
		t.Fatalf("ATCODER page: %v", err)
	}
	atNames := make([]string, 0, len(atPage.Items))
	for _, item := range atPage.Items {
		atNames = append(atNames, item.Row.Name)
	}
	wantAT := []string{"run-a", "up-later", "fin-mid"}
	if !slices.Equal(atNames, wantAT) {
		t.Fatalf("ATCODER page = %v, want %v", atNames, wantAT)
	}
}

func TestIntegrationCalendarListC0SnapshotPaging(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, store, pool, _ := newStackWithDB(t, now)
	ctx := context.Background()

	seeds := []struct {
		n          int
		platform   string
		externalID string
		startAt    time.Time
		endAt      time.Time
	}{
		{1, "NOWCODER", "run", now.Add(-2 * time.Hour), now.Add(time.Hour)},
		{2, "QOJ", "end-now", now.Add(-time.Hour), now},
		{3, "CODEFORCES", "start-now", now, now.Add(time.Hour)},
		{4, "CODEFORCES", "up", now.Add(time.Hour), now.Add(2 * time.Hour)},
		{5, "ATCODER", "tie-z", now.Add(2 * time.Hour), now.Add(3 * time.Hour)},
		{6, "CODEFORCES", "tie-a", now.Add(2 * time.Hour), now.Add(3 * time.Hour)},
		{7, "CODEFORCES", "tie-b", now.Add(2 * time.Hour), now.Add(3 * time.Hour)},
		{8, "CODEFORCES", "fin-tie-z", now.Add(-12 * time.Hour), now.Add(-11 * time.Hour)},
		{9, "CODEFORCES", "fin-tie-y", now.Add(-12 * time.Hour), now.Add(-11 * time.Hour)},
		{10, "ATCODER", "fin-tie-x", now.Add(-12 * time.Hour), now.Add(-11 * time.Hour)},
		{11, "ATCODER", "fin-new", now.Add(-24 * time.Hour), now.Add(-23 * time.Hour)},
		{12, "CODEFORCES", "fin-old", now.Add(-72 * time.Hour), now.Add(-70 * time.Hour)},
	}
	for _, seed := range seeds {
		if _, err := pool.Exec(ctx, `INSERT INTO ojdata.contest_calendar
			(id, platform, external_contest_id, title, start_at, end_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			sortIntegrationID(seed.n), seed.platform, seed.externalID, seed.externalID,
			seed.startAt, seed.endAt); err != nil {
			t.Fatalf("seed calendar %s: %v", seed.externalID, err)
		}
	}

	wantOrder := []string{
		"run", "end-now", "start-now", "up",
		"tie-z", "tie-a", "tie-b",
		"fin-tie-z", "fin-tie-y", "fin-tie-x", "fin-new", "fin-old",
	}
	wantPhase := map[string]string{
		"run": domain.PhaseRunning, "end-now": domain.PhaseRunning,
		"start-now": domain.PhaseRunning, "up": domain.PhaseUpcoming,
		"tie-z": domain.PhaseUpcoming, "tie-a": domain.PhaseUpcoming, "tie-b": domain.PhaseUpcoming,
	}
	clock := &sortIntegrationClock{now: now}
	svc := app.NewContestService(store, store, clock)
	principal := app.Principal{UserID: uuid.NewString(), Role: "STUDENT"}
	view := app.CalendarQueryView{From: now.Add(-100 * time.Hour), To: now.Add(100 * time.Hour), Limit: 1}

	page, err := svc.ListCalendar(ctx, principal, view)
	if err != nil {
		t.Fatalf("first calendar page: %v", err)
	}
	if !page.Snapshot.Equal(now) {
		t.Fatalf("first calendar snapshot = %v, want %v", page.Snapshot, now)
	}
	if len(page.Items) != 1 || page.Items[0].ExternalContestID != wantOrder[0] {
		t.Fatalf("first calendar page = %+v, want %s", page.Items, wantOrder[0])
	}
	got := []string{page.Items[0].ExternalContestID}
	gotPhase := []string{domain.CalendarPhase(page.Items[0].StartAt, page.Items[0].EndAt, page.Snapshot)}
	last := page.Items[0]
	cursor := &app.CalendarCursor{Finished: domain.CalendarFinished(last.EndAt, page.Snapshot),
		Snapshot: page.Snapshot, StartAt: last.StartAt, Platform: last.Platform, ExternalID: last.ExternalContestID}

	clock.now = now.Add(2 * time.Hour)
	for i := 0; i < len(wantOrder)+2; i++ {
		nextView := view
		nextView.After = cursor
		page, err = svc.ListCalendar(ctx, principal, nextView)
		if err != nil {
			t.Fatalf("calendar page %d: %v", i+2, err)
		}
		if !page.Snapshot.Equal(now) {
			t.Fatalf("calendar page %d snapshot = %v, want %v", i+2, page.Snapshot, now)
		}
		if len(page.Items) == 0 {
			break
		}
		item := page.Items[0]
		got = append(got, item.ExternalContestID)
		gotPhase = append(gotPhase, domain.CalendarPhase(item.StartAt, item.EndAt, page.Snapshot))
		cursor = &app.CalendarCursor{Finished: domain.CalendarFinished(item.EndAt, page.Snapshot),
			Snapshot: page.Snapshot, StartAt: item.StartAt, Platform: item.Platform, ExternalID: item.ExternalContestID}
	}
	if !slices.Equal(got, wantOrder) {
		t.Fatalf("limit=1 calendar walk = %v, want %v", got, wantOrder)
	}
	for i, externalID := range got {
		want := domain.PhaseFinished
		if wantPhase[externalID] != "" {
			want = wantPhase[externalID]
		}
		if gotPhase[i] != want {
			t.Fatalf("pinned calendar phase(%s) = %s, want %s", externalID, gotPhase[i], want)
		}
	}

	// The from/to window is applied before the order: dropping the oldest
	// finished row keeps the remaining C0 order unchanged.
	clock.now = now
	window := app.CalendarQueryView{From: now.Add(-30 * time.Hour), To: now.Add(100 * time.Hour), Limit: 50}
	wantWindow := wantOrder[:len(wantOrder)-1]
	page, err = svc.ListCalendar(ctx, principal, window)
	if err != nil {
		t.Fatalf("calendar window page: %v", err)
	}
	windowIDs := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		windowIDs = append(windowIDs, item.ExternalContestID)
	}
	if !slices.Equal(windowIDs, wantWindow) {
		t.Fatalf("from/to window = %v, want %v (fin-old excluded)", windowIDs, wantWindow)
	}

	// phase=RUNNING is also pinned: end-now/start-now would finish if the next
	// page used the advanced clock.
	clock.now = now
	page, err = svc.ListCalendar(ctx, principal, app.CalendarQueryView{
		From: now.Add(-100 * time.Hour), To: now.Add(100 * time.Hour), Limit: 1, Phase: "RUNNING",
	})
	if err != nil {
		t.Fatalf("first RUNNING calendar page: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ExternalContestID != "run" {
		t.Fatalf("first RUNNING page = %+v, want run", page.Items)
	}
	runCursor := &app.CalendarCursor{Finished: false, Snapshot: page.Snapshot,
		StartAt: page.Items[0].StartAt, Platform: page.Items[0].Platform, ExternalID: page.Items[0].ExternalContestID}
	clock.now = now.Add(2 * time.Hour)
	runGot := []string{"run"}
	for i := 0; i < len(seeds)+2; i++ {
		nextView := app.CalendarQueryView{
			From: now.Add(-100 * time.Hour), To: now.Add(100 * time.Hour), Limit: 1,
			Phase: "RUNNING", After: runCursor,
		}
		page, err = svc.ListCalendar(ctx, principal, nextView)
		if err != nil {
			t.Fatalf("RUNNING continuation %d: %v", i+2, err)
		}
		if len(page.Items) == 0 {
			break
		}
		runGot = append(runGot, page.Items[0].ExternalContestID)
		runCursor = &app.CalendarCursor{Finished: false, Snapshot: page.Snapshot,
			StartAt: page.Items[0].StartAt, Platform: page.Items[0].Platform, ExternalID: page.Items[0].ExternalContestID}
	}
	wantRunning := []string{"run", "end-now", "start-now"}
	if !slices.Equal(runGot, wantRunning) {
		t.Fatalf("RUNNING scroll at pinned snapshot = %v, want %v", runGot, wantRunning)
	}
}
