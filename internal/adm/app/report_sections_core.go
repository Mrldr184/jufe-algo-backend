package app

import "time"

func buildOverview(rc *reportContext) ReportSection {
	cur, prev := rc.facts.OJD, rc.facts.PrevOJD
	iam := rc.facts.IAM
	eligible := iam.EligibleMembers
	metrics := []ReportMetric{
		countMetric("submits", "提交次数", cur.Submits, prev.Submits),
		countMetric("ac_submits", "AC 次数", cur.ACSubmits, prev.ACSubmits),
		metricValues("ac_rate", "AC 率", UnitPercent, percentOrNil(cur.ACSubmits, cur.Submits), percentOrNil(prev.ACSubmits, prev.Submits)),
		countMetric("active_members", "活跃成员", cur.ActiveMembers, prev.ActiveMembers),
		metricValues("active_rate", "活跃率", UnitPercent, percentOrNil(cur.ActiveMembers, eligible), percentOrNil(prev.ActiveMembers, eligible)),
		countMetric("new_members", "新增成员", iam.NewMembers, rc.facts.PrevIAM.NewMembers),
		countMetric("solved_pairs", "去重 AC 题次", cur.SolvedPairs, prev.SolvedPairs),
		countMetric("first_ac_pairs", "首次 AC 题次", cur.FirstACPairs, prev.FirstACPairs),
		countMetric("distinct_ac_problems", "全站去重 AC 题目", cur.DistinctACProblems, prev.DistinctACProblems),
		countMetric("ac_members", "有 AC 成员", cur.ACMembers, prev.ACMembers),
		metricValues("avg_submits_per_active", "活跃成员人均提交", UnitDecimal, meanOrNil(cur.Submits, cur.ActiveMembers), meanOrNil(prev.Submits, prev.ActiveMembers)),
		metricValues("avg_active_days_per_active", "活跃成员人均活跃天数", UnitDecimal, meanOrNil(cur.ActiveDaysSum, cur.ActiveMembers), meanOrNil(prev.ActiveDaysSum, prev.ActiveMembers)),
	}
	return metricsSection("overview", "总览", "", metrics)
}

func buildMemberScope(rc *reportContext) ReportSection {
	cur, prev := rc.facts.IAM, rc.facts.PrevIAM
	zeroPrev := prev.EligibleMembers - rc.facts.PrevOJD.ActiveMembers
	metrics := []ReportMetric{
		countMetricCurrentOnly("accounts_total", "账号总数", cur.AccountsTotal),
		countMetricCurrentOnly("eligible_members", "可统计成员", cur.EligibleMembers),
		metricValues("zero_active_members", "零活跃成员", UnitCount, num(float64(cur.EligibleMembers-rc.facts.OJD.ActiveMembers)), num(float64(zeroPrev))),
		countMetricCurrentOnly("excluded_deleted", "已删除账号", cur.ExcludedDeleted),
		countMetricCurrentOnly("excluded_test", "测试账号", cur.ExcludedTest),
		countMetricCurrentOnly("excluded_teacher", "教师账号", cur.ExcludedTeacher),
		countMetricCurrentOnly("excluded_non_active", "非 ACTIVE 账号", cur.ExcludedNonActive),
	}
	return metricsSection("member_scope", "成员范围", "教师/测试/非 ACTIVE/已删账号不参与任何成员指标；排除桶互斥。", metrics)
}

func buildAccountRoles(rc *reportContext) ReportSection {
	cur := rc.facts.IAM
	specs := []barSpec{
		{Key: "STUDENT", Label: "学生", Value: cur.RoleStudent},
		{Key: "ASSISTANT", Label: "助教", Value: cur.RoleAssistant},
		{Key: "ADMIN", Label: "管理员", Value: cur.RoleAdmin},
		{Key: "TEACHER", Label: "教师", Value: cur.RoleTeacher},
	}
	total := cur.RoleStudent + cur.RoleAssistant + cur.RoleAdmin + cur.RoleTeacher
	if total == 0 {
		return emptySection("account_roles", "账号角色分布", SectionKindBars, "暂无未删除账号")
	}
	bars := makeBars(specs, total)
	return ReportSection{Key: "account_roles", Title: "账号角色分布", Kind: SectionKindBars, Status: SectionOK, Note: notePtr("已删除账号不计入角色分布。"), Bars: &bars}
}

