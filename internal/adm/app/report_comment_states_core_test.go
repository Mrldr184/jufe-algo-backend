package app

import "testing"

func TestCommentStatesCoreSections(t *testing.T) {
	t.Run("overview", func(t *testing.T) {
		ov := func(eligible, cur, prev int64) *reportContext {
			return &reportContext{facts: reportFacts{
				IAM: IAMReportData{EligibleMembers: eligible},
				OJD: OJDReportActivity{Submits: cur}, PrevOJD: OJDReportActivity{Submits: prev},
			}}
		}
		assertCommentFixtures(t, "overview", overviewRules, overviewFallback, []commentFixture[overviewState]{
			{overviewNoEligibleMembers, ov(0, 0, 0)},
			{overviewBothQuiet, ov(20, 0, 0)},
			{overviewQuietAfterActivity, ov(20, 0, 23)},
			{overviewFirstActivity, ov(12, 6, 0)},
			{overviewLowSample, ov(20, 7, 5)},
			{overviewSurge, ov(200, 120, 80)},
			{overviewDip, ov(200, 60, 100)},
			{overviewFlat, ov(200, 100, 100)},
			{overviewSteady, ov(200, 110, 100)},
		})
	})

	t.Run("member_scope", func(t *testing.T) {
		ms := func(accounts, eligible, active int64) *reportContext {
			return &reportContext{facts: reportFacts{
				IAM: IAMReportData{AccountsTotal: accounts, EligibleMembers: eligible},
				OJD: OJDReportActivity{ActiveMembers: active},
			}}
		}
		assertCommentFixtures(t, "member_scope", memberScopeRules, memberScopeFallback, []commentFixture[memberScopeState]{
			{memberScopeNoAccounts, ms(0, 0, 0)},
			{memberScopeNoEligible, ms(5, 0, 0)},
			{memberScopeSingleActive, ms(1, 1, 1)},
			{memberScopeSingleIdle, ms(1, 1, 0)},
			{memberScopeAllZero, ms(32, 20, 0)},
			{memberScopeAllActive, ms(32, 20, 20)},
			{memberScopePartial, ms(32, 20, 13)},
		})
	})

	t.Run("account_roles", func(t *testing.T) {
		ar := func(student, assistant, admin, teacher int64) *reportContext {
			return &reportContext{facts: reportFacts{IAM: IAMReportData{
				RoleStudent: student, RoleAssistant: assistant, RoleAdmin: admin, RoleTeacher: teacher,
			}}}
		}
		assertCommentFixtures(t, "account_roles", accountRolesRules, accountRolesFallback, []commentFixture[accountRolesState]{
			{accountRolesEmpty, ar(0, 0, 0, 0)},
			{accountRolesLowVolume, ar(2, 0, 0, 0)},
			{accountRolesTieTop, ar(5, 5, 0, 0)},
			{accountRolesDominant, ar(80, 10, 5, 5)},
			{accountRolesLead, ar(40, 30, 20, 10)},
		})
	})

	t.Run("daily_activity", func(t *testing.T) {
		day := func(date string, submits int64) OJDReportDay {
			return OJDReportDay{Date: date, Submits: submits}
		}
		daily := func(submits int64, days ...OJDReportDay) *reportContext {
			return &reportContext{window: commentWeekWindow(), facts: reportFacts{
				OJD: OJDReportActivity{Submits: submits, Daily: days},
			}}
		}
		assertCommentFixtures(t, "daily_activity", dailyActivityRules, dailyActivityFallback, []commentFixture[dailyActivityState]{
			{dailyActivityEmpty, daily(0)},
			{dailyActivityOneDay, daily(5, day("2026-12-14", 5))},
			{dailyActivityPeakTie, daily(10, day("2026-12-14", 4), day("2026-12-15", 4), day("2026-12-16", 1), day("2026-12-17", 1))},
			{dailyActivityPeakDominant, daily(100, day("2026-12-14", 80), day("2026-12-15", 10), day("2026-12-16", 10))},
			{dailyActivityAllDays, daily(54, day("2026-12-14", 8), day("2026-12-15", 10), day("2026-12-16", 7), day("2026-12-17", 7), day("2026-12-18", 7), day("2026-12-19", 7), day("2026-12-20", 8))},
			{dailyActivitySpread, daily(28, day("2026-12-14", 10), day("2026-12-15", 8), day("2026-12-16", 6), day("2026-12-17", 4))},
		})
	})

	t.Run("active_day_distribution", func(t *testing.T) {
		ad := func(eligible int64, counts map[int]int64) *reportContext {
			return &reportContext{window: commentWeekWindow(), facts: reportFacts{
				IAM: IAMReportData{EligibleMembers: eligible},
				OJD: OJDReportActivity{DayCounts: counts},
			}}
		}
		assertCommentFixtures(t, "active_day_distribution", activeDayRules, activeDayFallback, []commentFixture[activeDayState]{
			{activeDayEmpty, ad(0, nil)},
			{activeDayAllZero, ad(20, map[int]int64{0: 20})},
			{activeDayTopTie, ad(20, map[int]int64{1: 10, 2: 10})},
			{activeDayZeroLeads, ad(20, map[int]int64{0: 12, 1: 5, 2: 3})},
			{activeDayAllActiveTop, ad(20, map[int]int64{1: 5, 2: 8, 4: 7})},
			{activeDayTopLeads, ad(20, map[int]int64{0: 4, 1: 5, 2: 8, 4: 3})},
		})
	})

	t.Run("submit_hour_distribution", func(t *testing.T) {
		hour := func(submits int64, buckets [4]int64) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: submits, HourBuckets: buckets}}}
		}
		assertCommentFixtures(t, "submit_hour_distribution", submitHourRules, submitHourFallback, []commentFixture[submitHourState]{
			{submitHourEmpty, hour(0, [4]int64{})},
			{submitHourTopTie, hour(60, [4]int64{20, 20, 10, 10})},
			{submitHourNight, hour(100, [4]int64{50, 10, 20, 20})},
			{submitHourMorning, hour(100, [4]int64{10, 45, 25, 20})},
			{submitHourAfternoon, hour(100, [4]int64{5, 20, 50, 25})},
			{submitHourEvening, hour(100, [4]int64{5, 5, 10, 80})},
		})
	})

	t.Run("submit_weekday_distribution", func(t *testing.T) {
		wd := func(submits int64, days [7]int64) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: submits, Weekdays: days}}}
		}
		assertCommentFixtures(t, "submit_weekday_distribution", submitWeekdayRules, submitWeekdayFallback, []commentFixture[submitWeekdayState]{
			{submitWeekdayEmpty, wd(0, [7]int64{})},
			{submitWeekdayTopTie, wd(30, [7]int64{10, 10, 5, 5, 0, 0, 0})},
			{submitWeekdayWeekend, wd(100, [7]int64{5, 5, 5, 5, 5, 60, 15})},
			{submitWeekdayWeekday, wd(100, [7]int64{5, 10, 10, 10, 40, 15, 10})},
		})
	})

	t.Run("verdict_distribution", func(t *testing.T) {
		vd := func(submits, ac int64, verdicts map[string]int64) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: submits, ACSubmits: ac, Verdicts: verdicts}}}
		}
		assertCommentFixtures(t, "verdict_distribution", verdictRules, verdictFallback, []commentFixture[verdictState]{
			{verdictEmpty, vd(0, 0, nil)},
			{verdictNoAC, vd(10, 0, map[string]int64{"WRONG_ANSWER": 8, "TIME_LIMIT_EXCEEDED": 2})},
			{verdictAllAC, vd(10, 10, map[string]int64{"AC": 10})},
			{verdictTopTie, vd(10, 5, map[string]int64{"AC": 5, "WRONG_ANSWER": 5})},
			{verdictACLeads, vd(10, 6, map[string]int64{"AC": 6, "WRONG_ANSWER": 3, "TIME_LIMIT_EXCEEDED": 1})},
			{verdictWALeads, vd(10, 3, map[string]int64{"AC": 3, "WRONG_ANSWER": 5, "TIME_LIMIT_EXCEEDED": 2})},
			{verdictOtherLeads, vd(10, 2, map[string]int64{"AC": 2, "WRONG_ANSWER": 1, "TIME_LIMIT_EXCEEDED": 5, "RUNTIME_ERROR": 2})},
		})
	})

	t.Run("language_distribution", func(t *testing.T) {
		lang := func(submits int64, items ...OJDReportLanguage) *reportContext {
			return &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: submits, Languages: items}}}
		}
		assertCommentFixtures(t, "language_distribution", languageRules, languageFallback, []commentFixture[languageState]{
			{languageEmpty, lang(0)},
			{languageAllUnlabeled, lang(8, OJDReportLanguage{Label: "__none__", Value: 8})},
			{languageSingleLanguage, lang(10, OJDReportLanguage{Label: "C++", Value: 10})},
			{languageTopTie, lang(12, OJDReportLanguage{Label: "C++", Value: 5}, OJDReportLanguage{Label: "Python", Value: 5}, OJDReportLanguage{Label: "Java", Value: 2})},
			{languageUnlabeledLeads, lang(10, OJDReportLanguage{Label: "__none__", Value: 6}, OJDReportLanguage{Label: "C++", Value: 4})},
			{languageLead, lang(50, OJDReportLanguage{Label: "Python", Value: 30}, OJDReportLanguage{Label: "C++", Value: 15}, OJDReportLanguage{Label: "Java", Value: 5})},
		})
	})
}
