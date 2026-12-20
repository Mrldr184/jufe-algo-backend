package app

func buildTeamActivity(rc *reportContext) ReportSection {
	cur, prev := rc.facts.Team, rc.facts.PrevTeam
	metrics := []ReportMetric{
		countMetricCurrentOnly("teams_active", "进行中团队", cur.TeamsActive),
		countMetric("teams_created", "本期新建团队", cur.TeamsCreated, prev.TeamsCreated),
		countMetric("members_joined", "本期入队成员", cur.MembersJoined, prev.MembersJoined),
		countMetric("applications_created", "本期入队申请", cur.ApplicationsCreated, prev.ApplicationsCreated),
		countMetric("applications_approved", "本期通过申请", cur.ApplicationsApproved, prev.ApplicationsApproved),
	}
	return metricsSection("team_activity", "团队动态", commentTeamActivity(rc), metrics)
}

func buildTaskOverview(rc *reportContext) ReportSection {
	cur := rc.facts.Tasks
	var total, done int64
	for _, row := range cur.Due {
		if row.TotalMembers > 0 {
			total += row.TotalMembers
			done += row.DoneMembers
		}
	}
	metrics := []ReportMetric{
		countMetricCurrentOnly("tasks_created", "本期新建任务", cur.TasksCreated),
		countMetricCurrentOnly("tasks_due", "本期到期任务", cur.TasksDue),
		countMetricCurrentOnly("tasks_archived", "本期归档任务", cur.TasksArchived),
		countMetricCurrentOnly("manual_checks", "本期人工确认", cur.ManualChecks),
		metricValues("avg_completion_rate", "到期任务平均完成率", UnitPercent, percentOrNil(done, total), nil),
	}
	return metricsSection("task_overview", "任务概览", commentTaskOverview(rc), metrics)
}

func dueStatusLabel(status string) string {
	switch status {
	case "ACTIVE":
		return "进行中"
	case "ARCHIVED":
		return "已归档"
	default:
		return status
	}
}

func buildTasksDue(rc *reportContext) ReportSection {
	comment := commentTasksDue(rc)
	if len(rc.facts.Tasks.Due) == 0 {
		return emptySection("tasks_due", "本期到期任务", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("title", "任务", AlignLeft), tableColumn("status", "状态", AlignLeft),
		tableColumn("due_at", "截止", AlignLeft), tableColumn("total_members", "成员数", AlignRight),
		tableColumn("done_members", "已完成", AlignRight), tableColumn("completion_rate", "完成率", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Tasks.Due))
	for _, t := range rc.facts.Tasks.Due {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(t.Title), cell(dueStatusLabel(t.Status)), cell(fmtDateTime(t.DueAt)),
			cellInt(t.TotalMembers), cellInt(t.DoneMembers), cellPercent(percentOrNil(t.DoneMembers, t.TotalMembers))}})
	}
	return tableSection("tasks_due", "本期到期任务", comment, cols, rows)
}

func buildContentCulture(rc *reportContext) ReportSection {
	cur, prev := rc.facts.Culture, rc.facts.PrevCulture
	metrics := []ReportMetric{
		countMetric("bulletins_created", "本期发布公告", rc.facts.Bulletins, rc.facts.PrevBulletins),
		countMetric("articles_published", "本期发布文章", cur.ArticlesPublished, prev.ArticlesPublished),
		countMetric("articles_created", "本期新建文章", cur.ArticlesCreated, prev.ArticlesCreated),
		countMetric("likes_added", "本期新增点赞", cur.LikesAdded, prev.LikesAdded),
		countMetric("favorites_added", "本期新增收藏", cur.FavoritesAdded, prev.FavoritesAdded),
		countMetric("honors_added", "本期新增荣誉", cur.HonorsCount, prev.HonorsCount),
	}
	return metricsSection("content_culture", "内容与文化概览", commentContentCulture(rc), metrics)
}

func categoryLabel(category string) string {
	switch category {
	case "NEWS":
		return "新闻"
	case "NOTE":
		return "笔记"
	case "GALLERY":
		return "图集"
	case "HONOR":
		return "荣誉"
	case "CLUB":
		return "社团"
	default:
		return category
	}
}

