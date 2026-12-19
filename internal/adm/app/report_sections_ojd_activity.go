package app

import (
	"sort"

	ojdataapp "jufe-algo/internal/ojdata/app"
)

func buildVerdictDistribution(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	if cur.Submits == 0 {
		return emptySection("verdict_distribution", "提交结果分布", SectionKindBars, "本期没有提交记录")
	}
	specs := []barSpec{
		{Key: "AC", Label: "AC", Value: cur.Verdicts["AC"]},
		{Key: "WRONG_ANSWER", Label: "答案错误 (WA)", Value: cur.Verdicts["WRONG_ANSWER"]},
		{Key: "TIME_LIMIT_EXCEEDED", Label: "超时 (TLE)", Value: cur.Verdicts["TIME_LIMIT_EXCEEDED"]},
		{Key: "MEMORY_LIMIT_EXCEEDED", Label: "内存超限 (MLE)", Value: cur.Verdicts["MEMORY_LIMIT_EXCEEDED"]},
		{Key: "RUNTIME_ERROR", Label: "运行错误 (RE)", Value: cur.Verdicts["RUNTIME_ERROR"]},
		{Key: "COMPILE_ERROR", Label: "编译错误 (CE)", Value: cur.Verdicts["COMPILE_ERROR"]},
		{Key: "OUTPUT_LIMIT_EXCEEDED", Label: "输出超限 (OLE)", Value: cur.Verdicts["OUTPUT_LIMIT_EXCEEDED"]},
		{Key: "PRESENTATION_ERROR", Label: "格式错误 (PE)", Value: cur.Verdicts["PRESENTATION_ERROR"]},
		{Key: "UNKNOWN", Label: "未判定 (UNKNOWN)", Value: cur.Verdicts["UNKNOWN"]},
	}
	return barsSection("verdict_distribution", "提交结果分布", "", specs, cur.Submits)
}

func buildLanguageDistribution(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	if cur.Submits == 0 {
		return emptySection("language_distribution", "编程语言分布", SectionKindBars, "本期没有提交记录")
	}
	langs := append([]OJDReportLanguage(nil), cur.Languages...)
	sort.SliceStable(langs, func(i, j int) bool {
		if langs[i].Value != langs[j].Value {
			return langs[i].Value > langs[j].Value
		}
		_, li := languageLabel(langs[i].Label)
		_, lj := languageLabel(langs[j].Label)
		return li < lj
	})
	limit := 8
	if len(langs) < limit {
		limit = len(langs)
	}
	specs := make([]barSpec, 0, limit+1)
	for _, lang := range langs[:limit] {
		key, label := languageLabel(lang.Label)
		specs = append(specs, barSpec{Key: key, Label: label, Value: lang.Value})
	}
	if len(langs) > limit {
		var other int64
		for _, lang := range langs[limit:] {
			other += lang.Value
		}
		if other > 0 {
			specs = append(specs, barSpec{Key: "__other__", Label: "其他", Value: other})
		}
	}
	return barsSection("language_distribution", "编程语言分布", "语言取平台原始标签，跨平台写法不统一，未做归一。", specs, cur.Submits)
}

func languageLabel(raw string) (key, label string) {
	if raw == "__none__" {
		return "__none__", "未标注"
	}
	return raw, raw
}

var platformOrder = []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ"}

func platformLabel(platform string) string {
	switch platform {
	case "CODEFORCES":
		return "Codeforces"
	case "ATCODER":
		return "AtCoder"
	case "NOWCODER":
		return "牛客"
	case "LUOGU":
		return "洛谷"
	case "QOJ":
		return "QOJ"
	case "LEETCODE":
		return "力扣"
	default:
		return platform
	}
}

func platformRow(platform string) OJDReportPlatform { return OJDReportPlatform{Platform: platform} }

