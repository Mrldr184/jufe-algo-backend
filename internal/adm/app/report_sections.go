package app

import "time"

// reportContext is the read-only input shared by every section builder.
type reportContext struct {
	window PeriodWindow
	facts  reportFacts
}

type reportKindMask uint8

const (
	weekMask reportKindMask = 1 << iota
	monthMask
)

func kindMask(kind PeriodKind) reportKindMask {
	if kind == PeriodMonth {
		return monthMask
	}
	return weekMask
}

type sectionSpec struct {
	key   string
	title string
	kinds reportKindMask
	build func(*reportContext) ReportSection
}

// periodSections is the single ordered extension point: 34 declarative blocks.
// Only submit_weekday_distribution is MONTH-only; all other kinds use the same
// builder over a different resolved window.
var periodSections = []sectionSpec{
	{"overview", "总览", weekMask | monthMask, buildOverview},
	{"member_scope", "成员范围", weekMask | monthMask, buildMemberScope},
	{"account_roles", "账号角色分布", weekMask | monthMask, buildAccountRoles},
	{"daily_activity", "每日活跃趋势", weekMask | monthMask, buildDailyActivity},
	{"active_day_distribution", "活跃天数分布", weekMask | monthMask, buildActiveDayDistribution},
	{"submit_hour_distribution", "提交时段分布", weekMask | monthMask, buildSubmitHourDistribution},
	{"submit_weekday_distribution", "提交星期分布", monthMask, buildSubmitWeekdayDistribution},
	{"verdict_distribution", "提交结果分布", weekMask | monthMask, buildVerdictDistribution},
	{"language_distribution", "编程语言分布", weekMask | monthMask, buildLanguageDistribution},
	{"platform_activity", "分平台表现", weekMask | monthMask, buildPlatformActivity},
	{"leetcode_snapshots", "力扣快照观测", weekMask | monthMask, buildLeetcodeSnapshots},
	{"hot_problems", "热门题目 Top 10", weekMask | monthMask, buildHotProblems},
	{"members", "成员一览", weekMask | monthMask, buildMembers},
	{"ranking_movement", "名次变化 Top 10", weekMask | monthMask, buildRankingMovement},
	{"inactive_members", "零活跃成员", weekMask | monthMask, buildInactiveMembers},
	{"admin_classes", "行政班表现", weekMask | monthMask, buildAdminClasses},
	{"elective_classes", "选课班表现", weekMask | monthMask, buildElectiveClasses},
	{"teams", "团队表现", weekMask | monthMask, buildTeams},
	{"team_activity", "团队动态", weekMask | monthMask, buildTeamActivity},
	{"task_overview", "任务概览", weekMask | monthMask, buildTaskOverview},
	{"tasks_due", "本期到期任务", weekMask | monthMask, buildTasksDue},
	{"contests", "本期比赛", weekMask | monthMask, buildContests},
	{"achievements", "成就概览", weekMask | monthMask, buildAchievements},
	{"achievement_badges", "本期新解锁徽章", weekMask | monthMask, buildAchievementBadges},
	{"content_culture", "内容与文化概览", weekMask | monthMask, buildContentCulture},
	{"culture_categories", "本期发布文章分类", weekMask | monthMask, buildCultureCategories},
	{"culture_top_articles", "本期热门文章 Top 5", weekMask | monthMask, buildCultureTopArticles},
	{"honors", "本期新增荣誉", weekMask | monthMask, buildHonors},
	{"organization", "组织与名单概况", weekMask | monthMask, buildOrganization},
	{"oj_bindings", "平台绑定覆盖", weekMask | monthMask, buildOJIBindings},
	{"sync_activity", "同步作业", weekMask | monthMask, buildSyncActivity},
	{"export_activity", "导出作业", weekMask | monthMask, buildExportActivity},
	{"ops_actions", "操作日志分布", weekMask | monthMask, buildOpsActions},
	{"source_health", "上游数据源新鲜度", weekMask | monthMask, buildSourceHealth},
}

// buildPeriodReport is pure: all numbers were read once inside the transaction.
func buildPeriodReport(window PeriodWindow, generatedAt time.Time, facts reportFacts) PeriodReport {
	rc := &reportContext{window: window, facts: facts}
	out := PeriodReport{
		Period: string(window.Kind), AnchorDate: window.AnchorDate,
		StartsAt: window.Start, EndsAt: window.End, WindowEnd: window.WindowEnd,
		IsComplete: window.IsComplete, GeneratedAt: generatedAt.UTC(),
		Comparison: window.Comparison,
		Scope: PeriodReportScope{EligibleMembers: facts.IAM.EligibleMembers, ActiveMembers: facts.OJD.ActiveMembers,
			ExcludedPlatforms: []string{"LEETCODE"}},
		Notes:    []string{},
		Sections: make([]ReportSection, 0, len(periodSections)),
	}
	mask := kindMask(window.Kind)
	for _, spec := range periodSections {
		if spec.kinds&mask == 0 {
			continue
		}
		sec := spec.build(rc)
		sec.Key, sec.Title = spec.key, spec.title
		if sec.Comment == "" {
			sec.Comment = commentFallback
		}
		out.Sections = append(out.Sections, sec)
	}
	return out
}
