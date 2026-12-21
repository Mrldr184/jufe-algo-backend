package app

// Personal statistics overview: the six home-page numbers plus period-over-period
// AC changes. Career numbers reuse the /statistics CAREER source (v_platform_totals
// sum, LeetCode snapshot included); windowed numbers count submission rows exactly
// like /statistics ac_submits and therefore exclude LeetCode.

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

// StatisticsOverview is the /statistics/overview projection.
type StatisticsOverview struct {
	UserID               string
	CareerACSubmits      int64
	CareerSolvedProblems int64
	TodayACSubmits       int64
	Year                 PeriodComparison
	Month                PeriodComparison
	Week                 PeriodComparison
	Availability         domain.Availability
}

// Overview returns the six home-page numbers for one user (self or staff).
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
	year, err := s.overviewPeriod(ctx, userID, "YEAR", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	month, err := s.overviewPeriod(ctx, userID, "MONTH", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	week, err := s.overviewPeriod(ctx, userID, "WEEK", now)
	if err != nil {
		return StatisticsOverview{}, err
	}
	return StatisticsOverview{
		UserID: userID, CareerACSubmits: career.ACSubmits, CareerSolvedProblems: career.Solved,
		TodayACSubmits: today.ACSubmits, Year: year, Month: month, Week: week,
		Availability: domain.StatisticsAvailability(),
	}, nil
}

// overviewPeriod compares the current natural period to date with the previous
// complete natural period of the same kind.
func (s *StatisticsService) overviewPeriod(ctx context.Context, userID, period string, now time.Time) (PeriodComparison, error) {
	from, to := domain.StartOfPeriod(period, now)
	current, err := s.repo.PeriodTotals(ctx, userID, from, to)
	if err != nil {
		return PeriodComparison{}, err
	}
	prevFrom, prevTo, ok := domain.PreviousPeriod(period, now)
	if !ok {
		return PeriodComparison{}, problem.ErrInternal("统计周期无效。")
	}
	previous, err := s.repo.PeriodTotals(ctx, userID, prevFrom, prevTo)
	if err != nil {
		return PeriodComparison{}, err
	}
	delta, percent, direction := domain.ACChange(current.ACSubmits, previous.ACSubmits)
	return PeriodComparison{ACSubmits: current.ACSubmits, PreviousACSubmits: previous.ACSubmits,
		Delta: delta, DeltaPercent: percent, Direction: direction}, nil
}
