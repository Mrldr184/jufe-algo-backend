package app

import "testing"

// TestCommentDefenseTailsReachOnlyOnBrokenInvariants drives each defense tail with
// a fact set that violates that section's invariants and asserts pickComment refuses it.
func TestCommentDefenseTailsReachOnlyOnBrokenInvariants(t *testing.T) {
	t.Run("overview", func(t *testing.T) {
		assertCommentFallback(t, "overview", overviewRules, overviewFallback, &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: -1}}})
	})
	t.Run("member_scope", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{IAM: IAMReportData{AccountsTotal: 1, EligibleMembers: 1}, OJD: OJDReportActivity{ActiveMembers: 2}}}
		assertCommentFallback(t, "member_scope", memberScopeRules, memberScopeFallback, rc)
	})
	t.Run("account_roles", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{IAM: IAMReportData{RoleStudent: -1, RoleAdmin: 2}}}
		assertCommentFallback(t, "account_roles", accountRolesRules, accountRolesFallback, rc)
	})
	t.Run("daily_activity", func(t *testing.T) {
		rc := &reportContext{window: commentWeekWindow(), facts: reportFacts{OJD: OJDReportActivity{Submits: 10}}}
		assertCommentFallback(t, "daily_activity", dailyActivityRules, dailyActivityFallback, rc)
	})
	t.Run("active_day_distribution", func(t *testing.T) {
		rc := &reportContext{window: commentWeekWindow(), facts: reportFacts{IAM: IAMReportData{EligibleMembers: 5}, OJD: OJDReportActivity{DayCounts: map[int]int64{0: 1}}}}
		assertCommentFallback(t, "active_day_distribution", activeDayRules, activeDayFallback, rc)
	})
	t.Run("submit_hour_distribution", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10, HourBuckets: [4]int64{1, 1, 1, 1}}}}
		assertCommentFallback(t, "submit_hour_distribution", submitHourRules, submitHourFallback, rc)
	})
	t.Run("submit_weekday_distribution", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10}}}
		assertCommentFallback(t, "submit_weekday_distribution", submitWeekdayRules, submitWeekdayFallback, rc)
	})
	t.Run("verdict_distribution", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10, Verdicts: map[string]int64{"WRONG_ANSWER": 5}}}}
		assertCommentFallback(t, "verdict_distribution", verdictRules, verdictFallback, rc)
	})
	t.Run("language_distribution", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10, Languages: []OJDReportLanguage{{Label: "C++", Value: 4}}}}}
		assertCommentFallback(t, "language_distribution", languageRules, languageFallback, rc)
	})
	t.Run("platform_activity", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{Submits: 10}}}
		assertCommentFallback(t, "platform_activity", platformActivityRules, platformActivityFallback, rc)
	})
	t.Run("leetcode_snapshots", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: 20}, OJD: OJDReportActivity{Leetcode: OJDReportLeetcode{SnapshotUsers: 8, BaselineUsers: 8}}}}
		assertCommentFallback(t, "leetcode_snapshots", leetcodeRules, leetcodeFallback, rc)
	})
	t.Run("hot_problems", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJD: OJDReportActivity{HotProblems: []OJDReportHotProblem{{ACMembers: -1}}}}}
		assertCommentFallback(t, "hot_problems", hotProblemsRules, hotProblemsFallback, rc)
	})
	t.Run("members", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Rank: OJDReportRanking{Members: []OJDReportMember{{Submits: 0, Rank: 1}}}}}
		assertCommentFallback(t, "members", membersRules, membersFallback, rc)
	})
	t.Run("inactive_members", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Rank: OJDReportRanking{Members: []OJDReportMember{{Submits: -1}}}}}
		assertCommentFallback(t, "inactive_members", inactiveMembersRules, inactiveMembersFallback, rc)
	})
	t.Run("admin_classes", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Classes: []OJDReportClass{{Type: "ADMIN", Members: -1}}}}
		assertCommentFallback(t, "admin_classes", adminClassesRules, adminClassesFallback, rc)
	})
	t.Run("elective_classes", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Classes: []OJDReportClass{{Type: "ELECTIVE", Members: -1}}}}
		assertCommentFallback(t, "elective_classes", electiveClassesRules, electiveClassesFallback, rc)
	})
	t.Run("teams", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Teams: []OJDReportTeam{{Members: -1}}}}
		assertCommentFallback(t, "teams", teamsRules, teamsFallback, rc)
	})
	t.Run("team_activity", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Team: TeamActivityData{TeamsActive: 0, TeamsCreated: 1}}}
		assertCommentFallback(t, "team_activity", teamActivityRules, teamActivityFallback, rc)
	})
	t.Run("task_overview", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Tasks: TaskReportData{TasksDue: 1, Due: []TaskDueReportRow{{TotalMembers: 1, DoneMembers: 2}}}}}
		assertCommentFallback(t, "task_overview", taskOverviewRules, taskOverviewFallback, rc)
	})
	t.Run("tasks_due", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Tasks: TaskReportData{Due: []TaskDueReportRow{{TotalMembers: 1, DoneMembers: 2}}}}}
		assertCommentFallback(t, "tasks_due", tasksDueRules, tasksDueFallback, rc)
	})
	t.Run("contests", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Contests: []OJDReportContest{{ACMax: -1}}}}
		assertCommentFallback(t, "contests", contestsRules, contestsFallback, rc)
	})
	t.Run("achievements", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Achievements: OJDReportAchievements{Unlocks: 1, UnlockedMembers: 2}}}
		assertCommentFallback(t, "achievements", achievementsRules, achievementsFallback, rc)
	})
	t.Run("achievement_badges", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Achievements: OJDReportAchievements{Unlocks: 2, Counts: map[string]int64{"first-ac": 1}}}}
		assertCommentFallback(t, "achievement_badges", achievementBadgesRules, achievementBadgesFallback, rc)
	})
	t.Run("content_culture", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Culture: CultureReportData{LikesAdded: -1}}}
		assertCommentFallback(t, "content_culture", contentCultureRules, contentCultureFallback, rc)
	})
	t.Run("culture_categories", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Culture: CultureReportData{ArticlesPublished: 10}}}
		assertCommentFallback(t, "culture_categories", cultureCategoriesRules, cultureCategoriesFallback, rc)
	})
	t.Run("culture_top_articles", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Culture: CultureReportData{TopArticles: []CultureArticleReport{{Views: -1}}}}}
		assertCommentFallback(t, "culture_top_articles", cultureTopArticlesRules, cultureTopArticlesFallback, rc)
	})
	t.Run("organization", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Org: ORGReportData{ClassesActive: 4, RosterStudents: 10, RosterClaimed: 1}}}
		assertCommentFallback(t, "organization", organizationRules, organizationFallback, rc)
	})
	t.Run("oj_bindings", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{IAM: IAMReportData{EligibleMembers: 1}, OJIState: OJIReportState{Bindings: []OJIReportBinding{{Platform: "CODEFORCES", BoundMembers: -1}}}}}
		assertCommentFallback(t, "oj_bindings", ojBindingsRules, ojBindingsFallback, rc)
	})
	t.Run("sync_activity", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJI: OJIReportWindow{SyncJobsCreated: 1, SyncJobsSucceeded: 2}}}
		assertCommentFallback(t, "sync_activity", syncActivityRules, syncActivityFallback, rc)
	})
	t.Run("export_activity", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Export: ExportReportData{JobsCreated: 0, Rows: 5}}}
		assertCommentFallback(t, "export_activity", exportActivityRules, exportActivityFallback, rc)
	})
	t.Run("ops_actions", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{Ops: OpsReportData{Total: 10}}}
		assertCommentFallback(t, "ops_actions", opsActionsRules, opsActionsFallback, rc)
	})
	t.Run("source_health", func(t *testing.T) {
		rc := &reportContext{facts: reportFacts{OJIState: OJIReportState{SourceHealth: []OJIReportSourceHealth{{Platform: "P", Status: "ok", ConsecutiveEmpty: -1}}}}}
		assertCommentFallback(t, "source_health", sourceHealthRules, sourceHealthFallback, rc)
	})
}
