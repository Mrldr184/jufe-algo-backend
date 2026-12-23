package app

import "testing"

// TestCommentRuleTablesMatchFrozenStateOrder locks the typed state order, template budget,
// placeholder vocabulary and per-section fallback of all 34 comment tables.
func TestCommentRuleTablesMatchFrozenStateOrder(t *testing.T) {
	tplSeen := map[string]string{}
	fallbackSeen := map[string]string{}
	cases := []struct {
		key string
		run func(*testing.T)
	}{
		{"overview", func(t *testing.T) {
			assertCommentTable(t, "overview", overviewStates, overviewRules, overviewFallback, tplSeen, fallbackSeen)
		}},
		{"member_scope", func(t *testing.T) {
			assertCommentTable(t, "member_scope", memberScopeStates, memberScopeRules, memberScopeFallback, tplSeen, fallbackSeen)
		}},
		{"account_roles", func(t *testing.T) {
			assertCommentTable(t, "account_roles", accountRolesStates, accountRolesRules, accountRolesFallback, tplSeen, fallbackSeen)
		}},
		{"daily_activity", func(t *testing.T) {
			assertCommentTable(t, "daily_activity", dailyActivityStates, dailyActivityRules, dailyActivityFallback, tplSeen, fallbackSeen)
		}},
		{"active_day_distribution", func(t *testing.T) {
			assertCommentTable(t, "active_day_distribution", activeDayStates, activeDayRules, activeDayFallback, tplSeen, fallbackSeen)
		}},
		{"submit_hour_distribution", func(t *testing.T) {
			assertCommentTable(t, "submit_hour_distribution", submitHourStates, submitHourRules, submitHourFallback, tplSeen, fallbackSeen)
		}},
		{"submit_weekday_distribution", func(t *testing.T) {
			assertCommentTable(t, "submit_weekday_distribution", submitWeekdayStates, submitWeekdayRules, submitWeekdayFallback, tplSeen, fallbackSeen)
		}},
		{"verdict_distribution", func(t *testing.T) {
			assertCommentTable(t, "verdict_distribution", verdictStates, verdictRules, verdictFallback, tplSeen, fallbackSeen)
		}},
		{"language_distribution", func(t *testing.T) {
			assertCommentTable(t, "language_distribution", languageStates, languageRules, languageFallback, tplSeen, fallbackSeen)
		}},
		{"platform_activity", func(t *testing.T) {
			assertCommentTable(t, "platform_activity", platformActivityStates, platformActivityRules, platformActivityFallback, tplSeen, fallbackSeen)
		}},
		{"leetcode_snapshots", func(t *testing.T) {
			assertCommentTable(t, "leetcode_snapshots", leetcodeStates, leetcodeRules, leetcodeFallback, tplSeen, fallbackSeen)
		}},
		{"hot_problems", func(t *testing.T) {
			assertCommentTable(t, "hot_problems", hotProblemsStates, hotProblemsRules, hotProblemsFallback, tplSeen, fallbackSeen)
		}},
		{"members", func(t *testing.T) {
			assertCommentTable(t, "members", membersStates, membersRules, membersFallback, tplSeen, fallbackSeen)
		}},
		{"ranking_movement", func(t *testing.T) {
			assertCommentTable(t, "ranking_movement", rankingMovementStates, rankingMovementRules, rankingMovementFallback, tplSeen, fallbackSeen)
		}},
		{"inactive_members", func(t *testing.T) {
			assertCommentTable(t, "inactive_members", inactiveMembersStates, inactiveMembersRules, inactiveMembersFallback, tplSeen, fallbackSeen)
		}},
		{"admin_classes", func(t *testing.T) {
			assertCommentTable(t, "admin_classes", classStandingStates, adminClassesRules, adminClassesFallback, tplSeen, fallbackSeen)
		}},
		{"elective_classes", func(t *testing.T) {
			assertCommentTable(t, "elective_classes", classStandingStates, electiveClassesRules, electiveClassesFallback, tplSeen, fallbackSeen)
		}},
		{"teams", func(t *testing.T) {
			assertCommentTable(t, "teams", teamsStates, teamsRules, teamsFallback, tplSeen, fallbackSeen)
		}},
		{"contests", func(t *testing.T) {
			assertCommentTable(t, "contests", contestsStates, contestsRules, contestsFallback, tplSeen, fallbackSeen)
		}},
		{"team_activity", func(t *testing.T) {
			assertCommentTable(t, "team_activity", teamActivityStates, teamActivityRules, teamActivityFallback, tplSeen, fallbackSeen)
		}},
		{"task_overview", func(t *testing.T) {
			assertCommentTable(t, "task_overview", taskOverviewStates, taskOverviewRules, taskOverviewFallback, tplSeen, fallbackSeen)
		}},
		{"tasks_due", func(t *testing.T) {
			assertCommentTable(t, "tasks_due", tasksDueStates, tasksDueRules, tasksDueFallback, tplSeen, fallbackSeen)
		}},
		{"achievements", func(t *testing.T) {
			assertCommentTable(t, "achievements", achievementsStates, achievementsRules, achievementsFallback, tplSeen, fallbackSeen)
		}},
		{"achievement_badges", func(t *testing.T) {
			assertCommentTable(t, "achievement_badges", achievementBadgesStates, achievementBadgesRules, achievementBadgesFallback, tplSeen, fallbackSeen)
		}},
		{"content_culture", func(t *testing.T) {
			assertCommentTable(t, "content_culture", contentCultureStates, contentCultureRules, contentCultureFallback, tplSeen, fallbackSeen)
		}},
		{"culture_categories", func(t *testing.T) {
			assertCommentTable(t, "culture_categories", cultureCategoriesStates, cultureCategoriesRules, cultureCategoriesFallback, tplSeen, fallbackSeen)
		}},
		{"culture_top_articles", func(t *testing.T) {
			assertCommentTable(t, "culture_top_articles", cultureTopArticlesStates, cultureTopArticlesRules, cultureTopArticlesFallback, tplSeen, fallbackSeen)
		}},
		{"honors", func(t *testing.T) {
			assertCommentTable(t, "honors", honorsStates, honorsRules, honorsFallback, tplSeen, fallbackSeen)
		}},
		{"organization", func(t *testing.T) {
			assertCommentTable(t, "organization", organizationStates, organizationRules, organizationFallback, tplSeen, fallbackSeen)
		}},
		{"oj_bindings", func(t *testing.T) {
			assertCommentTable(t, "oj_bindings", ojBindingsStates, ojBindingsRules, ojBindingsFallback, tplSeen, fallbackSeen)
		}},
		{"sync_activity", func(t *testing.T) {
			assertCommentTable(t, "sync_activity", syncActivityStates, syncActivityRules, syncActivityFallback, tplSeen, fallbackSeen)
		}},
		{"export_activity", func(t *testing.T) {
			assertCommentTable(t, "export_activity", exportActivityStates, exportActivityRules, exportActivityFallback, tplSeen, fallbackSeen)
		}},
		{"ops_actions", func(t *testing.T) {
			assertCommentTable(t, "ops_actions", opsActionsStates, opsActionsRules, opsActionsFallback, tplSeen, fallbackSeen)
		}},
		{"source_health", func(t *testing.T) {
			assertCommentTable(t, "source_health", sourceHealthStates, sourceHealthRules, sourceHealthFallback, tplSeen, fallbackSeen)
		}},
	}
	for _, c := range cases {
		t.Run(c.key, c.run)
	}
	if len(tplSeen) != 223 {
		t.Fatalf("templates=%d, want 223", len(tplSeen))
	}
	if len(fallbackSeen) != 34 {
		t.Fatalf("fallbacks=%d, want 34", len(fallbackSeen))
	}
	if len(commentAllowedVars) != 74 {
		t.Fatalf("vocabulary=%d, want 74", len(commentAllowedVars))
	}
}
