package app

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func requireCommentState[S ~string](t *testing.T, label string, rules []commentRule[S], fallback string, rc *reportContext, want S) string {
	t.Helper()
	state, text, ok := pickComment(rules, rc, fallback)
	if !ok {
		t.Fatalf("%s: no rule matched, fallback=%q", label, text)
	}
	if state != want {
		t.Fatalf("%s: state=%q, want %q; text=%q", label, state, want, text)
	}
	if text == fallback || text == commentFallback {
		t.Fatalf("%s: reachable state rendered a defense tail", label)
	}
	checkCommentText(t, label, text)
	return text
}

func TestCommentBoundaryThresholds(t *testing.T) {
	t.Run("overview comparisons", func(t *testing.T) {
		ov := func(eligible, cur, prev int64) *reportContext {
			return &reportContext{facts: reportFacts{
				IAM: IAMReportData{EligibleMembers: eligible},
				OJD: OJDReportActivity{Submits: cur}, PrevOJD: OJDReportActivity{Submits: prev},
			}}
		}
		requireCommentState(t, "cur=9", overviewRules, overviewFallback, ov(20, 9, 5), overviewLowSample)
		requireCommentState(t, "cur=10", overviewRules, overviewFallback, ov(20, 10, 10), overviewFlat)
		requireCommentState(t, "prev=0 never compares", overviewRules, overviewFallback, ov(20, 10, 0), overviewFirstActivity)
		requireCommentState(t, "pct=+20.0", overviewRules, overviewFallback, ov(200, 120, 100), overviewSurge)
		requireCommentState(t, "pct=+19", overviewRules, overviewFallback, ov(200, 119, 100), overviewSteady)
		requireCommentState(t, "pct=-20.0", overviewRules, overviewFallback, ov(200, 80, 100), overviewDip)
		requireCommentState(t, "pct=-19", overviewRules, overviewFallback, ov(200, 81, 100), overviewSteady)
		requireCommentState(t, "eligible beats comparisons", overviewRules, overviewFallback, ov(0, 120, 100), overviewNoEligibleMembers)
	})

	t.Run("account roles boundaries", func(t *testing.T) {
		ar := func(student, assistant, admin, teacher int64) *reportContext {
			return &reportContext{facts: reportFacts{IAM: IAMReportData{RoleStudent: student, RoleAssistant: assistant, RoleAdmin: admin, RoleTeacher: teacher}}}
		}
		requireCommentState(t, "total=2 low volume", accountRolesRules, accountRolesFallback, ar(1, 1, 0, 0), accountRolesLowVolume)
		requireCommentState(t, "total=3 tie", accountRolesRules, accountRolesFallback, ar(1, 1, 1, 0), accountRolesTieTop)
		requireCommentState(t, "top=2 of 4 is not dominant", accountRolesRules, accountRolesFallback, ar(2, 1, 0, 1), accountRolesLead)
		requireCommentState(t, "top=3 of 5 is dominant", accountRolesRules, accountRolesFallback, ar(3, 1, 1, 0), accountRolesDominant)
	})

	t.Run("daily activity dominant boundary", func(t *testing.T) {
		rc := &reportContext{window: commentWeekWindow(), facts: reportFacts{OJD: OJDReportActivity{Submits: 10, Daily: []OJDReportDay{
			{Date: "2026-12-14", Submits: 5}, {Date: "2026-12-15", Submits: 3}, {Date: "2026-12-16", Submits: 2},
		}}}}
		requireCommentState(t, "peak*2==total is not dominant", dailyActivityRules, dailyActivityFallback, rc, dailyActivitySpread)
		rc = &reportContext{window: commentWeekWindow(), facts: reportFacts{OJD: OJDReportActivity{Submits: 10, Daily: []OJDReportDay{
			{Date: "2026-12-14", Submits: 6}, {Date: "2026-12-15", Submits: 2}, {Date: "2026-12-16", Submits: 2},
		}}}}
		requireCommentState(t, "peak*2>total is dominant", dailyActivityRules, dailyActivityFallback, rc, dailyActivityPeakDominant)
		text := requireCommentState(t, "peak tie hides peak day", dailyActivityRules, dailyActivityFallback,
			&reportContext{window: commentWeekWindow(), facts: reportFacts{OJD: OJDReportActivity{Submits: 8, Daily: []OJDReportDay{
				{Date: "2026-12-14", Submits: 4}, {Date: "2026-12-15", Submits: 4},
			}}}}, dailyActivityPeakTie)
		if strings.Contains(text, "12-14") || strings.Contains(text, "12-15") {
			t.Fatalf("tie wording must not single out a peak day: %q", text)
		}
	})

	t.Run("active day zero bucket tie", func(t *testing.T) {
		rc := &reportContext{window: commentWeekWindow(), facts: reportFacts{
			IAM: IAMReportData{EligibleMembers: 20}, OJD: OJDReportActivity{DayCounts: map[int]int64{0: 10, 1: 10}},
		}}
		requireCommentState(t, "zero bucket tied", activeDayRules, activeDayFallback, rc, activeDayTopTie)
	})

	t.Run("submit hour single submit", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 1, HourBuckets: [4]int64{0, 0, 1, 0}}}}
		requireCommentState(t, "single afternoon submit", submitHourRules, submitHourFallback, rc, submitHourAfternoon)
		rc = &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 1, Weekdays: [7]int64{0, 0, 0, 0, 0, 0, 1}}}}
		requireCommentState(t, "single sunday submit", submitWeekdayRules, submitWeekdayFallback, rc, submitWeekdayWeekend)
	})

	t.Run("verdict single non-AC bucket", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10, ACSubmits: 0, Verdicts: map[string]int64{"WRONG_ANSWER": 10}}}}
		requireCommentState(t, "all WA is NO_AC", verdictRules, verdictFallback, rc, verdictNoAC)
	})

	t.Run("language long label and blank label", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 12, Languages: []OJDReportLanguage{{Label: "VeryLongLanguageName", Value: 10}, {Label: "C++", Value: 2}}}}}
		text := requireCommentState(t, "long language label", languageRules, languageFallback, rc, languageLead)
		if !strings.Contains(text, "VeryLongL…") {
			t.Fatalf("long language label was not truncated to 9 runes + ellipsis: %q", text)
		}
		if utf8.RuneCountInString(text) > 40 {
			t.Fatalf("long language comment runes=%d", utf8.RuneCountInString(text))
		}
		rc = &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 8, Languages: []OJDReportLanguage{{Label: "", Value: 8}}}}}
		requireCommentState(t, "blank label maps to unlabeled", languageRules, languageFallback, rc, languageAllUnlabeled)
	})

	t.Run("leetcode negative or unexpected increase falls through", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: 20}, OJD: OJDReportActivity{Leetcode: OJDReportLeetcode{SnapshotUsers: 8, BaselineUsers: 8, SolvedIncrease: commentInt64(-1)}}}}
		assertCommentFallback(t, "leetcode negative increase", leetcodeRules, leetcodeFallback, rc)
		rc = &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: 20}, OJD: OJDReportActivity{Leetcode: OJDReportLeetcode{SnapshotUsers: 8, SolvedIncrease: commentInt64(3)}}}}
		assertCommentFallback(t, "leetcode increase without baseline", leetcodeRules, leetcodeFallback, rc)
	})

	t.Run("top twice the runner up", func(t *testing.T) {
		hot := func(acs ...int64) *reportContext {
			rows := make([]OJDReportHotProblem, 0, len(acs))
			for _, ac := range acs {
				rows = append(rows, OJDReportHotProblem{ACMembers: ac, Submitters: ac + 1, Submits: ac + 2})
			}
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{HotProblems: rows}}}
		}
		requireCommentState(t, "hot 12>=2*6", hotProblemsRules, hotProblemsFallback, hot(12, 6, 2), hotProblemsDominant)
		requireCommentState(t, "hot 11<2*6", hotProblemsRules, hotProblemsFallback, hot(11, 6, 2), hotProblemsLead)

		classes := func(kind string, solved ...int64) *reportContext {
			rows := make([]OJDReportClass, 0, len(solved))
			for i, s := range solved {
				rows = append(rows, OJDReportClass{Name: string(rune('a' + i)), Type: kind, Members: 5, Submits: 10 + int64(i), SolvedPairs: s})
			}
			return &reportContext{facts: reportFacts{Classes: rows}}
		}
		requireCommentState(t, "admin classes 16>=2*8", adminClassesRules, adminClassesFallback, classes("ADMIN", 16, 8, 2), classStandingDominant)
		requireCommentState(t, "admin classes 15<2*8", adminClassesRules, adminClassesFallback, classes("ADMIN", 15, 8, 2), classStandingLead)
		requireCommentState(t, "elective classes 16>=2*8", electiveClassesRules, electiveClassesFallback, classes("ELECTIVE", 16, 8, 2), classStandingDominant)
		requireCommentState(t, "elective classes 15<2*8", electiveClassesRules, electiveClassesFallback, classes("ELECTIVE", 15, 8, 2), classStandingLead)

		teams := func(solved ...int64) *reportContext {
			rows := make([]OJDReportTeam, 0, len(solved))
			for i, s := range solved {
				rows = append(rows, OJDReportTeam{Name: string(rune('a' + i)), Members: 5, Submits: 10 + int64(i), SolvedPairs: s})
			}
			return &reportContext{facts: reportFacts{Teams: rows}}
		}
		requireCommentState(t, "teams 16>=2*8", teamsRules, teamsFallback, teams(16, 8, 2), teamsDominant)
		requireCommentState(t, "teams 15<2*8", teamsRules, teamsFallback, teams(15, 8, 2), teamsLead)

		contests := func(acMax ...int64) *reportContext {
			rows := make([]OJDReportContest, 0, len(acMax))
			for i, m := range acMax {
				rows = append(rows, OJDReportContest{Name: string(rune('a' + i)), ACMax: m, Participants: 10})
			}
			return &reportContext{facts: reportFacts{Contests: rows}}
		}
		requireCommentState(t, "contests 12>=2*6", contestsRules, contestsFallback, contests(12, 6, 1), contestsDominant)
		requireCommentState(t, "contests 11<2*6", contestsRules, contestsFallback, contests(11, 6, 1), contestsLead)

		articles := func(views ...int64) *reportContext {
			rows := make([]CultureArticleReport, 0, len(views))
			for _, v := range views {
				rows = append(rows, CultureArticleReport{Title: "t", Views: v})
			}
			return &reportContext{facts: reportFacts{Culture: CultureReportData{TopArticles: rows}}}
		}
		requireCommentState(t, "articles 80>=2*40", cultureTopArticlesRules, cultureTopArticlesFallback, articles(80, 40, 5), cultureTopArticlesDominant)
		requireCommentState(t, "articles 79<2*40", cultureTopArticlesRules, cultureTopArticlesFallback, articles(79, 40, 5), cultureTopArticlesLead)

		bind := func(eligible int64, values map[string]int64) *reportContext {
			bindings := make([]OJIReportBinding, 0, len(values))
			for _, platform := range ojBindingPlatformOrder {
				if v, ok := values[platform]; ok {
					bindings = append(bindings, OJIReportBinding{Platform: platform, BoundMembers: v})
				}
			}
			return &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: eligible}, OJIState: OJIReportState{Bindings: bindings}}}
		}
		requireCommentState(t, "bindings 12>=2*6 despite eligible=20", ojBindingsRules, ojBindingsFallback, bind(20, map[string]int64{"CODEFORCES": 12, "ATCODER": 6}), ojBindingsDominant)
		requireCommentState(t, "bindings 11<2*6", ojBindingsRules, ojBindingsFallback, bind(20, map[string]int64{"CODEFORCES": 11, "ATCODER": 6}), ojBindingsLead)
	})

	t.Run("inactive exactly half is SOME_INACTIVE", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Rank: OJDReportRanking{Members: append(commentMembersN(2, OJDReportMember{}), commentMembersN(2, OJDReportMember{Submits: 1})...)}}}
		requireCommentState(t, "2 of 4 inactive", inactiveMembersRules, inactiveMembersFallback, rc, inactiveMembersSomeInactive)
	})

	t.Run("ops action exactly half is not dominant", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Ops: OpsReportData{Total: 100, Actions: []OpsActionReport{
			{Action: "a", Value: 50}, {Action: "b", Value: 25}, {Action: "c", Value: 15}, {Action: "d", Value: 10},
		}}}}
		requireCommentState(t, "top 50 of 100", opsActionsRules, opsActionsFallback, rc, opsActionsActionLead)
	})

	t.Run("sync failure priority", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJI: OJIReportWindow{SyncJobsCreated: 5, SyncJobsSucceeded: 3, SyncJobsFailed: 2, PluginRunsStarted: 5, PluginRunsFailed: 1}}}
		requireCommentState(t, "both failures prefer sync jobs", syncActivityRules, syncActivityFallback, rc, syncActivitySyncJobFailures)
	})
}