func buildCultureCategories(rc *reportContext) ReportSection {
	cur := rc.facts.Culture
	comment := commentCultureCategories(rc)
	if cur.ArticlesPublished == 0 {
		return emptySection("culture_categories", "本期发布文章分类", SectionKindBars, comment)
	}
	order := []string{"NEWS", "NOTE", "GALLERY", "HONOR", "CLUB"}
	specs := make([]barSpec, 0, len(order))
	for _, key := range order {
		specs = append(specs, barSpec{Key: key, Label: categoryLabel(key), Value: cur.CategoryCounts[key]})
	}
	return barsSection("culture_categories", "本期发布文章分类", comment, specs, cur.ArticlesPublished)
}

func buildCultureTopArticles(rc *reportContext) ReportSection {
	cur := rc.facts.Culture
	comment := commentCultureTopArticles(rc)
	if len(cur.TopArticles) == 0 {
		return emptySection("culture_top_articles", "本期热门文章 Top 5", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("title", "标题", AlignLeft), tableColumn("category", "分类", AlignLeft),
		tableColumn("views", "累计阅读", AlignRight), tableColumn("likes", "累计点赞", AlignRight), tableColumn("favorites", "累计收藏", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(cur.TopArticles))
	for _, a := range cur.TopArticles {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(a.Title), cell(categoryLabel(a.Category)), cellInt(a.Views), cellInt(a.Likes), cellInt(a.Favorites)}})
	}
	return tableSection("culture_top_articles", "本期热门文章 Top 5", comment, cols, rows)
}

