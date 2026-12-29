package ojd_test

// L2：主页个人统计总览的六项数值与上期对比口径（不依赖 PostgreSQL）。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

type overviewWindow struct {
	from, to time.Time
	ac       int64
	submits  int64
}

type overviewRepo struct {
	fakeReadRepo
	career  app.Totals
	windows []overviewWindow
	periods []overviewWindow
	careerN int
}

func (r *overviewRepo) CareerTotals(context.Context, string) (app.Totals, error) {
	r.careerN++
	return r.career, nil
}

func (r *overviewRepo) PeriodTotals(_ context.Context, _ string, from, to time.Time) (app.Totals, error) {
	r.periods = append(r.periods, overviewWindow{from: from, to: to})
	for _, window := range r.windows {
		if window.from.Equal(from) && window.to.Equal(to) {
			return app.Totals{ACSubmits: window.ac, Solved: window.ac, Submits: window.submits}, nil
		}
	}
	return app.Totals{}, nil
}

func overviewFixture() (*overviewRepo, *app.StatisticsService) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	sh := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	}
	repo := &overviewRepo{
		career: app.Totals{Solved: 21, ACSubmits: 25, Submits: 50},
		windows: []overviewWindow{
			{sh(2026, 12, 8), now, 2, 7},              // today
			{sh(2026, 1, 1), now, 10, 20},             // this year to date
			{sh(2025, 1, 1), sh(2026, 1, 1), 8, 5},    // previous full year
			{sh(2026, 12, 1), now, 5, 9},              // this month to date
			{sh(2026, 11, 1), sh(2026, 12, 1), 4, 12}, // previous full month
			{sh(2026, 12, 7), now, 3, 6},              // this week to date (Monday)
			{sh(2026, 11, 30), sh(2026, 12, 7), 6, 1}, // previous Monday-Sunday
		},
	}
	return repo, app.NewStatisticsService(repo, fixedOJDClock{now: now}, nil)
}

func TestStatisticsOverviewSixNumbersAndComparison(t *testing.T) {
	repo, svc := overviewFixture()
	principal := app.Principal{UserID: "user-1", Role: "STUDENT"}
	got, err := svc.Overview(context.Background(), principal, "user-1")
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if got.CareerACSubmits != 25 || got.CareerSolvedProblems != 21 || got.TodayACSubmits != 2 {
		t.Fatalf("career/today = %d/%d/%d, want 25/21/2", got.CareerACSubmits, got.CareerSolvedProblems, got.TodayACSubmits)
	}
	if repo.careerN != 1 {
		t.Fatalf("CareerTotals calls = %d, want 1", repo.careerN)
	}
	if len(repo.periods) != 7 {
		t.Fatalf("PeriodTotals calls = %d, want 7 (today + 3 current + 3 previous)", len(repo.periods))
	}
	assertComparison(t, "year", got.Year, 10, 8, 2, 25, "UP")
	assertComparison(t, "month", got.Month, 5, 4, 1, 25, "UP")
	assertComparison(t, "week", got.Week, 3, 6, -3, -50, "DOWN")
	if got.Submits.Career != 50 || got.Submits.Today != 7 {
		t.Fatalf("submits career/today = %d/%d, want 50/7 (career and today totals, not AC counts)",
			got.Submits.Career, got.Submits.Today)
	}
	assertSubmitComparison(t, "year", got.Submits.Year, 20, 5, 15, 300, "UP")
	assertSubmitComparison(t, "month", got.Submits.Month, 9, 12, -3, -25, "DOWN")
	assertSubmitComparison(t, "week", got.Submits.Week, 6, 1, 5, 500, "UP")
	if len(got.Availability.ExcludedPlatforms) != 1 || got.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("availability = %+v, want LEETCODE excluded", got.Availability)
	}
}

func assertComparison(t *testing.T, label string, got app.PeriodComparison, current, previous, delta int64, percent float64, direction string) {
	t.Helper()
	if got.ACSubmits != current || got.PreviousACSubmits != previous || got.Delta != delta || got.Direction != direction {
		t.Fatalf("%s = %+v, want current=%d previous=%d delta=%d direction=%s", label, got, current, previous, delta, direction)
	}
	if got.DeltaPercent == nil || *got.DeltaPercent != percent {
		t.Fatalf("%s delta_percent = %v, want %v", label, got.DeltaPercent, percent)
	}
}

