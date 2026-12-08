package achievement

import (
	"testing"
)

func TestAllDefinitions(t *testing.T) {
	t.Parallel()
	defs := All()
	if len(defs) != 48 {
		t.Fatalf("definitions = %d, want 48", len(defs))
	}
	seen := map[string]bool{}
	counts := map[Category]int{}
	for _, def := range defs {
		if def.Key == "" || def.Name == "" || def.Evaluate == nil {
			t.Fatalf("incomplete definition: %+v", def)
		}
		if seen[def.Key] {
			t.Fatalf("duplicate key %q", def.Key)
		}
		seen[def.Key] = true
		counts[def.Category]++
	}
	want := map[Category]int{CategoryTotal: 6, CategoryTiming: 29, CategorySite: 9, CategoryTeam: 3, CategoryAccount: 1}
	for category, n := range want {
		if counts[category] != n {
			t.Fatalf("category %s = %d, want %d", category, counts[category], n)
		}
	}
	if _, ok := DefinitionByKey("first-ac"); !ok {
		t.Fatal("DefinitionByKey(first-ac) missing")
	}
	if len(Keys()) != 48 {
		t.Fatalf("Keys() = %d", len(Keys()))
	}
}

type ruleCase struct {
	key      string
	yes      Signals
	no       Signals
	edge     Signals
	wantYes  int // expected progress for yes; -1 = unchecked
	wantEdge int
}

