package app

// Personal statistics overview: the home-page numbers plus period-over-period
// AC and submission changes. Career numbers reuse the /statistics CAREER source
// (v_platform_totals sum, LeetCode snapshot included); windowed numbers count
// submission rows exactly like /statistics ac_submits/submits and therefore
// exclude LeetCode.

import (
	"context"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// PeriodComparison is one period's AC submits against the previous complete period.
type PeriodComparison struct {
	ACSubmits         int64
	PreviousACSubmits int64
	Delta             int64
	DeltaPercent      *float64
	Direction         string
}

// SubmitComparison is one period's submission count against the previous complete period.
type SubmitComparison struct {
	Submits         int64
	PreviousSubmits int64
	Delta           int64
	DeltaPercent    *float64
	Direction       string
}

// StatisticsOverviewSubmits is the /statistics/overview submits projection.
type StatisticsOverviewSubmits struct {
	Career int64
	Today  int64
	Year   SubmitComparison
	Month  SubmitComparison
	Week   SubmitComparison
}

// StatisticsOverview is the /statistics/overview projection.
type StatisticsOverview struct {
	UserID               string
	CareerACSubmits      int64
	CareerSolvedProblems int64
	TodayACSubmits       int64
	Year                 PeriodComparison
	Month                PeriodComparison
	Week                 PeriodComparison
	Submits              StatisticsOverviewSubmits
	Availability         domain.Availability
}

// Overview returns the home-page numbers for one user (self or staff).
func (s *StatisticsService) Overview(ctx context.Context, principal Principal, userID string) (StatisticsOverview, error) {
	if err := requireSelfOrStaff(principal, userID); err != nil {
		return StatisticsOverview{}, err
	}
	now := s.now()
	career, err := s.repo.CareerTotals(ctx, userID)
	if err != nil {
		return StatisticsOverview{}, err
	}
	todayFrom, todayTo := domain.StartOfPeriod("TODAY", now)
	today, err := s.repo.PeriodTotals(ctx, userID, todayFrom, todayTo)
	if err != nil {
		return StatisticsOverview{}, err
	}
	year, yearSubmits, err := s.overviewPeriod(ctx, userID, "YEAR", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	month, monthSubmits, err := s.overviewPeriod(ctx, userID, "MONTH", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	week, weekSubmits, err := s.overviewPeriod(ctx, userID, "WEEK", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	return StatisticsOverview{
		UserID: userID, CareerACSubmits: career.ACSubmits, CareerSolvedProblems: career.Solved,
		TodayACSubmits: today.ACSubmits, Year: year, Month: month, Week: week,
		Submits: StatisticsOverviewSubmits{
			Career: career.Submits, Today: today.Submits,
			Year: yearSubmits, Month: monthSubmits, Week: weekSubmits,
		},
		Availability: domain.StatisticsAvailability(),
	}, nil
}

// overviewPeriod compares the current natural period to date with the previous
// complete natural period of the same kind, for AC and for submissions.
func (s *StatisticsService) overviewPeriod(ctx context.Context, userID, period string, now time.Time) (PeriodComparison, SubmitComparison, error) {
	from, to := domain.StartOfPeriod(period, now)
	current, err := s.repo.PeriodTotals(ctx, userID, from, to)
	if err != nil {
		return PeriodComparison{}, SubmitComparison{}, err
	}
	prevFrom, prevTo, ok := domain.PreviousPeriod(period, now)
	if !ok {
		return PeriodComparison{}, SubmitComparison{}, problem.ErrInternal("统计周期无效。")
	}
	previous, err := s.repo.PeriodTotals(ctx, userID, prevFrom, prevTo)
	if err != nil {
		return PeriodComparison{}, SubmitComparison{}, err
	}
	delta, percent, direction := domain.Change(current.ACSubmits, previous.ACSubmits)
	ac := PeriodComparison{ACSubmits: current.ACSubmits, PreviousACSubmits: previous.ACSubmits,
		Delta: delta, DeltaPercent: percent, Direction: direction}
	submitDelta, submitPercent, submitDirection := domain.Change(current.Submits, previous.Submits)
	submits := SubmitComparison{Submits: current.Submits, PreviousSubmits: previous.Submits,
		Delta: submitDelta, DeltaPercent: submitPercent, Direction: submitDirection}
	return ac, submits, nil
}