func buildDailyActivity(rc *reportContext) ReportSection {
	if rc.facts.OJD.Submits == 0 {
		return emptySection("daily_activity", "每日活跃趋势", SectionKindSeries, "本期没有提交记录")
	}
	points := fillDailySeries(rc.window, rc.facts.OJD.Daily)
	return ReportSection{Key: "daily_activity", Title: "每日活跃趋势", Kind: SectionKindSeries, Status: SectionOK,
		Note: notePtr("按 Asia/Shanghai 自然日；最后一天是截至数据截止时刻的不完整日。力扣无提交流水，不参与。"), Series: &points}
}

func fillDailySeries(window PeriodWindow, rows []OJDReportDay) []ReportSeriesPoint {
	byDate := make(map[string]OJDReportDay, len(rows))
	for _, row := range rows {
		byDate[row.Date] = row
	}
	start := window.Start.In(shanghai)
	last := window.WindowEnd.Add(-time.Nanosecond).In(shanghai)
	points := make([]ReportSeriesPoint, 0, 31)
	for d := start; !d.After(last); d = d.AddDate(0, 0, 1) {
		date := d.Format("2006-01-02")
		row := byDate[date]
		points = append(points, ReportSeriesPoint{Date: date, Submits: row.Submits, ACSubmits: row.ACSubmits, ActiveUsers: row.ActiveUsers, SolvedPairs: row.SolvedPairs})
	}
	return points
}

type activeDayBucket struct {
	Key, Label string
	Min, Max   int
}

var activeDayBuckets = map[PeriodKind][]activeDayBucket{
	PeriodWeek: {
		{"0", "0 天", 0, 0}, {"1", "1 天", 1, 1}, {"2-3", "2–3 天", 2, 3},
		{"4-6", "4–6 天", 4, 6}, {"7", "7 天", 7, 7},
	},
	PeriodMonth: {
		{"0", "0 天", 0, 0}, {"1-3", "1–3 天", 1, 3}, {"4-7", "4–7 天", 4, 7},
		{"8-14", "8–14 天", 8, 14}, {"15-21", "15–21 天", 15, 21}, {"22-31", "22–31 天", 22, 31},
	},
}

func buildActiveDayDistribution(rc *reportContext) ReportSection {
	configs := activeDayBuckets[rc.window.Kind]
	specs := make([]barSpec, 0, len(configs))
	for _, cfg := range configs {
		var value int64
		for days := cfg.Min; days <= cfg.Max; days++ {
			value += rc.facts.OJD.DayCounts[days]
		}
		specs = append(specs, barSpec{Key: cfg.Key, Label: cfg.Label, Value: value})
	}
	return barsSection("active_day_distribution", "活跃天数分布", "活跃天数 = 窗口内有提交的上海自然日数；0 天即零活跃成员。", specs, rc.facts.IAM.EligibleMembers)
}

func buildSubmitHourDistribution(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	specs := []barSpec{
		{Key: "00-05", Label: "00–05 时", Value: cur.HourBuckets[0]},
		{Key: "06-11", Label: "06–11 时", Value: cur.HourBuckets[1]},
		{Key: "12-17", Label: "12–17 时", Value: cur.HourBuckets[2]},
		{Key: "18-23", Label: "18–23 时", Value: cur.HourBuckets[3]},
	}
	return barsSection("submit_hour_distribution", "提交时段分布", "按提交时间的上海小时分段，含所有判定结果。", specs, cur.Submits)
}

func buildSubmitWeekdayDistribution(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	labels := []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}
	specs := make([]barSpec, 0, 7)
	for i, label := range labels {
		specs = append(specs, barSpec{Key: string(rune('1' + i)), Label: label, Value: cur.Weekdays[i]})
	}
	return barsSection("submit_weekday_distribution", "提交星期分布", "按月报窗口内提交的上海星期分布。", specs, cur.Submits)
}