func assertSubmitComparison(t *testing.T, label string, got app.SubmitComparison, current, previous, delta int64, percent float64, direction string) {
	t.Helper()
	if got.Submits != current || got.PreviousSubmits != previous || got.Delta != delta || got.Direction != direction {
		t.Fatalf("%s = %+v, want current=%d previous=%d delta=%d direction=%s", label, got, current, previous, delta, direction)
	}
	if got.DeltaPercent == nil || *got.DeltaPercent != percent {
		t.Fatalf("%s delta_percent = %v, want %v", label, got.DeltaPercent, percent)
	}
}

func TestStatisticsOverviewPreviousZeroHasNoPercent(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	sh := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	}
	repo := &overviewRepo{windows: []overviewWindow{
		{sh(2026, 12, 8), now, 0, 2}, {sh(2026, 1, 1), now, 0, 5}, {sh(2025, 1, 1), sh(2026, 1, 1), 0, 0},
		{sh(2026, 12, 1), now, 4, 0}, {sh(2026, 11, 1), sh(2026, 12, 1), 0, 3},
		{sh(2026, 12, 7), now, 0, 0}, {sh(2026, 11, 30), sh(2026, 12, 7), 2, 0},
	}}
	svc := app.NewStatisticsService(repo, fixedOJDClock{now: now}, nil)
	got, err := svc.Overview(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"}, "user-1")
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if got.Year.DeltaPercent != nil || got.Year.Direction != "FLAT" || got.Year.Delta != 0 {
		t.Fatalf("year zero/zero = %+v, want delta 0, null percent, FLAT", got.Year)
	}
	if got.Month.DeltaPercent != nil || got.Month.Direction != "UP" || got.Month.Delta != 4 {
		t.Fatalf("month 4/0 = %+v, want delta 4, null percent, UP", got.Month)
	}
	if got.Week.DeltaPercent == nil || *got.Week.DeltaPercent != -100 || got.Week.Direction != "DOWN" || got.Week.Delta != -2 {
		t.Fatalf("week 0/2 = %+v, want delta -2, -100 percent, DOWN", got.Week)
	}
	if got.Submits.Today != 2 || got.Submits.Career != 0 {
		t.Fatalf("submits today/career = %d/%d, want 2/0", got.Submits.Today, got.Submits.Career)
	}
	if got.Submits.Year.DeltaPercent != nil || got.Submits.Year.Direction != "UP" || got.Submits.Year.Delta != 5 {
		t.Fatalf("submits year 5/0 = %+v, want delta 5, null percent, UP", got.Submits.Year)
	}
	if got.Submits.Month.DeltaPercent == nil || *got.Submits.Month.DeltaPercent != -100 || got.Submits.Month.Direction != "DOWN" || got.Submits.Month.Delta != -3 {
		t.Fatalf("submits month 0/3 = %+v, want delta -3, -100 percent, DOWN", got.Submits.Month)
	}
	if got.Submits.Week.DeltaPercent != nil || got.Submits.Week.Direction != "FLAT" || got.Submits.Week.Delta != 0 {
		t.Fatalf("submits week 0/0 = %+v, want delta 0, null percent, FLAT", got.Submits.Week)
	}
}

func TestStatisticsOverviewAuthorization(t *testing.T) {
	_, svc := overviewFixture()
	student := app.Principal{UserID: "user-1", Role: "STUDENT"}
	if _, err := svc.Overview(context.Background(), student, "user-2"); err == nil {
		t.Fatal("student reading another user's overview must be refused")
	}
	if _, err := svc.Overview(context.Background(), app.Principal{}, "user-1"); err == nil {
		t.Fatal("anonymous overview read must be refused")
	}
	for _, role := range []string{"ASSISTANT", "TEACHER", "ADMIN"} {
		if _, err := svc.Overview(context.Background(), app.Principal{UserID: "staff-1", Role: role}, "user-1"); err != nil {
			t.Errorf("%s reading user overview: %v", role, err)
		}
	}
}
