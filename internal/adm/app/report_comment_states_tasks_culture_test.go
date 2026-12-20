package app

import "testing"

func TestCommentStatesTasksAndCultureSections(t *testing.T) {
	t.Run("team_activity", func(t *testing.T) {
		teamAct := func(active, created, joined, appsCreated, appsApproved int64) *reportContext {
			return &reportContext{facts: reportFacts{
				Team: TeamActivityData{TeamsActive: active, TeamsCreated: created, MembersJoined: joined,
					ApplicationsCreated: appsCreated, ApplicationsApproved: appsApproved},
				Teams: make([]OJDReportTeam, int(active)),
			}}
		}
		assertCommentFixtures(t, "team_activity", teamActivityRules, teamActivityFallback, []commentFixture[teamActivityState]{
			{teamActivityNoTeamsQuiet, teamAct(0, 0, 0, 0, 0)},
			{teamActivityActiveTeamsQuiet, teamAct(5, 0, 0, 0, 0)},
			{teamActivityNewTeamsJoined, teamAct(5, 2, 8, 0, 0)},
			{teamActivityNewTeamsQuiet, teamAct(5, 1, 0, 0, 0)},
			{teamActivityJoinOnly, teamAct(5, 0, 4, 0, 0)},
			{teamActivityApplicationsCreated, teamAct(5, 0, 0, 3, 0)},
			{teamActivityApprovedOnly, teamAct(5, 0, 0, 0, 2)},
		})
	})

	t.Run("task_overview", func(t *testing.T) {
		taskOv := func(created, due, archived, manual int64, rows ...TaskDueReportRow) *reportContext {
			return &reportContext{facts: reportFacts{Tasks: TaskReportData{
				TasksCreated: created, TasksDue: due, TasksArchived: archived, ManualChecks: manual, Due: rows,
			}}}
		}
		assertCommentFixtures(t, "task_overview", taskOverviewRules, taskOverviewFallback, []commentFixture[taskOverviewState]{
			{taskOverviewAllQuiet, taskOv(0, 0, 0, 0)},
			{taskOverviewNoDue, taskOv(2, 0, 1, 1)},
			{taskOverviewNoDueMembers, taskOv(0, 2, 0, 0, TaskDueReportRow{TotalMembers: 0}, TaskDueReportRow{TotalMembers: 0})},
			{taskOverviewAllDone, taskOv(0, 1, 0, 0, TaskDueReportRow{TotalMembers: 5, DoneMembers: 5})},
			{taskOverviewNoneDone, taskOv(0, 2, 0, 0, TaskDueReportRow{TotalMembers: 5}, TaskDueReportRow{TotalMembers: 3})},
			{taskOverviewInProgress, taskOv(0, 2, 0, 0, TaskDueReportRow{TotalMembers: 10, DoneMembers: 8}, TaskDueReportRow{TotalMembers: 5, DoneMembers: 2})},
		})
	})

	t.Run("tasks_due", func(t *testing.T) {
		dueCtx := func(rows ...TaskDueReportRow) *reportContext {
			return &reportContext{facts: reportFacts{Tasks: TaskReportData{Due: rows}}}
		}
		assertCommentFixtures(t, "tasks_due", tasksDueRules, tasksDueFallback, []commentFixture[tasksDueState]{
			{tasksDueEmpty, dueCtx()},
			{tasksDueAllZeroMembers, dueCtx(TaskDueReportRow{}, TaskDueReportRow{})},
			{tasksDueAllDone, dueCtx(TaskDueReportRow{TotalMembers: 5, DoneMembers: 5}, TaskDueReportRow{TotalMembers: 3, DoneMembers: 3})},
			{tasksDueNoneDone, dueCtx(TaskDueReportRow{TotalMembers: 5}, TaskDueReportRow{TotalMembers: 3})},
			{tasksDuePartial, dueCtx(TaskDueReportRow{TotalMembers: 5, DoneMembers: 5}, TaskDueReportRow{TotalMembers: 4, DoneMembers: 1}, TaskDueReportRow{TotalMembers: 2}, TaskDueReportRow{})},
		})
	})

	t.Run("content_culture", func(t *testing.T) {
		culture := func(published, created, likes, favorites, honors int64) CultureReportData {
			return CultureReportData{ArticlesPublished: published, ArticlesCreated: created, LikesAdded: likes, FavoritesAdded: favorites, HonorsCount: honors}
		}
		zero := culture(0, 0, 0, 0, 0)
		content := func(cur, prev CultureReportData, bulletins, prevBulletins int64) *reportContext {
			return &reportContext{facts: reportFacts{Culture: cur, PrevCulture: prev, Bulletins: bulletins, PrevBulletins: prevBulletins}}
		}
		assertCommentFixtures(t, "content_culture", contentCultureRules, contentCultureFallback, []commentFixture[contentCultureState]{
			{contentCultureAllQuietBoth, content(zero, zero, 0, 0)},
			{contentCultureAllQuietPrevActive, content(zero, culture(5, 0, 4, 3, 0), 0, 0)},
			{contentCulturePublishedAndBulletin, content(culture(4, 0, 0, 0, 0), zero, 2, 0)},
			{contentCulturePublishedOnly, content(culture(3, 0, 0, 0, 0), zero, 0, 0)},
			{contentCultureBulletinOnly, content(zero, zero, 2, 0)},
			{contentCultureInteractionOnly, content(culture(0, 0, 7, 4, 0), zero, 0, 0)},
			{contentCultureHonorsOnly, content(culture(0, 0, 0, 0, 2), zero, 0, 0)},
			{contentCultureDraftsOnly, content(culture(0, 5, 0, 0, 0), zero, 0, 0)},
		})
	})

	t.Run("culture_categories", func(t *testing.T) {
		cat := func(published int64, counts map[string]int64) *reportContext {
			return &reportContext{facts: reportFacts{Culture: CultureReportData{ArticlesPublished: published, CategoryCounts: counts}}}
		}
		assertCommentFixtures(t, "culture_categories", cultureCategoriesRules, cultureCategoriesFallback, []commentFixture[cultureCategoriesState]{
			{cultureCategoriesEmpty, cat(0, nil)},
			{cultureCategoriesLowVolume, cat(2, map[string]int64{"NEWS": 2})},
			{cultureCategoriesTopTie, cat(5, map[string]int64{"NEWS": 2, "NOTE": 2, "CLUB": 1})},
			{cultureCategoriesNewsLeads, cat(10, map[string]int64{"NEWS": 6, "NOTE": 3, "GALLERY": 1})},
			{cultureCategoriesNoteLeads, cat(10, map[string]int64{"NOTE": 5, "NEWS": 3, "GALLERY": 2})},
			{cultureCategoriesGalleryLeads, cat(10, map[string]int64{"GALLERY": 7, "NOTE": 2, "NEWS": 1})},
			{cultureCategoriesHonorLeads, cat(10, map[string]int64{"HONOR": 4, "NEWS": 3, "NOTE": 3})},
			{cultureCategoriesClubLeads, cat(10, map[string]int64{"CLUB": 6, "HONOR": 2, "NEWS": 2})},
		})
	})

	t.Run("culture_top_articles", func(t *testing.T) {
		article := func(views int64) CultureArticleReport {
			return CultureArticleReport{Title: "x", Views: views}
		}
		topCtx := func(rows ...CultureArticleReport) *reportContext {
			return &reportContext{facts: reportFacts{Culture: CultureReportData{TopArticles: rows}}}
		}
		assertCommentFixtures(t, "culture_top_articles", cultureTopArticlesRules, cultureTopArticlesFallback, []commentFixture[cultureTopArticlesState]{
			{cultureTopArticlesEmpty, topCtx()},
			{cultureTopArticlesNoViews, topCtx(article(0), article(0))},
			{cultureTopArticlesSingleArticle, topCtx(article(18))},
			{cultureTopArticlesTopTie, topCtx(article(12), article(12), article(5))},
			{cultureTopArticlesSoleRead, topCtx(article(9), article(0), article(0))},
			{cultureTopArticlesDominant, topCtx(article(80), article(20), article(5))},
			{cultureTopArticlesLead, topCtx(article(42), article(35), article(10))},
		})
	})

	t.Run("honors", func(t *testing.T) {
		honor := func(contest string) CultureHonorReport { return CultureHonorReport{ContestName: contest} }
		honorsCtx := func(rows ...CultureHonorReport) *reportContext {
			return &reportContext{facts: reportFacts{Culture: CultureReportData{Honors: rows}}}
		}
		assertCommentFixtures(t, "honors", honorsRules, honorsFallback, []commentFixture[honorsState]{
			{honorsEmpty, honorsCtx()},
			{honorsSingleHonor, honorsCtx(honor("蓝桥杯"))},
			{honorsSingleContestMulti, honorsCtx(honor("蓝桥杯"), honor("蓝桥杯"), honor("蓝桥杯"))},
			{honorsMultiContest, honorsCtx(honor("A"), honor("A"), honor("B"))},
		})
	})
}
