package app

// Statistics read use cases: /statistics, /statistics/heatmap, /statistics/platforms.
//
// All numbers come from OJD (08 §1) and the LeetCode exception is expressed with
// availability flags + null, never by fabricating zeros.

import (
	"context"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"
)

// StatisticsService serves the personal statistics endpoints.
type StatisticsService struct {
	repo ReadRepo
	now  func() time.Time
}

// NewStatisticsService builds the statistics use case (now is injectable).
func NewStatisticsService(repo ReadRepo, clock Clock) *StatisticsService {
	return &StatisticsService{repo: repo, now: clock.Now}
}

// Statistics returns the aggregate metrics for one period.
func (s *StatisticsService) Statistics(ctx context.Context, principal Principal, userID, period string) (Statistics, error) {
	if err := requireSelfOrStaff(principal, userID); err != nil {
		return Statistics{}, err
	}
	period = normalizePeriod(period)
	result := Statistics{UserID: userID, Period: period,
		Availability: domain.StatisticsAvailability()}
	if err := s.fillCareer(ctx, userID, &result); err != nil {
		return Statistics{}, err
	}
	from, to := domain.StartOfPeriod(period, s.now())
	result.PeriodAC = result.CareerAC
	result.PeriodSubmits = s.totalSubmits(ctx, userID)
	if period != "CAREER" {
		if err := s.fillPeriod(ctx, userID, from, to, &result); err != nil {
			return Statistics{}, err
		}
	} else {
		// active_days = "窗口内有提交的上海自然日数" (08 §1); the CAREER window is
		// all history, so it must be filled like every other period instead of
		// staying at the zero value (GOLDEN-REPORT D9). LeetCode has no submission
		// rows, so its aggregate days never count — same as the windowed periods.
		activeDays, err := s.repo.CountActiveDays(ctx, userID, from, to)
		if err != nil {
			return Statistics{}, err
		}
		result.ActiveDays = activeDays
	}
	last, err := s.repo.LastSubmitAt(ctx, userID)
	if err != nil {
		return Statistics{}, err
	}
	result.LastSubmitAt = last
	// period_ac_rate (08 §1): numerator and denominator are both submission rows,
	// exclude LeetCode, and come from the same window. The denominator is
	// deliberately NOT result.PeriodSubmits: that metric adds the LeetCode
	// platform daily aggregate, which would understate the rate.
	acSubmits, err := s.repo.CountPeriodACSubmits(ctx, userID, from, to)
	if err != nil {
		return Statistics{}, err
	}
	submits, err := s.repo.CountPeriodSubmissionsNonLeetCode(ctx, userID, from, to)
	if err != nil {
		return Statistics{}, err
	}
	result.PeriodACRate = domain.ACRate(acSubmits, submits)
	return result, nil
}

// fillCareer applies the 08 §1 career_ac rule (non-LL solved + LL GREATEST).
func (s *StatisticsService) fillCareer(ctx context.Context, userID string, result *Statistics) error {
	solved, err := s.repo.CountSolvedProblems(ctx, userID)
	if err != nil {
		return err
	}
	rows, err := s.repo.PlatformStats(ctx, userID)
	if err != nil {
		return err
	}
	var leetCodeTotal int64
	for _, row := range rows {
		if row.Platform == "LEETCODE" {
			leetCodeTotal = row.TotalAC
		}
	}
	leetCodeSolved, err := s.repo.CountSolvedByPlatform(ctx, userID, "LEETCODE")
	if err != nil {
		return err
	}
	result.SolvedProblems = solved
	result.CareerAC = domain.CareerAC(solved-leetCodeSolved, leetCodeTotal, leetCodeSolved)
	return nil
}

// fillPeriod fills the windowed metrics (AC excludes LeetCode, 08 §1).
func (s *StatisticsService) fillPeriod(ctx context.Context, userID string, from, to time.Time, result *Statistics) error {
	ac, err := s.repo.CountPeriodAC(ctx, userID, from, to)
	if err != nil {
		return err
	}
	submits, err := s.repo.CountPeriodSubmissions(ctx, userID, from, to)
	if err != nil {
		return err
	}
	activeDays, err := s.repo.CountActiveDays(ctx, userID, from, to)
	if err != nil {
		return err
	}
	daily, err := s.repo.ListDailyStats(ctx, userID, toShanghaiDates(from), toShanghaiDates(to))
	if err != nil {
		return err
	}
	result.PeriodAC = ac
	result.PeriodSubmits = submits + sumDaily(daily)
	result.ActiveDays = activeDays
	return nil
}