func buildHonors(rc *reportContext) ReportSection {
	cur := rc.facts.Culture
	comment := commentHonors(rc)
	if len(cur.Honors) == 0 {
		return emptySection("honors", "本期新增荣誉", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("contest_name", "赛事", AlignLeft), tableColumn("award_level", "奖项", AlignLeft),
		tableColumn("awarded_on", "获奖日期", AlignLeft),
	}
	rows := make([]ReportTableRow, 0, len(cur.Honors))
	for _, h := range cur.Honors {
		var award *string
		if h.AwardLevel != "" {
			award = cell(h.AwardLevel)
		}
		rows = append(rows, ReportTableRow{Cells: []*string{cell(h.ContestName), award, cell(h.AwardedOn)}})
	}
	return tableSection("honors", "本期新增荣誉", comment, cols, rows)
}

func buildOrganization(rc *reportContext) ReportSection {
	d := rc.facts.Org
	metrics := []ReportMetric{
		countMetricCurrentOnly("classes_active", "进行中班级", d.ClassesActive),
		countMetricCurrentOnly("classes_created", "本期新建班级", d.ClassesCreated),
		countMetricCurrentOnly("members_without_class", "班级归属为空的成员", d.MembersWithoutClass),
		countMetricCurrentOnly("roster_students", "名单学生", d.RosterStudents),
		countMetricCurrentOnly("roster_claimed", "名单已认领", d.RosterClaimed),
		countMetricCurrentOnly("roster_unclaimed", "名单未认领", d.RosterUnclaimed),
		countMetricCurrentOnly("roster_imports", "本期导入次数", d.RosterImports),
		countMetricCurrentOnly("roster_import_failures", "本期失败导入", d.RosterImportFailures),
	}
	return metricsSection("organization", "组织与名单概况", commentOrganization(rc), metrics)
}

func buildOJIBindings(rc *reportContext) ReportSection {
	byPlatform := make(map[string]int64, len(rc.facts.OJIState.Bindings))
	for _, b := range rc.facts.OJIState.Bindings {
		byPlatform[b.Platform] = b.BoundMembers
	}
	order := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}
	cols := []ReportTableColumn{
		tableColumn("platform", "平台", AlignLeft), tableColumn("bound_members", "已绑定成员", AlignRight),
		tableColumn("coverage", "绑定覆盖率", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(order))
	for _, platform := range order {
		bound := byPlatform[platform]
		rows = append(rows, ReportTableRow{Cells: []*string{cell(platformLabel(platform)), cellInt(bound), cellPercent(percentOrNil(bound, rc.facts.IAM.EligibleMembers))}})
	}
	return tableSection("oj_bindings", "平台绑定覆盖", commentOJIBindings(rc), cols, rows)
}

func buildSyncActivity(rc *reportContext) ReportSection {
	cur, prev := rc.facts.OJI, rc.facts.PrevOJI
	metrics := []ReportMetric{
		countMetric("sync_jobs_created", "本期同步作业", cur.SyncJobsCreated, prev.SyncJobsCreated),
		countMetric("sync_jobs_succeeded", "同步成功", cur.SyncJobsSucceeded, prev.SyncJobsSucceeded),
		countMetric("sync_jobs_failed", "同步失败", cur.SyncJobsFailed, prev.SyncJobsFailed),
		countMetric("plugin_runs_started", "本期插件同步", cur.PluginRunsStarted, prev.PluginRunsStarted),
		countMetric("plugin_runs_failed", "插件同步失败", cur.PluginRunsFailed, prev.PluginRunsFailed),
		countMetric("bindings_touched", "本期绑定/换绑", cur.BindingsTouched, prev.BindingsTouched),
	}
	return metricsSection("sync_activity", "同步作业", commentSyncActivity(rc), metrics)
}

func buildExportActivity(rc *reportContext) ReportSection {
	cur, prev := rc.facts.Export, rc.facts.PrevExport
	metrics := []ReportMetric{
		countMetric("export_jobs_created", "本期导出作业", cur.JobsCreated, prev.JobsCreated),
		countMetric("export_jobs_succeeded", "导出成功", cur.JobsSucceeded, prev.JobsSucceeded),
		countMetric("export_jobs_failed", "导出失败", cur.JobsFailed, prev.JobsFailed),
		countMetric("export_rows", "导出行数合计", cur.Rows, prev.Rows),
		countMetric("export_bytes", "导出字节合计", cur.Bytes, prev.Bytes),
	}
	return metricsSection("export_activity", "导出作业", commentExportActivity(rc), metrics)
}

func buildOpsActions(rc *reportContext) ReportSection {
	op := rc.facts.Ops
	comment := commentOpsActions(rc)
	if op.Total == 0 {
		return emptySection("ops_actions", "操作日志分布", SectionKindBars, comment)
	}
	specs := make([]barSpec, 0, len(op.Actions)+1)
	var shown int64
	for _, a := range op.Actions {
		specs = append(specs, barSpec{Key: "action:" + a.Action, Label: a.Action, Value: a.Value})
		shown += a.Value
	}
	if other := op.Total - shown; other > 0 {
		specs = append(specs, barSpec{Key: "__other__", Label: "其他", Value: other})
	}
	return barsSection("ops_actions", "操作日志分布", comment, specs, op.Total)
}

func healthStatusLabel(status string) string {
	switch status {
	case "ok":
		return "正常"
	case "stale":
		return "停更"
	case "unknown":
		return "未知"
	default:
		return status
	}
}

func buildSourceHealth(rc *reportContext) ReportSection {
	health := rc.facts.OJIState.SourceHealth
	comment := commentSourceHealth(rc)
	if len(health) == 0 {
		return emptySection("source_health", "上游数据源新鲜度", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("platform", "平台", AlignLeft), tableColumn("status", "状态", AlignLeft),
		tableColumn("last_upstream_at", "最近上游时间", AlignLeft),
		tableColumn("consecutive_empty", "连续空窗", AlignRight), tableColumn("consecutive_failed", "连续失败", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(health))
	for _, h := range health {
		var last *string
		if h.LastUpstreamAt != nil {
			last = cell(fmtDateTime(*h.LastUpstreamAt))
		}
		rows = append(rows, ReportTableRow{Cells: []*string{cell(h.Platform), cell(healthStatusLabel(h.Status)), last,
			cellInt(h.ConsecutiveEmpty), cellInt(h.ConsecutiveFailed)}})
	}
	return tableSection("source_health", "上游数据源新鲜度", comment, cols, rows)
}
