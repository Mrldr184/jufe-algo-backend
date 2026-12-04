package service

// 团队统计纯函数单测（不依赖 DB）：本周窗口按 Asia/Shanghai 周一 00:00 计。

import (
	"testing"
	"time"
)

func shanghai(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(teamStatTimezone)
	if err != nil {
		loc = time.FixedZone(teamStatTimezone, 8*60*60)
	}
	return loc
}

func TestTeamStatWeekStart(t *testing.T) {
	loc := shanghai(t)
	cases := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{
			name: "周一当天",
			now:  time.Date(2026, 12, 7, 15, 30, 0, 0, loc),
			want: time.Date(2026, 12, 7, 0, 0, 0, 0, loc),
		},
		{
			name: "周日属于上一周",
			now:  time.Date(2026, 12, 13, 23, 59, 0, 0, loc),
			want: time.Date(2026, 12, 7, 0, 0, 0, 0, loc),
		},
		{
			name: "跨月",
			now:  time.Date(2027, 1, 1, 8, 0, 0, 0, loc),
			want: time.Date(2026, 12, 28, 0, 0, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := teamStatWeekStart(tc.now)
			if !got.Equal(tc.want) {
				t.Fatalf("weekStart(%v) = %v, want %v", tc.now, got, tc.want)
			}
		})
	}
}

func TestTeamStatWeekDateRange(t *testing.T) {
	loc := shanghai(t)
	now := time.Date(2026, 12, 9, 18, 30, 0, 0, loc) // 周三
	startDate, endDate := teamStatWeekDateRange(now)
	if startDate != "2026-12-07" || endDate != "2026-12-10" {
		t.Fatalf("date range = [%s,%s), want [2026-12-07,2026-12-10)", startDate, endDate)
	}
}

func TestUniquePositiveIDs(t *testing.T) {
	got := uniquePositiveIDs([]int64{3, -1, 0, 3, 5, 5})
	if len(got) != 2 || got[0] != 3 || got[1] != 5 {
		t.Fatalf("uniquePositiveIDs = %v, want [3 5]", got)
	}
	if ids := uniquePositiveIDs(nil); len(ids) != 0 {
		t.Fatalf("空输入应返回空切片，got %v", ids)
	}
}

func TestTeamStatNowTimezone(t *testing.T) {
	loc := shanghai(t)
	now := teamStatNow()
	if now.Location().String() != loc.String() {
		t.Fatalf("teamStatNow 时区 = %v, want %v", now.Location(), loc)
	}
}

func TestTeamStatWeekStartFromUTC(t *testing.T) {
	// UTC 周日 20:00 = 上海周一 04:00，本周应从上海周一 00:00（UTC 周日 16:00）开始。
	loc := shanghai(t)
	utcNow := time.Date(2026, 12, 6, 20, 0, 0, 0, time.UTC)
	got := teamStatWeekStart(utcNow.In(loc))
	want := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("UTC 输入换算周起点 = %v, want %v", got, want)
	}
}