func buildPlatformActivity(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	if cur.Submits == 0 {
		return emptySection("platform_activity", "分平台表现", SectionKindTable, "本期没有提交记录")
	}
	byPlatform := make(map[string]OJDReportPlatform, len(cur.Platforms))
	for _, p := range cur.Platforms {
		byPlatform[p.Platform] = p
	}
	cols := []ReportTableColumn{
		tableColumn("platform", "平台", AlignLeft), tableColumn("active_users", "活跃成员", AlignRight),
		tableColumn("submits", "提交次数", AlignRight), tableColumn("ac_submits", "AC 次数", AlignRight),
		tableColumn("ac_rate", "AC 率", AlignRight), tableColumn("solved_pairs", "去重 AC 题次", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(platformOrder))
	for _, platform := range platformOrder {
		p, ok := byPlatform[platform]
		if !ok {
			p = platformRow(platform)
		}
		rows = append(rows, ReportTableRow{Cells: []*string{cell(platformLabel(platform)), cellInt(p.ActiveUsers), cellInt(p.Submits), cellInt(p.ACSubmits), cellPercent(percentOrNil(p.ACSubmits, p.Submits)), cellInt(p.SolvedPairs)}})
	}
	return tableSection("platform_activity", "分平台表现", "力扣无提交流水（仅生涯汇总），不在本表与所有时间窗指标内；不以 0 代替。", cols, rows)
}

func int64PtrAsFloat(p *int64) *float64 {
	if p == nil {
		return nil
	}
	return num(float64(*p))
}

func buildLeetcodeSnapshots(rc *reportContext) ReportSection {
	lc := rc.facts.OJD.Leetcode
	metrics := []ReportMetric{
		countMetricCurrentOnly("lc_snapshot_users", "有力扣快照成员", lc.SnapshotUsers),
		metricValues("lc_snapshot_coverage", "力扣快照覆盖率", UnitPercent, percentOrNil(lc.SnapshotUsers, rc.facts.IAM.EligibleMembers), nil),
		countMetricCurrentOnly("lc_solved_total", "力扣已解决合计（观测）", lc.SolvedTotal),
		countMetricCurrentOnly("lc_baseline_users", "有期初基线成员", lc.BaselineUsers),
		metricValues("lc_solved_increase", "力扣已解决增量（观测）", UnitCount, int64PtrAsFloat(lc.SolvedIncrease), nil),
		countMetricCurrentOnly("lc_increased_users", "力扣有增长成员", lc.IncreasedUsers),
	}
	return metricsSection("leetcode_snapshots", "力扣快照观测", "力扣只有生涯汇总、没有逐题流水：时间窗指标不含力扣。本块按 platform_snapshots 的观测值聚合；增量只覆盖期初前已有快照的成员，观测时点由同步触发，不代表实际解题日期；无基线不计算（null）。", metrics)
}

func buildHotProblems(rc *reportContext) ReportSection {
	cur := rc.facts.OJD
	if len(cur.HotProblems) == 0 {
		return emptySection("hot_problems", "热门题目 Top 10", SectionKindTable, "本期没有提交记录")
	}
	cols := []ReportTableColumn{
		tableColumn("platform", "平台", AlignLeft), tableColumn("problem", "题目", AlignLeft),
		tableColumn("submitters", "尝试人数", AlignRight), tableColumn("ac_members", "AC 人数", AlignRight),
		tableColumn("submits", "提交次数", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(cur.HotProblems))
	for _, p := range cur.HotProblems {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(p.Platform), cell(p.ProblemName), cellInt(p.Submitters), cellInt(p.ACMembers), cellInt(p.Submits)}})
	}
	return tableSection("hot_problems", "热门题目 Top 10", "按本题期内 AC 人数排序；题名取期内非空 problem_name，否则回落 problem_key；只给聚合，不列做题成员。", cols, rows)
}

func buildAchievements(rc *reportContext) ReportSection {
	cur, prev := rc.facts.Achievements, rc.facts.PrevAch
	metrics := []ReportMetric{
		countMetric("unlocks", "本期新解锁徽章", cur.Unlocks, prev.Unlocks),
		countMetric("unlocked_members", "本期获得成就成员", cur.UnlockedMembers, prev.UnlockedMembers),
	}
	return metricsSection("achievements", "成就概览", "解锁行为只增不改；同一徽章保留首次解锁时间，本期新解锁按 unlocked_at。", metrics)
}

type badgeCount struct {
	key, label string
	value      int64
}

func buildAchievementBadges(rc *reportContext) ReportSection {
	cur := rc.facts.Achievements
	if cur.Unlocks == 0 {
		return emptySection("achievement_badges", "本期新解锁徽章", SectionKindBars, "本期没有新解锁徽章")
	}
	public := make(map[string]string)
	for _, badge := range ojdataapp.PeriodReportBadgeCatalog() {
		if !badge.Hidden {
			public[badge.Key] = badge.Name
		}
	}
	items := make([]badgeCount, 0, len(public))
	for key, n := range cur.Counts {
		if name, ok := public[key]; ok && n > 0 {
			items = append(items, badgeCount{key: key, label: name, value: n})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].value != items[j].value {
			return items[i].value > items[j].value
		}
		return items[i].key < items[j].key
	})
	if len(items) > 8 {
		items = items[:8]
	}
	var shown int64
	specs := make([]barSpec, 0, len(items)+1)
	for _, item := range items {
		specs = append(specs, barSpec{Key: item.key, Label: item.label, Value: item.value})
		shown += item.value
	}
	if other := cur.Unlocks - shown; other > 0 {
		specs = append(specs, barSpec{Key: "__other__", Label: "其他（含未公开成就）", Value: other})
	}
	return barsSection("achievement_badges", "本期新解锁徽章", "仅公开徽章显示名称；未公开成就合并计入「其他」。", specs, cur.Unlocks)
}
