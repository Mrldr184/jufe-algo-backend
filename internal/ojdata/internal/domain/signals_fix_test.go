package domain_test

// W3 signals defect regression tests (GOLDEN-REPORT D1/D2/D3/D5).
//
// These are the red-first tests: the stored verdict enum is WRONG_ANSWER (《数据长什么样》),
// SubmitAt4 and lifetime WA/CE were never filled, and the team-ratio numerator used
// solved_problems rows instead of career AC. Everything here goes through the public
// ComputeUser entry point, so it fails exactly the way the production Signals job did.

import (
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
)

func fixAt(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, domain.Shanghai).UTC()
}

func fixRule(t *testing.T, signals achievement.Signals, key string) (bool, int) {
	t.Helper()
	def, ok := achievement.DefinitionByKey(key)
	if !ok {
		t.Fatalf("unknown rule %q", key)
	}
	return def.Evaluate(signals)
}

// TestFixSignalsNormalizeStoredVerdicts reproduces D1: the DB stores WRONG_ANSWER /
// COMPILE_ERROR (《数据长什么样》), but the aggregation compared against the legacy spellings
// "WA"/"CE", so every WA-based field stayed zero. The same history is fed with the
// stored enum values (and one "Accepted" spelling for AC) — after the fix all WA
// windows/daily/flag fields must be populated.
func TestFixSignalsNormalizeStoredVerdicts(t *testing.T) {
	var events []domain.Event
	// 10 WRONG_ANSWER on one problem inside 5 minutes (stored enum, not "WA").
	for i := 0; i < 10; i++ {
		events = append(events, domain.Event{
			ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER",
			At: fixAt(2026, 12, 1, 10, 0, 0).Add(time.Duration(i) * 10 * time.Second),
		})
	}
	events = append(events, domain.Event{
		ProblemKey: "cf-1-A", Verdict: "Accepted", At: fixAt(2026, 12, 1, 10, 5, 0),
	})
	// 10 COMPILE_ERROR (G#11).
	for i := 0; i < 10; i++ {
		events = append(events, domain.Event{
			ProblemKey: "cf-2-B", Verdict: "COMPILE_ERROR",
			At: fixAt(2026, 12, 1, 11, 0, 0).Add(time.Duration(i) * time.Minute),
		})
	}
	// WA -> AC gap above 24h on the next problem (G#8).
	events = append(events, domain.Event{
		ProblemKey: "cf-3-C", Verdict: "WRONG_ANSWER", At: fixAt(2026, 12, 1, 12, 0, 0),
	})
	events = append(events, domain.Event{
		ProblemKey: "cf-3-C", Verdict: "AC", At: fixAt(2026, 12, 3, 12, 0, 0),
	})

	signals, _ := domain.ComputeUser(domain.UserInput{
		UserID: "u1",
		Events: events,
		Platforms: []domain.PlatformTotal{{
			Platform: "CODEFORCES", Solved: 2, TotalSubmit: 21, ACSubmit: 2,
		}},
	}, fixAt(2026, 12, 8, 12, 0, 0))

	if signals.TotalWA != 11 {
		t.Errorf("TotalWA = %d, want 11 (stored WRONG_ANSWER rows)", signals.TotalWA)
	}
	if signals.TotalCE != 10 {
		t.Errorf("TotalCE = %d, want 10 (stored COMPILE_ERROR rows)", signals.TotalCE)
	}
	if signals.MaxWAIn5m != 10 {
		t.Errorf("MaxWAIn5m = %d, want 10", signals.MaxWAIn5m)
	}
	if signals.MaxWAIn1h != 10 {
		t.Errorf("MaxWAIn1h = %d, want 10", signals.MaxWAIn1h)
	}
	if signals.MaxDailyWA != 11 {
		t.Errorf("MaxDailyWA = %d, want 11", signals.MaxDailyWA)
	}
	if !signals.HadWA10ThenAC {
		t.Error("HadWA10ThenAC = false, want true (G#7)")
	}
	if !signals.HadWA7ThenAC {
		t.Error("HadWA7ThenAC = false, want true (G#19)")
	}
	if !signals.WAtoACOver24h {
		t.Error("WAtoACOver24h = false, want true (G#8)")
	}
	if signals.MaxConsecutiveWA < 10 {
		t.Errorf("MaxConsecutiveWA = %d, want >= 10", signals.MaxConsecutiveWA)
	}

	// The WA/CE-gated badges reachable from this history must unlock now. #18 stays
	// locked (only 11 non-AC in a row, threshold 15); #28/#35/#36 are covered by the
	// database golden test (achievements_signals.json knownGaps).
	for _, key := range []string{
		"wa-until-dawn", "penalty-sitter", "rush-wa", "compiler-victim",
		"hands-off", "last-stand",
	} {
		if unlocked, progress := fixRule(t, signals, key); !unlocked {
			t.Errorf("%s unlocked = false (progress %d), want true", key, progress)
		}
	}
}

