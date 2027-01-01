package app

import (
	"context"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// Statistics read use cases: /statistics, /statistics/heatmap, /statistics/platforms.
//
// Three metrics only (《统计怎么算》): 已解决题数 / AC 次数 / 提交次数. Every number comes
// from the ojdata views — never from a stored aggregate. The LeetCode exception
// (no submission history) is expressed with availability flags + null, never by
// fabricating zeros: CAREER includes LeetCode through v_platform_totals, while
// every windowed period counts submission rows and therefore excludes it.

// StatisticsService serves the personal statistics endpoints.
type StatisticsService struct {
	repo  ReadRepo
	bound BoundPlatformSource
	now   func() time.Time
}

// NewStatisticsService builds the statistics use case (now is injectable). bound
// supplies the binding relation behind PlatformRow.Bound; a nil source (tests
// that do not exercise /statistics/platforms) reports no bound platform.
func NewStatisticsService(repo ReadRepo, clock clock.Clock, bound BoundPlatformSource) *StatisticsService {
	return &StatisticsService{repo: repo, bound: bound, now: clock.Now}
}

// Statistics returns the three metrics for one period.
func (s *StatisticsService) Statistics(ctx context.Context, principal Principal, userID, period string) (Statistics, error) {
	if err := requireSelfOrStaff(principal, userID); err != nil {
		return Statistics{}, err
	}
	period = normalizePeriod(period)
	from, to := domain.StartOfPeriod(period, s.now())
	totals, err := s.periodTotals(ctx, userID, period, from, to)
	if err != nil {
		return Statistics{}, err
	}
	// active_days = "窗口内有提交的上海自然日数" (《统计怎么算》). The CAREER window is all
	// history, so it is filled like every other period instead of staying at the
	// zero value. LeetCode has no submission rows, so its days
	// never count — same as the windowed periods.
	activeDays, err := s.repo.CountActiveDays(ctx, userID, from, to)
	if err != nil {
		return Statistics{}, err
	}
	last, err := s.repo.LastSubmitAt(ctx, userID)
	if err != nil {
		return Statistics{}, err
	}
	return Statistics{UserID: userID, Period: period,
		SolvedProblems: totals.Solved, ACSubmits: totals.ACSubmits, Submits: totals.Submits,
		ActiveDays: activeDays, LastSubmitAt: last,
		Availability: domain.StatisticsAvailability()}, nil
}

// periodTotals reads the three metrics for one period: CAREER sums the view,
// every other period counts the submission rows inside the window.
func (s *StatisticsService) periodTotals(ctx context.Context, userID, period string,
	from, to time.Time) (Totals, error) {
	if period == "CAREER" {
		return s.repo.CareerTotals(ctx, userID)
	}
	return s.repo.PeriodTotals(ctx, userID, from, to)
}

// Heatmap returns per-day counts for the Asia/Shanghai date range.
//
// Both modes read submission rows only; LeetCode has no history, so it never
// appears in either mode (《统计怎么算》).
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

// heatmapCounts folds submission rows into Shanghai days.
func (s *StatisticsService) heatmapCounts(ctx context.Context, userID, mode string,
	fromInstant, toInstant time.Time) (map[string]int64, error) {
	counts, err := s.repo.AggregateSubmitDays(ctx, userID, fromInstant, toInstant)
	if err != nil {
		return nil, err
	}
	if mode == "AC" {
		return s.repo.AggregateACDays(ctx, userID, fromInstant, toInstant)
	}
	return counts, nil
}

// Platforms returns one row per supported platform (《用户与登录》 力扣例外).
//
// Bound is decided by the OJI binding relation. A bound platform always carries
// the three numbers (0 when no facts have been ingested yet); an unbound platform
// leaves them null, so the frontend never mistakes "not linked" for "zero solved".
// Snapshot platforms (LeetCode) also carry the 24h delta triple: the baseline is
// the newest observation at or before now-24h, so "+K" means "K more AC than the
// last summary that is at least a day old" — null, not 0, when there is none.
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
	observed, err := s.repo.PlatformSnapshotTimes(ctx, userID)
	if err != nil {
		return nil, err
	}
	baselines, err := s.repo.PlatformSnapshotBaselines(ctx, userID, domain.SnapshotBaselineCutoff(s.now()))
	if err != nil {
		return nil, err
	}
	bound, err := s.boundPlatforms(ctx, userID)
	if err != nil {
		return nil, err
	}
	platforms := domain.Platforms()
	out := make([]PlatformRow, 0, len(platforms))
	for _, p := range platforms {
		code := domain.DBPlatform(p)
		aggregateOnly := domain.IsAggregateOnly(p)
		item := PlatformRow{Platform: code, Bound: bound[code],
			SubmitHistoryAvailable: !aggregateOnly, DailyACAvailable: !aggregateOnly}
		if item.Bound {
			var solved, acSubmits, submits int64
			if stat, ok := byPlatform[code]; ok {
				solved, acSubmits, submits = stat.Solved, stat.ACSubmits, stat.Submits
			}
			item.Solved, item.ACSubmits, item.Submits = &solved, &acSubmits, &submits
			if at, ok := observed[code]; ok {
				item.ObservedAt = &at
			}
			if base, ok := baselines[code]; ok {
				at, previous := base.ObservedAt, base.Solved
				delta := solved - base.Solved
				item.PreviousObservedAt, item.PreviousSolved, item.Delta24H = &at, &previous, &delta
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// boundPlatforms resolves the user's bound platform set (empty when no source is
// wired, e.g. a statistics unit test without OJI).
func (s *StatisticsService) boundPlatforms(ctx context.Context, userID string) (map[string]bool, error) {
	if s.bound == nil {
		return map[string]bool{}, nil
	}
	codes, err := s.bound.ListBoundPlatforms(ctx, userID)
	if err != nil {
		return nil, err
	}
	bound := make(map[string]bool, len(codes))
	for _, code := range codes {
		bound[code] = true
	}
	return bound, nil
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

func sumCounts(counts map[string]int64) int64 {
	var total int64
	for _, value := range counts {
		total += value
	}
	return total
}

// errUnauthenticated is shared by handlers that need a session principal.
var errUnauthenticated = problem.ErrUnauthenticated("请先登录。")

// PlatformSubmissionCounter is OJD's read-only current-submission count per platform
// (《用户与登录》): the unbind confirmation numbers use the same ojdata.submissions rows
// the purger deletes. OJI declares its own consumer-owned port with the same shape and
// cmd/server injects this service, so OJI never reads the ojdata schema directly.

// SubmissionCountReader is the persistence port behind SubmissionCountService.
type SubmissionCountReader interface {
	PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error)
}

// SubmissionCountService adapts the OJD repository to the cross-domain count port.
type SubmissionCountService struct {
	reader SubmissionCountReader
}

// NewSubmissionCountService builds the count service around its read port.
func NewSubmissionCountService(reader SubmissionCountReader) *SubmissionCountService {
	return &SubmissionCountService{reader: reader}
}

// PlatformSubmissionCounts returns platform -> current submission row count. Platforms
// with zero rows are absent from the map (callers treat a missing key as 0).
func (s *SubmissionCountService) PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error) {
	return s.reader.PlatformSubmissionCounts(ctx, userID)
}
