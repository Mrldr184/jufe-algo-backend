package domain

import (
	"testing"
	"time"
)

func TestPreviousPeriodShanghai(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, Shanghai) // Tuesday
	cases := []struct {
		period   string
		from, to time.Time
	}{
		{"WEEK", time.Date(2026, 11, 30, 0, 0, 0, 0, Shanghai), time.Date(2026, 12, 7, 0, 0, 0, 0, Shanghai)},
		{"month", time.Date(2026, 11, 1, 0, 0, 0, 0, Shanghai), time.Date(2026, 12, 1, 0, 0, 0, 0, Shanghai)},
		{"YEAR", time.Date(2025, 1, 1, 0, 0, 0, 0, Shanghai), time.Date(2026, 1, 1, 0, 0, 0, 0, Shanghai)},
	}
	for _, tc := range cases {
		from, to, ok := PreviousPeriod(tc.period, now)
		if !ok || !from.Equal(tc.from) || !to.Equal(tc.to) {
			t.Errorf("PreviousPeriod(%s) = %v..%v ok=%v, want %v..%v", tc.period, from, to, ok, tc.from, tc.to)
		}
	}
	for _, period := range []string{"TODAY", "CAREER", "fortnight"} {
		if _, _, ok := PreviousPeriod(period, now); ok {
			t.Errorf("PreviousPeriod(%s) ok=true, want false", period)
		}
	}
}

func TestPreviousPeriodUsesShanghaiCalendarAcrossUTCYearBoundary(t *testing.T) {
	// 2025-12-31T16:30Z is already 2026-01-01 00:30 in Shanghai (Thursday).
	now := time.Date(2025, 12, 31, 16, 30, 0, 0, time.UTC)
	from, to, ok := PreviousPeriod("YEAR", now)
	if !ok || !from.Equal(time.Date(2025, 1, 1, 0, 0, 0, 0, Shanghai)) ||
		!to.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, Shanghai)) {
		t.Fatalf("previous year = %v..%v ok=%v", from, to, ok)
	}
	from, to, ok = PreviousPeriod("MONTH", now)
	if !ok || !from.Equal(time.Date(2025, 12, 1, 0, 0, 0, 0, Shanghai)) ||
		!to.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, Shanghai)) {
		t.Fatalf("previous month = %v..%v ok=%v", from, to, ok)
	}
	from, to, ok = PreviousPeriod("WEEK", now)
	if !ok || !from.Equal(time.Date(2025, 12, 22, 0, 0, 0, 0, Shanghai)) ||
		!to.Equal(time.Date(2025, 12, 29, 0, 0, 0, 0, Shanghai)) {
		t.Fatalf("previous week = %v..%v ok=%v", from, to, ok)
	}
}

func TestACChange(t *testing.T) {
	cases := []struct {
		current, previous int64
		delta             int64
		percent           *float64
		direction         string
	}{
		{5, 3, 2, ptrFloat(66.7), ChangeUp},
		{2, 3, -1, ptrFloat(-33.3), ChangeDown},
		{3, 3, 0, ptrFloat(0), ChangeFlat},
		{3, 0, 3, nil, ChangeUp},
		{0, 0, 0, nil, ChangeFlat},
		{0, 5, -5, ptrFloat(-100), ChangeDown},
		{1, 3, -2, ptrFloat(-66.7), ChangeDown},
	}
	for _, tc := range cases {
		delta, percent, direction := ACChange(tc.current, tc.previous)
		if delta != tc.delta || direction != tc.direction || (percent == nil) != (tc.percent == nil) {
			t.Errorf("ACChange(%d,%d) = %d,%v,%s", tc.current, tc.previous, delta, percent, direction)
			continue
		}
		if percent != nil && *percent != *tc.percent {
			t.Errorf("ACChange(%d,%d) percent = %v, want %v", tc.current, tc.previous, *percent, *tc.percent)
		}
	}
}

func ptrFloat(v float64) *float64 { return &v }
