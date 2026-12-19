package app

import (
	"strings"
	"testing"
	"time"
)

func mustRC(t *testing.T, raw string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return v
}

func anchorPtr(s string) *string { return &s }

func TestResolvePeriodWindowWeek(t *testing.T) {
	now := mustRC(t, "2026-12-16T10:00:00+08:00")
	w, err := ResolvePeriodWindow(PeriodWeek, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if w.AnchorDate != "2026-12-14" || !w.Start.Equal(time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)) ||
		!w.End.Equal(time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)) || !w.WindowEnd.Equal(now.UTC()) {
		t.Fatalf("window=%+v", w)
	}
	if w.IsComplete || w.Comparison.Basis != string(BasisPreviousSameSpan) {
		t.Fatalf("isComplete/basis=%+v", w.Comparison)
	}
	if !w.Comparison.StartsAt.Equal(time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)) ||
		!w.Comparison.EndsAt.Equal(time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)) ||
		!w.Comparison.WindowEnd.Equal(time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("comparison=%+v", w.Comparison)
	}
	for _, day := range []string{"2026-12-16", "2026-12-14", "2026-12-20"} {
		got, err := ResolvePeriodWindow(PeriodWeek, anchorPtr(day), now)
		if err != nil || got.AnchorDate != "2026-12-14" {
			t.Fatalf("anchor %s: %+v, %v", day, got.AnchorDate, err)
		}
	}
}

func TestResolvePeriodWindowMonthAndYearBoundaries(t *testing.T) {
	now := mustRC(t, "2026-12-19T10:00:00+08:00")
	w, err := ResolvePeriodWindow(PeriodMonth, anchorPtr("2026-12-16"), now)
	if err != nil {
		t.Fatal(err)
	}
	if w.AnchorDate != "2026-12-01" || !w.Start.Equal(time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)) ||
		!w.End.Equal(time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("month=%+v", w)
	}
	if w.IsComplete || w.Comparison.Basis != string(BasisPreviousSameSpan) {
		t.Fatalf("basis=%+v", w.Comparison)
	}
	if !w.Comparison.WindowEnd.Equal(time.Date(2026, 11, 19, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("cmp=%+v", w.Comparison)
	}
	cross, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-20T23:30:00Z"))
	if err != nil || cross.AnchorDate != "2026-12-21" {
		t.Fatalf("utc cross=%+v %v", cross, err)
	}
	yearEnd, err := ResolvePeriodWindow(PeriodWeek, anchorPtr("2026-12-31"), mustRC(t, "2026-12-31T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	if !yearEnd.Start.Equal(time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)) ||
		!yearEnd.End.Equal(time.Date(2027, 1, 3, 16, 0, 0, 0, time.UTC)) {
		t.Fatalf("year end=%+v", yearEnd)
	}
}

func TestResolvePeriodWindowCompleteAndClamp(t *testing.T) {
	now := mustRC(t, "2026-12-16T10:00:00+08:00")
	w, err := ResolvePeriodWindow(PeriodWeek, anchorPtr("2026-12-09"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !w.IsComplete || w.Comparison.Basis != string(BasisPreviousPeriod) {
		t.Fatalf("complete=%+v", w.Comparison)
	}
	if !w.Comparison.WindowEnd.Equal(w.Comparison.EndsAt) || !w.Comparison.EndsAt.Equal(w.Start) {
		t.Fatalf("cmp=%+v", w.Comparison)
	}
	boundary, err := ResolvePeriodWindow(PeriodWeek, anchorPtr("2026-12-14"), mustRC(t, "2026-12-21T00:00:00+08:00"))
	if err != nil || !boundary.IsComplete {
		t.Fatalf("now==end must be complete: %+v %v", boundary, err)
	}
	clamp, err := ResolvePeriodWindow(PeriodMonth, anchorPtr("2026-12-01"), mustRC(t, "2026-12-31T23:59:59+08:00"))
	if err != nil || !clamp.Comparison.WindowEnd.Equal(clamp.Comparison.EndsAt) {
		t.Fatalf("month clamp=%+v %v", clamp.Comparison, err)
	}
	zero, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-14T00:00:00+08:00"))
	if err != nil || zero.WindowEnd != zero.Start || zero.IsComplete {
		t.Fatalf("elapsed zero=%+v %v", zero, err)
	}
	if !zero.Comparison.WindowEnd.Equal(zero.Comparison.StartsAt) {
		t.Fatalf("zero cmp=%+v", zero.Comparison)
	}
}

func TestResolvePeriodWindowRejectsInvalidAndFuture(t *testing.T) {
	now := mustRC(t, "2026-12-16T10:00:00+08:00")
	for _, kind := range []PeriodKind{"", "YEAR", "week"} {
		if _, err := ResolvePeriodWindow(kind, nil, now); err == nil {
			t.Fatalf("kind %q accepted", kind)
		}
	}
	for _, raw := range []string{"", "not-a-date", "2026-02-30", "2026-2-3", "2026-12-16T00:00:00Z"} {
		if _, err := ResolvePeriodWindow(PeriodWeek, anchorPtr(raw), now); err == nil {
			t.Fatalf("anchor %q accepted", raw)
		}
	}
	if _, err := ResolvePeriodWindow(PeriodWeek, anchorPtr("2026-12-21"), now); err == nil {
		t.Fatal("next week anchor accepted")
	}
	if _, err := ResolvePeriodWindow(PeriodMonth, anchorPtr("2027-01-02"), now); err == nil {
		t.Fatal("next month anchor accepted")
	}
}

func TestReportNumericFormatting(t *testing.T) {
	if got := round1(100.0 / 3.0); got != 33.3 {
		t.Fatalf("1/3 ratio=%v", got)
	}
	if got := round1(200.0 / 3.0); got != 66.7 {
		t.Fatalf("2/3 ratio=%v", got)
	}
	if got := round1(0.05); got != 0.1 {
		t.Fatalf("0.05 rounding=%v", got)
	}
	m := metricValues("k", "l", UnitCount, num(3), num(0))
	if m.DeltaAbsolute == nil || *m.DeltaAbsolute != 3 || m.DeltaPercent != nil {
		t.Fatalf("zero previous delta=%+v", m)
	}
	p := metricValues("p", "l", UnitPercent, num(41.3), num(41.3))
	if p.DeltaAbsolute == nil || *p.DeltaAbsolute != 0 || p.DeltaPercent != nil {
		t.Fatalf("percent delta=%+v", p)
	}
	if !strings.EqualFold(signedChange(3), "+3") || signedChange(0) != "0" || signedChange(-2) != "-2" {
		t.Fatal("signedChange")
	}
}
