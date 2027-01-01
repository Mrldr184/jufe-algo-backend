package app_test

// Contest backfill unit tests (OJD side): ordering is the write-priority policy
// (calendar first), inferred names/times prefer the calendar, and a replay reports
// zero new rows.

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

type backfillClock struct{ now time.Time }

func (c backfillClock) Now() time.Time                  { return c.now }
func (c backfillClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type fakeBackfillRepo struct {
	calendar    []app.CalendarContestCandidate
	calendarErr error
	submissions []app.SubmissionContestCandidate
	submitErr   error

	inserted       []app.ContestWrite
	insertResults  []bool
	insertErr      error
	participation  int64
	participationE error
	participationH int
}

func (f *fakeBackfillRepo) ListCalendarContestCandidates(context.Context) ([]app.CalendarContestCandidate, error) {
	return f.calendar, f.calendarErr
}

func (f *fakeBackfillRepo) ListSubmissionContestCandidates(context.Context) ([]app.SubmissionContestCandidate, error) {
	return f.submissions, f.submitErr
}

func (f *fakeBackfillRepo) InsertContestIfAbsent(_ context.Context, contest app.ContestWrite, _ time.Time) (bool, error) {
	index := len(f.inserted)
	f.inserted = append(f.inserted, contest)
	if f.insertErr != nil {
		return false, f.insertErr
	}
	if index < len(f.insertResults) {
		return f.insertResults[index], nil
	}
	return true, nil
}

func (f *fakeBackfillRepo) BackfillContestParticipations(context.Context) (int64, error) {
	f.participationH++
	return f.participation, f.participationE
}

type fakeBackfillTx struct {
	calls int
	err   error
}

func (t *fakeBackfillTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	t.calls++
	if t.err != nil {
		return t.err
	}
	return fn(ctx)
}

func fixedInstant(hour int) time.Time {
	return time.Date(2026, 12, 10, hour, 0, 0, 0, time.UTC)
}

func TestContestBackfillRunProjectsCalendarFirst(t *testing.T) {
	now := fixedInstant(12)
	calendarStart := fixedInstant(9)
	calendarEnd := calendarStart.Add(2 * time.Hour)
	submitStart := fixedInstant(9).Add(5 * time.Minute)
	submitEnd := submitStart.Add(90 * time.Minute)
	repo := &fakeBackfillRepo{
		calendar: []app.CalendarContestCandidate{{
			Platform: "CODEFORCES", ExternalContestID: "1900",
			Title: "Codeforces Round 1900 (Div. 2)", URL: "https://codeforces.com/contest/1900",
			StartAt: calendarStart, EndAt: calendarEnd,
		}},
		submissions: []app.SubmissionContestCandidate{
			{ // calendar knows this contest: calendar title/time must win
				Platform: "ATCODER", ExternalContestID: "abc380",
				CalendarTitle: "AtCoder Beginner Contest 380", CalendarURL: "https://atcoder.jp/contests/abc380",
				CalendarStartAt: &calendarStart, CalendarEndAt: &calendarEnd,
				FirstSubmitAt: submitStart, LastSubmitAt: submitEnd, ProblemCount: 4,
			},
			{ // no calendar row: deterministic synthesized name + submission span
				Platform: "NOWCODER", ExternalContestID: "555",
				FirstSubmitAt: submitStart, LastSubmitAt: submitEnd, ProblemCount: 2,
			},
		},
		participation: 7,
	}
	tx := &fakeBackfillTx{}
	service := app.NewContestBackfillService(repo, tx, backfillClock{now: now})

	run, err := service.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if tx.calls != 1 {
		t.Fatalf("tx calls = %d, want 1 (one pass is one transaction)", tx.calls)
	}
	if run.Projected != 1 || run.Inferred != 2 || run.Participations != 7 {
		t.Fatalf("run = %+v, want projected=1 inferred=2 participations=7", run)
	}
	if len(repo.inserted) != 3 {
		t.Fatalf("inserted contests = %d, want 3", len(repo.inserted))
	}

	projected := repo.inserted[0]
	if projected.Name != "Codeforces Round 1900 (Div. 2)" || projected.TotalCount != 0 {
		t.Errorf("calendar projection = %+v, want calendar title and total_count 0", projected)
	}
	if !projected.StartAt.Equal(calendarStart) || projected.EndAt == nil || !projected.EndAt.Equal(calendarEnd) {
		t.Errorf("calendar projection times = %v..%v", projected.StartAt, projected.EndAt)
	}

	fromCalendar := repo.inserted[1]
	if fromCalendar.Name != "AtCoder Beginner Contest 380" || fromCalendar.URL != "https://atcoder.jp/contests/abc380" {
		t.Errorf("inferred contest with calendar = %+v, want calendar metadata", fromCalendar)
	}
	if !fromCalendar.StartAt.Equal(calendarStart) || fromCalendar.EndAt == nil || !fromCalendar.EndAt.Equal(calendarEnd) {
		t.Errorf("inferred calendar times = %v..%v, want calendar window", fromCalendar.StartAt, fromCalendar.EndAt)
	}

	inferred := repo.inserted[2]
	if inferred.Name != "NowCoder 555" {
		t.Errorf("synthetic name = %q, want %q", inferred.Name, "NowCoder 555")
	}
	if !inferred.StartAt.Equal(submitStart) || inferred.EndAt == nil || !inferred.EndAt.Equal(submitEnd) {
		t.Errorf("synthetic times = %v..%v, want submission span", inferred.StartAt, inferred.EndAt)
	}
	if inferred.TotalCount != 2 {
		t.Errorf("synthetic total_count = %d, want the distinct problem count 2", inferred.TotalCount)
	}
}

func TestContestBackfillSyntheticNamesUsePlatformLabels(t *testing.T) {
	cases := map[string]string{
		"CODEFORCES": "Codeforces 1",
		"ATCODER":    "AtCoder 1",
		"NOWCODER":   "NowCoder 1",
		"LUOGU":      "洛谷 1",
		"QOJ":        "QOJ 1",
		"LEETCODE":   "力扣 1",
	}
	for platform, want := range cases {
		repo := &fakeBackfillRepo{submissions: []app.SubmissionContestCandidate{{
			Platform: platform, ExternalContestID: "1",
			FirstSubmitAt: fixedInstant(9), LastSubmitAt: fixedInstant(10), ProblemCount: 1,
		}}}
		service := app.NewContestBackfillService(repo, &fakeBackfillTx{}, backfillClock{now: fixedInstant(12)})
		if _, err := service.Run(context.Background()); err != nil {
			t.Fatalf("%s: Run: %v", platform, err)
		}
		if len(repo.inserted) != 1 || repo.inserted[0].Name != want {
			t.Fatalf("%s: inserted = %+v, want name %q", platform, repo.inserted, want)
		}
	}
}

func TestContestBackfillCountsOnlyInsertedRows(t *testing.T) {
	repo := &fakeBackfillRepo{
		calendar: []app.CalendarContestCandidate{{Platform: "CODEFORCES", ExternalContestID: "1900",
			Title: "CF 1900", StartAt: fixedInstant(9), EndAt: fixedInstant(11)}},
		submissions: []app.SubmissionContestCandidate{{Platform: "ATCODER", ExternalContestID: "abc380",
			FirstSubmitAt: fixedInstant(9), LastSubmitAt: fixedInstant(10), ProblemCount: 1}},
		insertResults: []bool{false, false}, // another writer stored them first
	}
	service := app.NewContestBackfillService(repo, &fakeBackfillTx{}, backfillClock{now: fixedInstant(12)})
	run, err := service.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if run.Projected != 0 || run.Inferred != 0 {
		t.Fatalf("run = %+v, want no new rows counted", run)
	}
}

func TestContestBackfillSurfacesRepoFailures(t *testing.T) {
	cases := map[string]*fakeBackfillRepo{
		"calendar list":       {calendarErr: errors.New("calendar down")},
		"submission list":     {submitErr: errors.New("submissions down")},
		"contest insert":      {calendar: []app.CalendarContestCandidate{{Platform: "CODEFORCES", ExternalContestID: "1900", Title: "CF", StartAt: fixedInstant(9), EndAt: fixedInstant(10)}}, insertErr: errors.New("insert down")},
		"participation write": {participationE: errors.New("participations down")},
	}
	for name, repo := range cases {
		tx := &fakeBackfillTx{}
		service := app.NewContestBackfillService(repo, tx, backfillClock{now: fixedInstant(12)})
		if _, err := service.Run(context.Background()); err == nil {
			t.Fatalf("%s: Run returned nil error", name)
		}
	}
}

func TestContestBackfillTxFailureReturnsNoRun(t *testing.T) {
	tx := &fakeBackfillTx{err: errors.New("commit failed")}
	service := app.NewContestBackfillService(&fakeBackfillRepo{}, tx, backfillClock{now: fixedInstant(12)})
	if _, err := service.Run(context.Background()); err == nil {
		t.Fatal("Run must surface the transaction failure")
	}
}
