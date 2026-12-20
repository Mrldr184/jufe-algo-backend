package app

// ── 6. submit_hour_distribution · 提交时段分布 ──────────────────────

type submitHourState string

const (
	submitHourEmpty     submitHourState = "EMPTY"
	submitHourTopTie    submitHourState = "TOP_TIE"
	submitHourNight     submitHourState = "NIGHT_TOP"
	submitHourMorning   submitHourState = "MORNING_TOP"
	submitHourAfternoon submitHourState = "AFTERNOON_TOP"
	submitHourEvening   submitHourState = "EVENING_TOP"
)

var submitHourStates = []submitHourState{submitHourEmpty, submitHourTopTie, submitHourNight, submitHourMorning, submitHourAfternoon, submitHourEvening}

const submitHourFallback = "提交时段分布出现暂未覆盖的数据组合，先以栏内数字为准。"

type submitHourView struct {
	ok       bool
	submits  int64
	top      int64
	topCount int
	topIdx   int
}

func submitHourViewFor(rc *reportContext) submitHourView {
	cur := rc.facts.OJD
	values := []int64{cur.HourBuckets[0], cur.HourBuckets[1], cur.HourBuckets[2], cur.HourBuckets[3]}
	top, topCount, _ := topStats(values)
	return submitHourView{
		ok:      cur.Submits >= 0 && allNonNegative(values) && sumInts(values) == cur.Submits,
		submits: cur.Submits, top: top, topCount: topCount, topIdx: topIndex(values),
	}
}

