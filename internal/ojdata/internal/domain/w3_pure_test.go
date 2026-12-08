package domain_test

// W3 第二批 —— OJD 口径与时区边界的纯函数验收（08 §1 / 附录 G §0）。
// 固定时钟/固定日期，绝不依赖运行机器的时区（所有断言都用显式 UTC 或 Shanghai 时刻）。

import (
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
)

// shanghai 是 Asia/Shanghai 时区（DST 已废除，恒 +08:00）。
var shanghai = time.FixedZone("CST", 8*3600)

// TestCareerACGreatestBothWays 覆盖 08 §1 career_ac 口径：
// 非力扣 solved + GREATEST(力扣汇总 total_ac, 力扣明细 solved)。
func TestCareerACGreatestBothWays(t *testing.T) {
	cases := []struct {
		name                                 string
		nonLeetCode, leetCodeTotal, lcSolved int64
		want                                 int64
	}{
		{"汇总大于明细：保留汇总（下调不生效）", 10, 100, 3, 110},
		{"明细大于汇总：明细上调（上调生效）", 10, 2, 5, 15},
		{"两者相等：不双计", 10, 7, 7, 17},
		{"全零", 0, 0, 0, 0},
		{"只有力扣", 0, 321, 30, 321},
		{"只有其他平台", 42, 0, 0, 42},
	}
	for _, tc := range cases {
		if got := domain.CareerAC(tc.nonLeetCode, tc.leetCodeTotal, tc.lcSolved); got != tc.want {
			t.Errorf("%s: CareerAC(%d,%d,%d) = %d, want %d",
				tc.name, tc.nonLeetCode, tc.leetCodeTotal, tc.lcSolved, got, tc.want)
		}
	}
	// 单调性：任一路径上调都必须抬高结果，任一路径下调都不得降低结果。
	base := domain.CareerAC(1, 5, 5)
	if up := domain.CareerAC(1, 9, 5); up <= base {
		t.Errorf("aggregate increase must raise career AC: %d -> %d", base, up)
	}
	if down := domain.CareerAC(1, 1, 5); down != base {
		t.Errorf("aggregate decrease must not lower career AC: %d -> %d", base, down)
	}
}

// TestWeekStartsMondayMidnightShanghai 覆盖 08 §1 week_ac：周起点 = 上海时间周一 00:00。
func TestWeekStartsMondayMidnightShanghai(t *testing.T) {
	// 2026-12-07 是周一。上海 2026-12-07 00:00 == UTC 2026-12-06 16:00。
	mondayMidnight := time.Date(2026, 12, 7, 0, 0, 0, 0, shanghai)
	from, _ := domain.StartOfPeriod("WEEK", mondayMidnight)
	if !from.Equal(mondayMidnight) {
		t.Fatalf("now=周一 00:00 → from=%v, want the same instant %v", from.UTC(), mondayMidnight.UTC())
	}
	// 周一 00:00 前 1 纳秒仍属上一周 → 起点回到上一个周一。
	justBefore := mondayMidnight.Add(-time.Nanosecond)
	from, _ = domain.StartOfPeriod("WEEK", justBefore)
	prevMonday := time.Date(2026, 11, 30, 0, 0, 0, 0, shanghai)
	if !from.Equal(prevMonday) {
		t.Fatalf("now=周日 23:59:59.999 → from=%v, want %v", from.UTC(), prevMonday.UTC())
	}
	// 周一 23:59:59 仍属本周。
	from, _ = domain.StartOfPeriod("WEEK", mondayMidnight.Add(24*time.Hour-time.Nanosecond))
	if !from.Equal(mondayMidnight) {
		t.Fatalf("now=周一 23:59:59 → from=%v, want %v", from.UTC(), mondayMidnight.UTC())
	}
	// 用 UTC 表示同一个瞬间，结果必须不变（不依赖入参时区）。
	from, _ = domain.StartOfPeriod("WEEK", mondayMidnight.UTC().Add(30*time.Minute))
	if !from.Equal(mondayMidnight) {
		t.Fatalf("UTC input → from=%v, want %v", from.UTC(), mondayMidnight.UTC())
	}
}

