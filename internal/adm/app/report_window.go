package app

// PeriodWindow and its date math are pure functions over an injected clock value.
// Boundaries are natural weeks/months in Asia/Shanghai and every DB window is half-open.

import (
	"fmt"
	"time"

	"jufe-algo/internal/platform/problem"
)

// PeriodKind is the contract enum for weekly/monthly reports.
type PeriodKind string

const (
	PeriodWeek  PeriodKind = "WEEK"
	PeriodMonth PeriodKind = "MONTH"
)

// ComparisonBasis is the contract enum describing which comparison window was used.
type ComparisonBasis string

const (
	BasisPreviousPeriod   ComparisonBasis = "PREVIOUS_PERIOD"
	BasisPreviousSameSpan ComparisonBasis = "PREVIOUS_SAME_SPAN"
)

// shanghai is the stateless site calendar zone (no DST).
var shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

// PeriodWindow is the normalized request window plus its comparison window.
type PeriodWindow struct {
	Kind       PeriodKind
	AnchorDate string
	Start      time.Time
	End        time.Time
	WindowEnd  time.Time
	IsComplete bool
	Comparison PeriodReportComparison
}

// ResolvePeriodWindow validates period/anchor against one captured clock value.
// anchor is YYYY-MM-DD in Asia/Shanghai; nil means today's Shanghai date.
func ResolvePeriodWindow(kind PeriodKind, anchor *string, now time.Time) (PeriodWindow, error) {
	if kind != PeriodWeek && kind != PeriodMonth {
		return PeriodWindow{}, problem.ErrInvalid("period 必须是 WEEK 或 MONTH。")
	}
	localNow := now.In(shanghai)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, shanghai)
	anchorDay, err := parseAnchorDay(anchor, today)
	if err != nil {
		return PeriodWindow{}, err
	}
	start, end := periodBounds(kind, anchorDay)
	if start.After(today) {
		return PeriodWindow{}, problem.ErrInvalid("不能生成未来周期。")
	}
	windowEnd := now
	if end.Before(windowEnd) {
		windowEnd = end
	}
	isComplete := !now.Before(end)
	elapsed := windowEnd.Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	prevStart, prevEnd := previousBounds(kind, start)
	cmpEnd := prevStart.Add(elapsed)
	if cmpEnd.After(prevEnd) {
		cmpEnd = prevEnd
	}
	basis := BasisPreviousSameSpan
	if isComplete {
		basis = BasisPreviousPeriod
	}
	return PeriodWindow{
		Kind: kind, AnchorDate: start.Format("2006-01-02"),
		Start: start.UTC(), End: end.UTC(), WindowEnd: windowEnd.UTC(), IsComplete: isComplete,
		Comparison: PeriodReportComparison{
			Basis: string(basis), StartsAt: prevStart.UTC(), EndsAt: prevEnd.UTC(), WindowEnd: cmpEnd.UTC(),
		},
	}, nil
}

func parseAnchorDay(anchor *string, today time.Time) (time.Time, error) {
	if anchor == nil {
		return today, nil
	}
	raw := *anchor
	if len(raw) != 10 {
		return time.Time{}, problem.ErrInvalid("anchor 必须是 YYYY-MM-DD 的合法日期。")
	}
	day, err := time.ParseInLocation("2006-01-02", raw, shanghai)
	if err != nil || day.Format("2006-01-02") != raw {
		return time.Time{}, problem.ErrInvalid("anchor 必须是 YYYY-MM-DD 的合法日期。")
	}
	return day, nil
}

func periodBounds(kind PeriodKind, anchorDay time.Time) (time.Time, time.Time) {
	if kind == PeriodWeek {
		monday := anchorDay.AddDate(0, 0, -((int(anchorDay.Weekday()) + 6) % 7))
		return monday, monday.AddDate(0, 0, 7)
	}
	y, m, _ := anchorDay.Date()
	start := time.Date(y, m, 1, 0, 0, 0, 0, shanghai)
	return start, start.AddDate(0, 1, 0)
}

func previousBounds(kind PeriodKind, start time.Time) (time.Time, time.Time) {
	if kind == PeriodWeek {
		return start.AddDate(0, 0, -7), start
	}
	return start.AddDate(0, -1, 0), start
}

// DisplayPeriod returns a short human label used only in backend notes.
func (w PeriodWindow) StartDate() string { return w.Start.In(shanghai).Format("2006-01-02") }

// PeriodRangeText is the invariant textual range used by error messages in tests.
func (w PeriodWindow) RangeText() string {
	return fmt.Sprintf("%s..%s", w.StartDate(), w.End.In(shanghai).Format("2006-01-02"))
}