func TestRulesTable(t *testing.T) {
	t.Parallel()
	cases := []ruleCase{
		{"first-ac", Signals{TotalAC: 3}, Signals{TotalAC: 0}, Signals{TotalAC: 1}, 1, 1},
		{"ten-ac", Signals{TotalAC: 30}, Signals{TotalAC: 9}, Signals{TotalAC: 10}, 10, 10},
		{"hundred-ac", Signals{TotalAC: 300}, Signals{TotalAC: 99}, Signals{TotalAC: 100}, 100, 100},
		{"thousand-ac", Signals{TotalAC: 1000}, Signals{TotalAC: 999}, Signals{TotalAC: 1000}, 1000, 1000},
		{"oj-wanderer", Signals{PlatformCount: 4}, Signals{PlatformCount: 2}, Signals{PlatformCount: 3}, 3, 3},
		{"cross-server", Signals{PlatformCount: 6}, Signals{PlatformCount: 4}, Signals{PlatformCount: 5}, 5, 5},
		{"wa-until-dawn", Signals{HadWA10ThenAC: true}, Signals{HadWA10ThenAC: false}, Signals{HadWA10ThenAC: true}, 1, 1},
		{"penalty-sitter", Signals{WAtoACOver24h: true}, Signals{WAtoACOver24h: false}, Signals{WAtoACOver24h: true}, 1, 1},
		{"red-temperature", Signals{MaxSameProblemIn30m: 10}, Signals{MaxSameProblemIn30m: 7}, Signals{MaxSameProblemIn30m: 8}, 1, 1},
		{"rush-wa", Signals{MaxWAIn5m: 12}, Signals{MaxWAIn5m: 9}, Signals{MaxWAIn5m: 10}, 10, 10},
		{"compiler-victim", Signals{TotalCE: 15}, Signals{TotalCE: 9}, Signals{TotalCE: 10}, 10, 10},
		{"first-try-soul", Signals{FirstTryAC: true}, Signals{FirstTryAC: false}, Signals{FirstTryAC: true}, 1, 1},
		{"zero-legend", Signals{MidnightACIn10m: true}, Signals{MidnightACIn10m: false}, Signals{MidnightACIn10m: true}, 1, 1},
		{"luogu-at-four", Signals{SubmitAt4: true}, Signals{SubmitAt4: false}, Signals{SubmitAt4: true}, 1, 1},
		{"hands-on", Signals{MaxAcIn1h: 6}, Signals{MaxAcIn1h: 4}, Signals{MaxAcIn1h: 5}, 5, 5},
		{"sus-opened", Signals{MaxConsecutiveAC: 16}, Signals{MaxConsecutiveAC: 14}, Signals{MaxConsecutiveAC: 15}, 15, 15},
		{"hands-off", Signals{MaxWAIn1h: 10}, Signals{MaxWAIn1h: 7}, Signals{MaxWAIn1h: 8}, 8, 8},
		{"sus-cannot", Signals{MaxConsecutiveWA: 18}, Signals{MaxConsecutiveWA: 14}, Signals{MaxConsecutiveWA: 15}, 15, 15},
		{"last-stand", Signals{HadWA7ThenAC: true}, Signals{HadWA7ThenAC: false}, Signals{HadWA7ThenAC: true}, 1, 1},
		{"retirement-failed", Signals{Retirement30dThenAC: true}, Signals{Retirement30dThenAC: false}, Signals{Retirement30dThenAC: true}, 1, 1},
		{"seven-day-practice", Signals{StreakAc7Days: true}, Signals{StreakAc7Days: false}, Signals{StreakAc7Days: true}, 1, 1},
		{"monthly-ascetic", Signals{StreakSubmit30: true}, Signals{StreakSubmit30: false}, Signals{StreakSubmit30: true}, 1, 1},
		{"streak-rehab", Signals{NoSubmit14dThenAC: true}, Signals{NoSubmit14dThenAC: false}, Signals{NoSubmit14dThenAC: true}, 1, 1},
		{"retirement-edge", Signals{NoAC30dThenAC: true}, Signals{NoAC30dThenAC: false}, Signals{NoAC30dThenAC: true}, 1, 1},
		{"three-days-fishing", Signals{FishingMonth: true}, Signals{FishingMonth: false}, Signals{FishingMonth: true}, 1, 1},
		{"daily-small-burst", Signals{MaxDailyAC: 6}, Signals{MaxDailyAC: 4}, Signals{MaxDailyAC: 5}, 5, 5},
		{"daily-board-sweep", Signals{MaxDailyAC: 25}, Signals{MaxDailyAC: 19}, Signals{MaxDailyAC: 20}, 20, 20},
		{"daily-redline", Signals{MaxDailyWA: 25}, Signals{MaxDailyWA: 19}, Signals{MaxDailyWA: 20}, 20, 20},
		{"problem-marathon", Signals{MaxDailySubmit: 60}, Signals{MaxDailySubmit: 49}, Signals{MaxDailySubmit: 50}, 50, 50},
		{"high-intensity-training", Signals{Had3Days20Submits: true}, Signals{Had3Days20Submits: false}, Signals{Had3Days20Submits: true}, 1, 1},
		{"new-year-ac", Signals{NewYearHourAC: true}, Signals{NewYearHourAC: false}, Signals{NewYearHourAC: true}, 1, 1},
		{"three-line-love-letter", Signals{ThreeLoveLetterDays: true}, Signals{ThreeLoveLetterDays: false}, Signals{ThreeLoveLetterDays: true}, 1, 1},
		{"midnight-judge", Signals{MidnightSubmitCount: 120}, Signals{MidnightSubmitCount: 99}, Signals{MidnightSubmitCount: 100}, 100, 100},
		{"night-limited-skin", Signals{NightAcPercentile: 95}, Signals{NightAcPercentile: 89}, Signals{NightAcPercentile: 90}, 1, 1},
		{"undead-revival", Signals{WAtoACOver30d: true}, Signals{WAtoACOver30d: false}, Signals{WAtoACOver30d: true}, 1, 1},
		{"not-bro", Signals{WAtoACOver100d: true}, Signals{WAtoACOver100d: false}, Signals{WAtoACOver100d: true}, 1, 1},
		{"volume-king-trainee", Signals{SubmitPercentile: 90}, Signals{SubmitPercentile: 79}, Signals{SubmitPercentile: 80}, 80, 80},
		{"reckless-submitter", Signals{SubmitPercentile: 85, AcRate: 20, SiteAcRateMedian: 30}, Signals{SubmitPercentile: 85, AcRate: 40, SiteAcRateMedian: 30}, Signals{SubmitPercentile: 80, AcRate: 29.9, SiteAcRateMedian: 30}, 1, 1},
		{"quiet-master", Signals{AcRatePercentile: 95, TotalSubmit: 100, SiteSubmitMedian: 200}, Signals{AcRatePercentile: 95, TotalSubmit: 300, SiteSubmitMedian: 200}, Signals{AcRatePercentile: 90, TotalSubmit: 199, SiteSubmitMedian: 200}, 1, 1},
		{"one-of-a-kind", Signals{UniqueAcMinute: true}, Signals{UniqueAcMinute: false}, Signals{UniqueAcMinute: true}, 1, 1},
		{"site-redest-day", Signals{SiteDailyWAFirst: true}, Signals{SiteDailyWAFirst: false}, Signals{SiteDailyWAFirst: true}, 1, 1},
		{"today-volume-king", Signals{SiteTodaySubmitFirst: true}, Signals{SiteTodaySubmitFirst: false}, Signals{SiteTodaySubmitFirst: true}, 1, 1},
		{"today-lucky-ac", Signals{TodaySubmit: 10, TodayAcRatePercentile: 100}, Signals{TodaySubmit: 9, TodayAcRatePercentile: 100}, Signals{TodaySubmit: 10, TodayAcRatePercentile: 99}, 1, 1},
		{"off-peak-master", Signals{OffPeakPercentile: 97}, Signals{OffPeakPercentile: 94}, Signals{OffPeakPercentile: 95}, 95, 95},
		{"solo-carry-double-pit", Signals{TeamAC: 10, MemberAC: 9}, Signals{TeamAC: 10, MemberAC: 6}, Signals{TeamAC: 10, MemberAC: 7}, 70, 70},
		{"little-jail-bro", Signals{TeamWA: 10, MemberWA: 9}, Signals{TeamWA: 9, MemberWA: 9}, Signals{TeamWA: 10, MemberWA: 7}, 70, 70},
		{"ququ-chan", Signals{TeamAC: 20, MemberAC: 1, MemberSubmit: 3}, Signals{TeamAC: 9, MemberAC: 0, MemberSubmit: 3}, Signals{TeamAC: 10, MemberAC: 0, MemberSubmit: 1}, 1, 1},
		{"amnesia", Signals{PasswordChangeCount: 12}, Signals{PasswordChangeCount: 10}, Signals{PasswordChangeCount: 11}, 11, 11},
	}
	if len(cases) != 48 {
		t.Fatalf("case rows = %d, want 48", len(cases))
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			def, ok := DefinitionByKey(tc.key)
			if !ok {
				t.Fatalf("key %q not in registry", tc.key)
			}
			unlocked, progress := def.Evaluate(tc.yes)
			if !unlocked {
				t.Fatalf("%s: positive signals not unlocked", tc.key)
			}
			if tc.wantYes >= 0 && progress != tc.wantYes {
				t.Fatalf("%s: yes progress = %d, want %d", tc.key, progress, tc.wantYes)
			}
			if unlocked, progress = def.Evaluate(tc.no); unlocked {
				t.Fatalf("%s: negative signals unlocked (progress %d)", tc.key, progress)
			}
			unlocked, progress = def.Evaluate(tc.edge)
			if !unlocked {
				t.Fatalf("%s: boundary signals not unlocked", tc.key)
			}
			if tc.wantEdge >= 0 && progress != tc.wantEdge {
				t.Fatalf("%s: edge progress = %d, want %d", tc.key, progress, tc.wantEdge)
			}
		})
	}
}