// TestYearBoundary 覆盖跨年：上海 2027-01-01 00:00 的 YEAR 起点是 2027 年，而不是 UTC 的 2026。
func TestYearBoundary(t *testing.T) {
	// 上海 2027-01-01 00:00 == UTC 2026-12-31 16:00（这一刻在 UTC 还是 2026 年）。
	newYear := time.Date(2027, 1, 1, 0, 0, 0, 0, shanghai)
	from, _ := domain.StartOfPeriod("YEAR", newYear)
	want := time.Date(2027, 1, 1, 0, 0, 0, 0, shanghai)
	if !from.Equal(want) {
		t.Fatalf("上海跨年 YEAR from=%v, want %v（不能按 UTC 年份切）", from.UTC(), want.UTC())
	}
	// 跨年当周的周起点落在 2026-12-28（周一）。
	from, _ = domain.StartOfPeriod("WEEK", newYear)
	weekStart := time.Date(2026, 12, 28, 0, 0, 0, 0, shanghai)
	if !from.Equal(weekStart) {
		t.Fatalf("跨年 WEEK from=%v, want %v", from.UTC(), weekStart.UTC())
	}
	// StartOfDay 同理：上海日界 = UTC 前一天 16:00。
	day := domain.StartOfDay(2026, 12, 7)
	wantDay := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
	if !day.Equal(wantDay) {
		t.Fatalf("StartOfDay(2026-12-07) = %v, want %v", day, wantDay)
	}
}

// TestAvailabilityExcludesLeetCode 覆盖 08 §1 / 附录 G §0：时序类统计必须排除力扣。
func TestAvailabilityExcludesLeetCode(t *testing.T) {
	excluded := domain.ExcludedHistoryPlatforms()
	if len(excluded) != 1 || excluded[0] != "LEETCODE" {
		t.Fatalf("ExcludedHistoryPlatforms() = %v, want [LEETCODE]", excluded)
	}
	availability := domain.StatisticsAvailability()
	if !availability.SubmitHistoryAvailable || !availability.ACDetailAvailable {
		t.Fatalf("statistics availability must be true for the aggregate metrics: %+v", availability)
	}
	if len(availability.ExcludedPlatforms) != 1 || availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("availability.ExcludedPlatforms = %v, want [LEETCODE]（力扣不参与时序）", availability.ExcludedPlatforms)
	}
}

// TestPhaseBoundaries 覆盖赛历/比赛的 phase 计算（不落库，按 now 现算）。
func TestPhaseBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 8, 20, 0, 0, 0, shanghai)
	end := start.Add(2 * time.Hour)

	// 未开始。
	if got := domain.CalendarPhase(start, end, start.Add(-time.Minute)); got != "UPCOMING" {
		t.Errorf("before start: %q, want UPCOMING", got)
	}
	// 刚好开始 -> RUNNING。
	if got := domain.CalendarPhase(start, end, start); got != "RUNNING" {
		t.Errorf("at start: %q, want RUNNING", got)
	}
	// 进行中。
	if got := domain.CalendarPhase(start, end, start.Add(time.Hour)); got != "RUNNING" {
		t.Errorf("mid: %q, want RUNNING", got)
	}
	// 边界观察（实测，非规范明文）：结束瞬间仍判 RUNNING（区间视为 [start,end] 闭区间），
	// 结束之后 1ns 才是 FINISHED。这里把实测语义固定下来，避免"边界漂移"无人发现；
	// 若产品口径要求 [start,end) 半开，需要先改规范再改实现（已作为观察项上报）。
	if got := domain.CalendarPhase(start, end, end); got != "RUNNING" {
		t.Errorf("at end: %q, want RUNNING（实测闭区间语义）", got)
	}
	if got := domain.CalendarPhase(start, end, end.Add(time.Nanosecond)); got != "FINISHED" {
		t.Errorf("just after end: %q, want FINISHED", got)
	}
	// ContestPhase：endAt 为指针，nil 时按开始时间判定。
	if got := domain.ContestPhase(start, &end, start.Add(30*time.Minute)); got != "RUNNING" {
		t.Errorf("ContestPhase mid: %q, want RUNNING", got)
	}
	if got := domain.ContestPhase(start, nil, start.Add(time.Minute)); got == "" {
		t.Errorf("ContestPhase with nil end must still classify")
	}
	// ValidPhase：白名单大小写归一。
	for _, ok := range []string{"UPCOMING", "RUNNING", "FINISHED", "upcoming"} {
		if !domain.ValidPhase(ok) {
			t.Errorf("ValidPhase(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "ALL", "CANCELLED"} {
		if domain.ValidPhase(bad) {
			t.Errorf("ValidPhase(%q) = true, want false", bad)
		}
	}
}
