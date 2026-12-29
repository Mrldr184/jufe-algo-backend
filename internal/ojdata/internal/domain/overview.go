package domain

// Personal statistics overview pure rules: previous natural period windows and
// period-over-period change for AC and submissions (《统计怎么算》 个人统计总览).

import (
	"math"
	"strings"
	"time"
)

// Change directions for the overview's period comparison.
const (
	ChangeUp   = "UP"
	ChangeDown = "DOWN"
	ChangeFlat = "FLAT"
)

// PreviousPeriod returns the Asia/Shanghai window [from, to) of the complete
// natural period immediately before the current one (WEEK: last Monday-Sunday;
// MONTH: last calendar month; YEAR: last calendar year). ok is false for other
// periods: TODAY and CAREER have no previous period.
func PreviousPeriod(period string, now time.Time) (from, to time.Time, ok bool) {
	local := now.In(Shanghai)
	switch strings.ToUpper(strings.TrimSpace(period)) {
	case "WEEK":
		start, _ := StartOfPeriod("WEEK", local)
		return start.AddDate(0, 0, -7), start, true
	case "MONTH":
		start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, Shanghai)
		return start.AddDate(0, -1, 0), start, true
	case "YEAR":
		start := time.Date(local.Year(), 1, 1, 0, 0, 0, 0, Shanghai)
		return start.AddDate(-1, 0, 0), start, true
	default:
		return time.Time{}, time.Time{}, false
	}
}

// Change summarises current vs previous counts: delta = current - previous,
// a one-decimal relative percentage (nil when previous is 0, never a fake 0),
// and the direction of the change. AC and submission comparisons share it.
func Change(current, previous int64) (delta int64, deltaPercent *float64, direction string) {
	delta = current - previous
	direction = ChangeFlat
	if delta > 0 {
		direction = ChangeUp
	} else if delta < 0 {
		direction = ChangeDown
	}
	if previous == 0 {
		return delta, nil, direction
	}
	percent := math.Round(float64(delta)/float64(previous)*1000) / 10
	return delta, &percent, direction
}

// ACChange summarises current vs previous AC submits using the shared change rule.
func ACChange(current, previous int64) (delta int64, deltaPercent *float64, direction string) {
	return Change(current, previous)
}