func TestEvaluateAllAndVersion(t *testing.T) {
	t.Parallel()
	results := EvaluateAll(Signals{TotalAC: 100, PlatformCount: 5, MaxDailyAC: 20})
	if len(results) != 48 {
		t.Fatalf("results = %d", len(results))
	}
	for _, result := range results {
		if result.RuleVersion != RuleVersion {
			t.Fatalf("%s rule_version = %d", result.Key, result.RuleVersion)
		}
	}
	byKey := map[string]Result{}
	for _, result := range results {
		byKey[result.Key] = result
	}
	if !byKey["hundred-ac"].Unlocked || byKey["thousand-ac"].Unlocked {
		t.Fatal("total-AC tiering wrong")
	}
}

func TestEligibilityAndPercentile(t *testing.T) {
	t.Parallel()
	eligible := []User{
		{Role: "STUDENT", Status: "ACTIVE"},
		{Role: "ADMIN", Status: "ACTIVE"},
		{Role: "ASSISTANT", Status: "ACTIVE"},
	}
	for _, user := range eligible {
		if !Eligible(user) {
			t.Fatalf("eligible user rejected: %+v", user)
		}
	}
	ineligible := []User{
		{Role: "TEACHER", Status: "ACTIVE"},
		{Role: "STUDENT", Status: "LEFT"},
		{Role: "STUDENT", Status: "ACTIVE", IsTest: true},
		{Role: "STUDENT", Status: "ACTIVE", Deleted: true},
	}
	for _, user := range ineligible {
		if Eligible(user) {
			t.Fatalf("ineligible user accepted: %+v", user)
		}
	}
	if p, ok := Percentile(5, 10, 1); !ok || p != 50 {
		t.Fatalf("Percentile = %v/%v", p, ok)
	}
	if _, ok := Percentile(5, 10, MinSampleNight); ok {
		t.Fatal("percentile produced below minimum sample")
	}
	if p, ok := Percentile(10, 10, 1); !ok || p != 90 {
		t.Fatalf("self must not count as strictly less: %v/%v", p, ok)
	}
	if Median([]float64{1, 2, 3}) != 2 || Median([]float64{1, 2, 3, 4}) != 2.5 {
		t.Fatal("Median wrong")
	}
}