var submitHourRules = []commentRule[submitHourState]{
	{state: submitHourEmpty, when: func(rc *reportContext) bool { v := submitHourViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本期还没有提交，提交时段分布先空着，等第一声键盘敲响。"},
	{state: submitHourTopTie, when: func(rc *reportContext) bool { v := submitHourViewFor(rc); return v.ok && v.topCount >= 2 }, tpl: "{tieCount} 个时段并列最多，各有 {top} 次提交，大家的作息很分散。", vars: func(rc *reportContext) map[string]string {
		v := submitHourViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: submitHourNight, when: func(rc *reportContext) bool {
		v := submitHourViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 0
	}, tpl: "00–05 时的提交最多，{top} 次、占 {share}，本期夜猫子不少。", vars: submitHourLeadVars},
	{state: submitHourMorning, when: func(rc *reportContext) bool {
		v := submitHourViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 1
	}, tpl: "06–11 时的提交最多，{top} 次、占 {share}，早起派先热了场。", vars: submitHourLeadVars},
	{state: submitHourAfternoon, when: func(rc *reportContext) bool {
		v := submitHourViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 2
	}, tpl: "12–17 时的提交最多，{top} 次、占 {share}，午后节奏最稳定。", vars: submitHourLeadVars},
	{state: submitHourEvening, when: func(rc *reportContext) bool {
		v := submitHourViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 3
	}, tpl: "18–23 时的提交最多，{top} 次、占 {share}，晚间是冲刺主场。", vars: submitHourLeadVars},
}

func submitHourLeadVars(rc *reportContext) map[string]string {
	v := submitHourViewFor(rc)
	return map[string]string{"top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
}

func commentSubmitHourDistribution(rc *reportContext) string {
	return sectionComment(submitHourRules, rc, submitHourFallback)
}

// ── 7. submit_weekday_distribution · 提交星期分布 ───────────────────

type submitWeekdayState string

const (
	submitWeekdayEmpty   submitWeekdayState = "EMPTY"
	submitWeekdayTopTie  submitWeekdayState = "TOP_TIE"
	submitWeekdayWeekend submitWeekdayState = "WEEKEND_TOP"
	submitWeekdayWeekday submitWeekdayState = "WEEKDAY_TOP"
)

var submitWeekdayStates = []submitWeekdayState{submitWeekdayEmpty, submitWeekdayTopTie, submitWeekdayWeekend, submitWeekdayWeekday}

const submitWeekdayFallback = "提交星期分布出现暂未覆盖的数据组合，先以栏内数字为准。"

var weekdayLabels = []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}

type submitWeekdayView struct {
	ok       bool
	submits  int64
	top      int64
	topCount int
	topIdx   int
}

func submitWeekdayViewFor(rc *reportContext) submitWeekdayView {
	cur := rc.facts.OJD
	values := cur.Weekdays[:]
	top, topCount, _ := topStats(values)
	return submitWeekdayView{
		ok:      cur.Submits >= 0 && allNonNegative(values) && sumInts(values) == cur.Submits,
		submits: cur.Submits, top: top, topCount: topCount, topIdx: topIndex(values),
	}
}

func submitWeekdayLeadVars(rc *reportContext) map[string]string {
	v := submitWeekdayViewFor(rc)
	return map[string]string{"topDay": weekdayLabels[v.topIdx], "top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
}

var submitWeekdayRules = []commentRule[submitWeekdayState]{
	{state: submitWeekdayEmpty, when: func(rc *reportContext) bool { v := submitWeekdayViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本月还没有提交记录，星期分布先留白，等下一次提交来把七天填满。"},
	{state: submitWeekdayTopTie, when: func(rc *reportContext) bool { v := submitWeekdayViewFor(rc); return v.ok && v.topCount >= 2 }, tpl: "本月的提交很平均，{tieCount} 个星期并列最多，各有 {top} 次。", vars: func(rc *reportContext) map[string]string {
		v := submitWeekdayViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: submitWeekdayWeekend, when: func(rc *reportContext) bool {
		v := submitWeekdayViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx >= 5
	}, tpl: "{topDay}提交最多，{top} 次、占 {share}，周末成了大家的主场。", vars: submitWeekdayLeadVars},
	{state: submitWeekdayWeekday, when: func(rc *reportContext) bool {
		v := submitWeekdayViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx <= 4
	}, tpl: "{topDay}提交最多，{top} 次、占 {share}，工作日里这天最热。", vars: submitWeekdayLeadVars},
}

func commentSubmitWeekdayDistribution(rc *reportContext) string {
	return sectionComment(submitWeekdayRules, rc, submitWeekdayFallback)
}

// ── 8. verdict_distribution · 提交结果分布 ──────────────────────────

type verdictState string

const (
	verdictEmpty      verdictState = "EMPTY"
	verdictNoAC       verdictState = "NO_AC"
	verdictAllAC      verdictState = "ALL_AC"
	verdictTopTie     verdictState = "TOP_TIE"
	verdictACLeads    verdictState = "AC_LEADS"
	verdictWALeads    verdictState = "WA_LEADS"
	verdictOtherLeads verdictState = "OTHER_LEADS"
)

var verdictStates = []verdictState{verdictEmpty, verdictNoAC, verdictAllAC, verdictTopTie, verdictACLeads, verdictWALeads, verdictOtherLeads}

const verdictFallback = "提交结果分布出现暂未覆盖的数据组合，先以栏内数字为准。"

var verdictBucketKeys = []string{"AC", "WRONG_ANSWER", "TIME_LIMIT_EXCEEDED", "MEMORY_LIMIT_EXCEEDED", "RUNTIME_ERROR", "COMPILE_ERROR", "OUTPUT_LIMIT_EXCEEDED", "PRESENTATION_ERROR", "UNKNOWN"}

// verdictShortLabels parallels verdictBucketKeys for the seven non-AC/WA buckets.
var verdictShortLabels = []string{"AC", "答案错误", "超时", "内存超限", "运行错误", "编译错误", "输出超限", "格式错误", "未判定"}

type verdictView struct {
	ok       bool
	submits  int64
	ac       int64
	top      int64
	topCount int
	topIdx   int
}

func verdictViewFor(rc *reportContext) verdictView {
	cur := rc.facts.OJD
	values := make([]int64, 0, len(verdictBucketKeys))
	for _, key := range verdictBucketKeys {
		values = append(values, cur.Verdicts[key])
	}
	top, topCount, _ := topStats(values)
	ac := cur.ACSubmits
	ok := cur.Submits >= 0 && ac >= 0 && allNonNegative(values) && sumInts(values) == cur.Submits && values[0] == ac
	return verdictView{ok: ok, submits: cur.Submits, ac: ac, top: top, topCount: topCount, topIdx: topIndex(values)}
}

var verdictRules = []commentRule[verdictState]{
	{state: verdictEmpty, when: func(rc *reportContext) bool { v := verdictViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本期还没有提交记录，判定结果分布先留白，等第一份代码来敲门。"},
	{state: verdictNoAC, when: func(rc *reportContext) bool { v := verdictViewFor(rc); return v.ok && v.ac == 0 }, tpl: "本期还没有 AC，{submits} 次提交都在路上，下一次也许就亮了。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"submits": fmtCount(verdictViewFor(rc).submits)}
	}},
	{state: verdictAllAC, when: func(rc *reportContext) bool { v := verdictViewFor(rc); return v.ok && v.ac == v.submits }, tpl: "本期 {submits} 次提交全部通过，一路顺风，手感正热。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"submits": fmtCount(verdictViewFor(rc).submits)}
	}},
	{state: verdictTopTie, when: func(rc *reportContext) bool { v := verdictViewFor(rc); return v.ok && v.topCount >= 2 }, tpl: "结果分布很均衡，{tieCount} 种判定并列最多，各占 {share}。", vars: func(rc *reportContext) map[string]string {
		v := verdictViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "share": fmtPct(v.top, v.submits)}
	}},
	{state: verdictACLeads, when: func(rc *reportContext) bool {
		v := verdictViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 0
	}, tpl: "AC 是本期最多的结果，{top} 次、占 {share}，通过的好消息不少。", vars: verdictLeadVars},
	{state: verdictWALeads, when: func(rc *reportContext) bool {
		v := verdictViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx == 1
	}, tpl: "答案错误最多，有 {top} 次、占 {share}，离 AC 只差再改一版。", vars: verdictLeadVars},
	{state: verdictOtherLeads, when: func(rc *reportContext) bool {
		v := verdictViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIdx >= 2
	}, tpl: "{topVerdict}最多，有 {top} 次、占 {share}，这类小状况最常来串门。", vars: func(rc *reportContext) map[string]string {
		v := verdictViewFor(rc)
		return map[string]string{"topVerdict": verdictShortLabels[v.topIdx], "top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
	}},
}

func verdictLeadVars(rc *reportContext) map[string]string {
	v := verdictViewFor(rc)
	return map[string]string{"top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
}

func commentVerdictDistribution(rc *reportContext) string {
	return sectionComment(verdictRules, rc, verdictFallback)
}

// ── 9. language_distribution · 编程语言分布 ─────────────────────────

type languageState string

const (
	languageEmpty          languageState = "EMPTY"
	languageAllUnlabeled   languageState = "ALL_UNLABELED"
	languageSingleLanguage languageState = "SINGLE_LANGUAGE"
	languageTopTie         languageState = "TOP_TIE"
	languageUnlabeledLeads languageState = "UNLABELED_LEADS"
	languageLead           languageState = "LEAD"
)

var languageStates = []languageState{languageEmpty, languageAllUnlabeled, languageSingleLanguage, languageTopTie, languageUnlabeledLeads, languageLead}

const languageFallback = "编程语言分布出现暂未覆盖的数据组合，先以栏内数字为准。"

type languageEntry struct {
	value  int64
	label  string
	isNone bool
}

type languageView struct {
	ok        bool
	submits   int64
	positive  int
	top       int64
	topCount  int
	topLabel  string
	topIsNone bool
}

func languageViewFor(rc *reportContext) languageView {
	cur := rc.facts.OJD
	entries := make([]languageEntry, 0, len(cur.Languages))
	nonNegative := cur.Submits >= 0
	for _, lang := range cur.Languages {
		if lang.Value < 0 {
			nonNegative = false
		}
		if lang.Value <= 0 {
			continue
		}
		key, label := languageLabel(lang.Label)
		entries = append(entries, languageEntry{value: lang.Value, label: label, isNone: key == "__none__"})
	}
	values := make([]int64, 0, len(entries))
	for _, entry := range entries {
		values = append(values, entry.value)
	}
	top, topCount, _ := topStats(values)
	view := languageView{ok: nonNegative && sumInts(values) == cur.Submits, submits: cur.Submits, positive: len(entries), top: top, topCount: topCount}
	if topCount == 1 {
		idx := topIndex(values)
		view.topLabel = truncateCommentLabel(entries[idx].label, 10)
		view.topIsNone = entries[idx].isNone
	}
	return view
}

func languageLeadVars(rc *reportContext) map[string]string {
	v := languageViewFor(rc)
	return map[string]string{"topLang": v.topLabel, "top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
}

var languageRules = []commentRule[languageState]{
	{state: languageEmpty, when: func(rc *reportContext) bool { v := languageViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本期还没有提交，语言分布先留白，等第一行代码写下名字。"},
	{state: languageAllUnlabeled, when: func(rc *reportContext) bool {
		v := languageViewFor(rc)
		return v.ok && v.positive == 1 && v.topIsNone
	}, tpl: "本期提交都没有标注语言，先把这份神秘感留住。"},
	{state: languageSingleLanguage, when: func(rc *reportContext) bool {
		v := languageViewFor(rc)
		return v.ok && v.positive == 1 && !v.topIsNone
	}, tpl: "本期只写了 {topLang}，{top} 次、占 {share}，专一得很。", vars: languageLeadVars},
	{state: languageTopTie, when: func(rc *reportContext) bool {
		v := languageViewFor(rc)
		return v.ok && v.topCount >= 2
	}, tpl: "本期语言选择很丰富，{tieCount} 个语言标签并列最多，各有 {top} 次。", vars: func(rc *reportContext) map[string]string {
		v := languageViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: languageUnlabeledLeads, when: func(rc *reportContext) bool {
		v := languageViewFor(rc)
		return v.ok && v.topCount == 1 && v.topIsNone
	}, tpl: "未标注的提交最多，{top} 次、占 {share}，不少提交还留着神秘面纱。", vars: func(rc *reportContext) map[string]string {
		v := languageViewFor(rc)
		return map[string]string{"top": fmtCount(v.top), "share": fmtPct(v.top, v.submits)}
	}},
	{state: languageLead, when: func(rc *reportContext) bool {
		v := languageViewFor(rc)
		return v.ok && v.topCount == 1 && !v.topIsNone
	}, tpl: "{topLang}最受欢迎，{top} 次提交、占 {share}，人气很旺。", vars: languageLeadVars},
}

func commentLanguageDistribution(rc *reportContext) string {
	return sectionComment(languageRules, rc, languageFallback)
}
