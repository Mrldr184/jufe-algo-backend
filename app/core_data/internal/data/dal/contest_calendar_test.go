package dal

import (
	"testing"
	"time"
)

// TestContestPhaseCondition 锁死 phase 查询时计算口径：
// upcoming=start_at>now；ongoing=start_at<=now AND end_at>now；finished=end_at<=now；all 不加条件。
func TestContestPhaseCondition(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		phase    string
		wantSQL  string
		wantArgs int
	}{
		{phase: "upcoming", wantSQL: "start_at > ?", wantArgs: 1},
		{phase: "ongoing", wantSQL: "start_at <= ? AND end_at > ?", wantArgs: 2},
		{phase: "finished", wantSQL: "end_at <= ?", wantArgs: 1},
		{phase: "all", wantSQL: "", wantArgs: 0},
		{phase: "", wantSQL: "", wantArgs: 0},
	}
	for _, tc := range cases {
		sql, args := contestPhaseCondition(tc.phase, now)
		if sql != tc.wantSQL || len(args) != tc.wantArgs {
			t.Fatalf("contestPhaseCondition(%q) = (%q,%v), want (%q,%d args)", tc.phase, sql, args, tc.wantSQL, tc.wantArgs)
		}
		if len(args) > 0 && args[0] != now {
			t.Fatalf("contestPhaseCondition(%q) now 参数 = %v, want %v", tc.phase, args[0], now)
		}
	}
}

// TestContestCalendarOrderClause 锁死三种 phase 的排序与稳定并列键。
func TestContestCalendarOrderClause(t *testing.T) {
	cases := map[string]string{
		"upcoming": "start_at ASC, platform ASC, platform_contest_id ASC",
		"ongoing":  "end_at ASC, platform ASC, platform_contest_id ASC",
		"finished": "start_at DESC, platform ASC, platform_contest_id ASC",
		"all":      "start_at ASC, platform ASC, platform_contest_id ASC",
	}
	for phase, want := range cases {
		if got := contestCalendarOrderClause(phase); got != want {
			t.Fatalf("contestCalendarOrderClause(%q) = %q, want %q", phase, got, want)
		}
	}
}
