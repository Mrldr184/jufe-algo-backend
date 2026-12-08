package domain

import (
	"testing"
	"time"

	"jufe-algo/internal/ojkit"
)

func TestDBPlatformRoundTrip(t *testing.T) {
	for _, p := range ojkit.Platforms() {
		code := DBPlatform(p)
		if code == "" {
			t.Fatalf("DBPlatform(%s) empty", p)
		}
		back, ok := OJPlatform(code)
		if !ok || back != p {
			t.Fatalf("round trip %s -> %s -> %v/%v", p, code, back, ok)
		}
	}
	if _, ok := OJPlatform("BOGUS"); ok {
		t.Fatal("unknown platform accepted")
	}
}

func TestNormalizeVerdict(t *testing.T) {
	cases := map[string]string{
		"ac": "AC", "Accepted": "AC", " WA ": "WRONG_ANSWER", "tle": "TIME_LIMIT_EXCEEDED",
		"MLE": "MEMORY_LIMIT_EXCEEDED", "RE": "RUNTIME_ERROR", "CE": "COMPILE_ERROR",
		"OLE": "OUTPUT_LIMIT_EXCEEDED", "PE": "PRESENTATION_ERROR", "": "UNKNOWN", "??": "UNKNOWN",
	}
	for raw, want := range cases {
		if got := NormalizeVerdict(raw); got != want {
			t.Fatalf("NormalizeVerdict(%q) = %s, want %s", raw, got, want)
		}
	}
}

func TestStartOfPeriodShanghai(t *testing.T) {
	// 2026-01-01 00:30 Asia/Shanghai is still 2025-12-31T16:30Z: a UTC-based week
	// would land on the wrong Monday (08 §1 周起点周一 00:00 Asia/Shanghai).
	now := time.Date(2026, 1, 1, 0, 30, 0, 0, Shanghai)
	weekStart, _ := StartOfPeriod("WEEK", now)
	if got := weekStart.Format("2006-01-02 15:04"); got != "2025-12-29 00:00" {
		t.Fatalf("week start = %s, want 2025-12-29 00:00 (Monday)", got)
	}
	todayStart, _ := StartOfPeriod("TODAY", now)
	if got := todayStart.Format("2006-01-02 15:04"); got != "2026-01-01 00:00" {
		t.Fatalf("today start = %s", got)
	}
	yearStart, _ := StartOfPeriod("YEAR", now)
	if got := yearStart.Format("2006-01-02"); got != "2026-01-01" {
		t.Fatalf("year start = %s", got)
	}
	// Cross-year week: 2026-01-01 is Thursday -> Monday is 2025-12-29.
	if weekStart.Year() != 2025 {
		t.Fatalf("cross-year week not detected: %v", weekStart)
	}
}

func TestStartOfDayIsShanghaiMidnight(t *testing.T) {
	instant := StartOfDay(2026, 1, 1)
	want := time.Date(2025, 12, 31, 16, 0, 0, 0, time.UTC) // 2026-01-01 00:00 +08:00
	if !instant.Equal(want) {
		t.Fatalf("StartOfDay = %v, want %v", instant, want)
	}
}

func TestCareerACGreatest(t *testing.T) {
	if got := CareerAC(10, 5, 0); got != 15 {
		t.Fatalf("career = %d, want 15", got)
	}
	// GREATEST: aggregate 20 beats solved rows 3.
	if got := CareerAC(10, 20, 3); got != 30 {
		t.Fatalf("career = %d, want 30", got)
	}
	// Solved rows beat a stale aggregate.
	if got := CareerAC(10, 2, 7); got != 17 {
		t.Fatalf("career = %d, want 17", got)
	}
}

func TestValidateRange(t *testing.T) {
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, Shanghai)
	if err := ValidateRange(from, from.AddDate(0, 0, 365)); err != nil {
		t.Fatalf("366-day range rejected: %v", err)
	}
	if err := ValidateRange(from, from.AddDate(0, 0, 366)); err == nil {
		t.Fatal("367-day range accepted")
	}
	if err := ValidateRange(from, from.AddDate(0, 0, -1)); err == nil {
		t.Fatal("inverted range accepted")
	}
}

func TestHeatmapCountingFillsZeroDays(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, Shanghai)
	to := from.AddDate(0, 0, 2)
	days := HeatmapCounting(from, to, map[string]int64{"2026-01-02": 3})
	if len(days) != 3 {
		t.Fatalf("days = %d, want 3 (inclusive)", len(days))
	}
	if days[0].Count != 0 || days[1].Count != 3 || days[2].Count != 0 {
		t.Fatalf("unexpected counts: %+v", days)
	}
}

func TestAggregateOnlyIsLeetCode(t *testing.T) {
	if !IsAggregateOnly(ojkit.LeetCode) {
		t.Fatal("LeetCode must be aggregate-only")
	}
	if IsAggregateOnly(ojkit.CodeForces) {
		t.Fatal("CodeForces has full history")
	}
	excluded := ExcludedHistoryPlatforms()
	if len(excluded) != 1 || excluded[0] != "LEETCODE" {
		t.Fatalf("excluded = %v", excluded)
	}
}
