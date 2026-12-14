package domain

import (
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

func at(day int, hour, minute int) time.Time {
	return time.Date(2026, 1, day, hour, minute, 0, 0, Shanghai).UTC()
}

func TestComputeUserWindowsAndFlags(t *testing.T) {
	events := []Event{
		{ProblemKey: "1-A", Verdict: "WA", At: at(1, 10, 0)},
		{ProblemKey: "1-A", Verdict: "AC", At: at(1, 10, 10)},
		{ProblemKey: "2-B", Verdict: "WA", At: at(1, 10, 20)},
		{ProblemKey: "2-B", Verdict: "WA", At: at(1, 10, 30)},
		{ProblemKey: "2-B", Verdict: "AC", At: at(2, 10, 30)},
		{ProblemKey: "3-C", Verdict: "AC", At: at(3, 0, 5)},
	}
	input := UserInput{UserID: "u1", Events: events,
		Platforms: []PlatformTotal{{Platform: "CODEFORCES", Solved: 3, TotalSubmit: 6, ACSubmit: 3}}}
	signals, facts := ComputeUser(input, at(4, 12, 0))
	if signals.TotalAC != 3 || signals.TotalSubmit != 6 || signals.PlatformCount != 1 {
		t.Fatalf("totals wrong: %+v", signals)
	}
	if signals.MaxConsecutiveAC != 2 || signals.MaxConsecutiveWA != 2 {
		t.Fatalf("consecutive wrong: AC=%d WA=%d", signals.MaxConsecutiveAC, signals.MaxConsecutiveWA)
	}
	if signals.MaxWAIn5m != 1 || signals.MaxSameProblemIn30m != 2 {
		t.Fatalf("window wrong: wa5m=%d same30m=%d", signals.MaxWAIn5m, signals.MaxSameProblemIn30m)
	}
	if !signals.FirstTryAC || !signals.MidnightACIn10m {
		t.Fatalf("flags wrong: firstTry=%v midnight=%v", signals.FirstTryAC, signals.MidnightACIn10m)
	}
	if !signals.WAtoACOver24h {
		t.Fatal("24h gap flag missing for a 24.5h gap")
	}
	if facts.NightAC != 1 || facts.TodaySubmit != 0 {
		t.Fatalf("facts wrong: nightAC=%d today=%d", facts.NightAC, facts.TodaySubmit)
	}
}

func TestApplyDistributionStrictLess(t *testing.T) {
	all := make([]Facts, 0, 11)
	for i := 0; i < 11; i++ {
		all = append(all, Facts{UserID: "u" + itoa(i),
			Signals: achievement.Signals{TotalSubmit: i, AcRate: float64(i)}})
	}
	out := ApplyDistribution(all)
	last := out[10]
	// strict-less: 10 users below -> 90.9 (never 100).
	if last.SubmitPercentile <= 90 || last.SubmitPercentile >= 91 {
		t.Fatalf("submit percentile = %v, want 90.9 (strict-less)", last.SubmitPercentile)
	}
	// Insufficient sample for night AC (all zeros, min 11? sample size is 11 -> allowed);
	// today-rate percentile needs 101 -> must be 0.
	if last.TodayAcRatePercentile != 0 {
		t.Fatalf("today rate percentile = %v, want 0 (insufficient sample)", last.TodayAcRatePercentile)
	}
	small := ApplyDistribution(all[:5])
	if small[0].NightAcPercentile != 0 {
		t.Fatalf("night percentile = %v, want 0 (n < 11)", small[0].NightAcPercentile)
	}
}

func itoa(value int) string {
	if value < 10 {
		return string(rune('0' + value))
	}
	return "10"
}

// TestApplyDistributionUniqueMaxOnly 锁定 G#41/#42 的「第一 = 唯一最大」口径：
// 唯一最大者解锁；两人 / 三人并列最大都不解锁；无人提交不解锁。
func TestApplyDistributionUniqueMaxOnly(t *testing.T) {
	cases := []struct {
		name        string
		dailyWA     []int
		todaySubmit []int
		want        []bool
	}{
		{"unique-max", []int{20, 5, 0}, []int{30, 10, 0}, []bool{true, false, false}},
		{"two-way-tie", []int{20, 20, 5}, []int{30, 30, 0}, []bool{false, false, false}},
		{"three-way-tie", []int{20, 20, 20}, []int{30, 30, 30}, []bool{false, false, false}},
		{"nobody-submitted", []int{0, 0, 0}, []int{0, 0, 0}, []bool{false, false, false}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			all := make([]Facts, 0, len(tc.dailyWA))
			for i := range tc.dailyWA {
				all = append(all, Facts{UserID: "u" + itoa(i),
					MaxDailyWA: tc.dailyWA[i], TodaySubmit: tc.todaySubmit[i]})
			}
			out := ApplyDistribution(all)
			for i := range out {
				if out[i].SiteDailyWAFirst != tc.want[i] {
					t.Errorf("user %d: SiteDailyWAFirst = %v, want %v", i, out[i].SiteDailyWAFirst, tc.want[i])
				}
				if out[i].SiteTodaySubmitFirst != tc.want[i] {
					t.Errorf("user %d: SiteTodaySubmitFirst = %v, want %v", i, out[i].SiteTodaySubmitFirst, tc.want[i])
				}
				assertSiteFirstBadge(t, out[i], "site-redest-day", tc.want[i])
				assertSiteFirstBadge(t, out[i], "today-volume-king", tc.want[i])
			}
		})
	}
}

// assertSiteFirstBadge asserts one G#41/#42 badge's unlock flag plus the binary
// progress that goes with it.
func assertSiteFirstBadge(t *testing.T, signals achievement.Signals, key string, want bool) {
	t.Helper()
	def, ok := achievement.DefinitionByKey(key)
	if !ok {
		t.Fatalf("unknown rule %q", key)
	}
	unlocked, progress := def.Evaluate(signals)
	if unlocked != want {
		t.Errorf("%s: unlocked = %v, want %v", key, unlocked, want)
	}
	wantProgress := 0
	if want {
		wantProgress = 1
	}
	if progress != wantProgress {
		t.Errorf("%s: progress = %d, want %d", key, progress, wantProgress)
	}
}