// totalSubmits sums lifetime totals from platform_stats (covers LeetCode).
func (s *StatisticsService) totalSubmits(ctx context.Context, userID string) int64 {
	rows, err := s.repo.PlatformStats(ctx, userID)
	if err != nil {
		return 0
	}
	var total int64
	for _, row := range rows {
		total += row.TotalSubmits
	}
	return total
}

// Heatmap returns per-day counts for the Asia/Shanghai date range.
func (s *StatisticsService) Heatmap(ctx context.Context, principal Principal, userID string,
	from, to time.Time, mode string) (Heatmap, error) {
	if err := requireSelfOrStaff(principal, userID); err != nil {
		return Heatmap{}, err
	}
	from, to = startOfDate(from), startOfDate(to)
	if err := domain.ValidateRange(from, to); err != nil {
		return Heatmap{}, err
	}
	mode = strings.ToUpper(strings.TrimSpace(mode))
	if mode != "AC" {
		mode = "SUBMIT"
	}
	result := Heatmap{From: from, To: to, Mode: mode,
		Availability: domain.StatisticsAvailability()}
	fromInstant, toInstant := domain.StartOfDay(from.Year(), from.Month(), from.Day()),
		domain.StartOfDay(to.Year(), to.Month(), to.Day()).AddDate(0, 0, 1)
	counts, err := s.heatmapCounts(ctx, userID, mode, fromInstant, toInstant)
	if err != nil {
		return Heatmap{}, err
	}
	result.Days = domain.HeatmapCounting(from, to, counts)
	result.TotalSubmits = sumCounts(counts)
	if mode == "AC" {
		total := result.TotalSubmits
		result.TotalAC = &total
	}
	return result, nil
}

// heatmapCounts folds submissions (+ aggregate daily stats in SUBMIT mode).
func (s *StatisticsService) heatmapCounts(ctx context.Context, userID, mode string,
	fromInstant, toInstant time.Time) (map[string]int64, error) {
	counts, err := s.repo.AggregateSubmitDays(ctx, userID, fromInstant, toInstant)
	if err != nil {
		return nil, err
	}
	if mode == "AC" {
		return s.repo.AggregateACDays(ctx, userID, fromInstant, toInstant)
	}
	daily, err := s.repo.ListDailyStats(ctx, userID,
		toShanghaiDates(fromInstant), toShanghaiDates(toInstant))
	if err != nil {
		return nil, err
	}
	for _, row := range daily {
		counts[row.Date.Format("2006-01-02")] += int64(row.Submits)
	}
	return counts, nil
}

// Platforms returns one row per supported platform (08 §2.1 力扣例外).
func (s *StatisticsService) Platforms(ctx context.Context, principal Principal, userID string) ([]PlatformRow, error) {
	if err := requireSelfOrStaff(principal, userID); err != nil {
		return nil, err
	}
	rows, err := s.repo.PlatformStats(ctx, userID)
	if err != nil {
		return nil, err
	}
	byPlatform := make(map[string]PlatformStatRow, len(rows))
	for _, row := range rows {
		byPlatform[row.Platform] = row
	}
	platforms := domain.Platforms()
	out := make([]PlatformRow, 0, len(platforms))
	for _, p := range platforms {
		code := domain.DBPlatform(p)
		aggregateOnly := domain.IsAggregateOnly(p)
		item := PlatformRow{Platform: code, Bound: false,
			SubmitHistoryAvailable: !aggregateOnly, DailyACAvailable: !aggregateOnly}
		if stat, ok := byPlatform[code]; ok {
			item.Bound = true
			totalAC, totalSubmits, acSubmits := stat.TotalAC, stat.TotalSubmits, stat.ACSubmits
			updated := stat.UpdatedAt
			item.TotalAC, item.TotalSubmits, item.ACSubmits, item.UpdatedAt = &totalAC, &totalSubmits, &acSubmits, &updated
		}
		out = append(out, item)
	}
	return out, nil
}

func normalizePeriod(period string) string {
	switch strings.ToUpper(strings.TrimSpace(period)) {
	case "TODAY", "WEEK", "MONTH", "YEAR":
		return strings.ToUpper(strings.TrimSpace(period))
	default:
		return "CAREER"
	}
}

func startOfDate(t time.Time) time.Time {
	local := t.In(domain.Shanghai)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, domain.Shanghai)
}

func toShanghaiDates(t time.Time) time.Time {
	local := t.In(domain.Shanghai)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, domain.Shanghai)
}

func sumDaily(rows []DailyStat) int64 {
	var total int64
	for _, row := range rows {
		total += int64(row.Submits)
	}
	return total
}

func sumCounts(counts map[string]int64) int64 {
	var total int64
	for _, value := range counts {
		total += value
	}
	return total
}

// errUnauthenticated is shared by handlers that need a session principal.
var errUnauthenticated = problem.ErrUnauthenticated("请先登录。")