// TestFixSignalsSubmitAt4 reproduces D2: G#14 凌晨四点的武汉 is "任意一天
// 04:00-05:00 有提交". The window is [04:00, 05:00) Asia/Shanghai and any verdict
// counts (the rule text says 提交, not AC).
func TestFixSignalsSubmitAt4(t *testing.T) {
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"03:59:59", fixAt(2026, 11, 1, 3, 59, 59), false},
		{"04:00:00", fixAt(2026, 11, 1, 4, 0, 0), true},
		{"04:59:59", fixAt(2026, 11, 1, 4, 59, 59), true},
		{"05:00:00", fixAt(2026, 11, 1, 5, 0, 0), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			signals, _ := domain.ComputeUser(domain.UserInput{
				UserID: "u1",
				Events: []domain.Event{{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: tc.at}},
			}, fixAt(2026, 12, 8, 12, 0, 0))
			if signals.SubmitAt4 != tc.want {
				t.Fatalf("SubmitAt4 = %v, want %v", signals.SubmitAt4, tc.want)
			}
			if unlocked, _ := fixRule(t, signals, "luogu-at-four"); unlocked != tc.want {
				t.Fatalf("luogu-at-four unlocked = %v, want %v", unlocked, tc.want)
			}
		})
	}
}

// TestFixSignalsLifetimeAndMemberTotals reproduces D3/D5: totalWA/totalCE were never
// accumulated, MemberAC counted solved_problems rows while the team denominator
// counted career AC, MemberWA was always 0 and MemberSubmit counted solved rows.
// 《统计怎么算》: career AC = non-LeetCode solved rows + GREATEST(LeetCode total_ac, rows);
// WA/CE and submissions are lifetime counts.
func TestFixSignalsLifetimeAndMemberTotals(t *testing.T) {
	events := []domain.Event{
		// Eight WRONG_ANSWER plus one AC (member WA = 8).
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 0, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 1, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 2, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 3, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 4, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 5, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 6, 0)},
		{ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixAt(2026, 11, 1, 10, 7, 0)},
		{ProblemKey: "cf-1-A", Verdict: "AC", At: fixAt(2026, 11, 1, 10, 8, 0)},
	}
	signals, _ := domain.ComputeUser(domain.UserInput{
		UserID: "u1",
		Events: events,
		Platforms: []domain.PlatformTotal{
			{Platform: "CODEFORCES", Solved: 3, TotalSubmit: 8, ACSubmit: 1},
			{Platform: "LEETCODE", Solved: 1, TotalAC: 5, TotalSubmit: 30, ACSubmit: 5},
		},
		Team: domain.TeamAgg{TeamAC: 10, TeamWA: 10},
	}, fixAt(2026, 12, 8, 12, 0, 0))

	// career AC = 3 non-LeetCode + GREATEST(5, 1) = 8 (《统计怎么算》).
	if signals.TotalAC != 8 {
		t.Fatalf("TotalAC = %d, want 8", signals.TotalAC)
	}
	if signals.TotalSubmit != 38 {
		t.Errorf("TotalSubmit = %d, want 38 (8 CF + 30 LeetCode)", signals.TotalSubmit)
	}
	if signals.TotalWA != 8 {
		t.Errorf("TotalWA = %d, want 8", signals.TotalWA)
	}
	// Member* feed the team rules (G#45-#47) and must use the same sources as the
	// team totals: member AC is career AC, member WA is lifetime WA, member submit
	// is lifetime submissions (not solved rows).
	if signals.MemberAC != 8 {
		t.Errorf("MemberAC = %d, want 8 (career AC, not 3 solved rows)", signals.MemberAC)
	}
	if signals.MemberWA != 8 {
		t.Errorf("MemberWA = %d, want 8", signals.MemberWA)
	}
	if signals.MemberSubmit != 38 {
		t.Errorf("MemberSubmit = %d, want 38 (submissions, not solved rows)", signals.MemberSubmit)
	}

	// 8/10 AC = 80% >= 70% and 8/10 WA = 80% >= 70%: both team badges unlock.
	if unlocked, progress := fixRule(t, signals, "solo-carry-double-pit"); !unlocked {
		t.Errorf("solo-carry-double-pit unlocked = false (progress %d), want true", progress)
	}
	if unlocked, progress := fixRule(t, signals, "little-jail-bro"); !unlocked {
		t.Errorf("little-jail-bro unlocked = false (progress %d), want true", progress)
	}
	// ququ-chan: team AC >= 10, member has submits, member AC ratio 80% >= 10% -> locked.
	if unlocked, _ := fixRule(t, signals, "ququ-chan"); unlocked {
		t.Error("ququ-chan unlocked = true, want false (member carries 80% of team AC)")
	}
}
