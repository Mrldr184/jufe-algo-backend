package app

// ── 5. active_day_distribution · 活跃天数分布 ───────────────────────

type activeDayState string

const (
	activeDayEmpty        activeDayState = "EMPTY"
	activeDayAllZero      activeDayState = "ALL_ZERO"
	activeDayTopTie       activeDayState = "TOP_TIE"
	activeDayZeroLeads    activeDayState = "ZERO_LEADS"
	activeDayAllActiveTop activeDayState = "ALL_ACTIVE_TOP"
	activeDayTopLeads     activeDayState = "TOP_LEADS"
)

var activeDayStates = []activeDayState{activeDayEmpty, activeDayAllZero, activeDayTopTie, activeDayZeroLeads, activeDayAllActiveTop, activeDayTopLeads}

const activeDayFallback = "活跃天数分布出现暂未覆盖的数据组合，先以栏内数字为准。"

type activeDayView struct {
	ok       bool
	eligible int64
	values   []int64
	labels   []string
	top      int64
	topCount int
	topIdx   int
	topLabel string
	zero     int64
}

func activeDayViewFor(rc *reportContext) activeDayView {
	configs := activeDayBuckets[rc.window.Kind]
	if len(configs) == 0 {
		return activeDayView{}
	}
	values := make([]int64, 0, len(configs))
	labels := make([]string, 0, len(configs))
	for _, cfg := range configs {
		var value int64
		for days := cfg.Min; days <= cfg.Max; days++ {
			value += rc.facts.OJD.DayCounts[days]
		}
		values = append(values, value)
		labels = append(labels, cfg.Label)
	}
	top, topCount, _ := topStats(values)
	idx := topIndex(values)
	view := activeDayView{eligible: rc.facts.IAM.EligibleMembers, values: values, labels: labels, top: top, topCount: topCount, topIdx: idx, topLabel: labels[idx], zero: values[0]}
	view.ok = view.eligible >= 0 && allNonNegative(values) && sumInts(values) == view.eligible
	return view
}

var activeDayRules = []commentRule[activeDayState]{
	{state: activeDayEmpty, when: func(rc *reportContext) bool { v := activeDayViewFor(rc); return v.ok && v.eligible == 0 }, tpl: "目前还没有可统计成员，活跃天数分布先留白，等新成员加入后再来点亮。"},
	{state: activeDayAllZero, when: func(rc *reportContext) bool {
		v := activeDayViewFor(rc)
		return v.ok && v.eligible > 0 && v.zero == v.eligible
	}, tpl: "本期 {eligible} 位成员都还没有提交，活跃天数全停在 0 天。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"eligible": fmtCount(activeDayViewFor(rc).eligible)}
	}},
	{state: activeDayTopTie, when: func(rc *reportContext) bool {
		v := activeDayViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "活跃天数分布很均衡，{tieCount} 个区间并列最多，各有 {count} 人。", vars: func(rc *reportContext) map[string]string {
		v := activeDayViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "count": fmtCount(v.top)}
	}},
	{state: activeDayZeroLeads, when: func(rc *reportContext) bool {
		v := activeDayViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.topIdx == 0
	}, tpl: "本期有 {zero} 位成员还没提交，0 天这一档人最多，占了 {share}。", vars: func(rc *reportContext) map[string]string {
		v := activeDayViewFor(rc)
		return map[string]string{"zero": fmtCount(v.zero), "share": fmtPct(v.zero, v.eligible)}
	}},
	{state: activeDayAllActiveTop, when: func(rc *reportContext) bool {
		v := activeDayViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.zero == 0
	}, tpl: "本期全员有提交，{topLabel}的人最多，有 {topCount} 人，占 {share}。", vars: func(rc *reportContext) map[string]string {
		v := activeDayViewFor(rc)
		return map[string]string{"topLabel": v.topLabel, "topCount": fmtCount(v.top), "share": fmtPct(v.top, v.eligible)}
	}},
	{state: activeDayTopLeads, when: func(rc *reportContext) bool {
		v := activeDayViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.topIdx != 0 && v.zero > 0
	}, tpl: "{topLabel}的人最多，有 {topCount} 人，其余 {zero} 人在 0 天。", vars: func(rc *reportContext) map[string]string {
		v := activeDayViewFor(rc)
		return map[string]string{"topLabel": v.topLabel, "topCount": fmtCount(v.top), "zero": fmtCount(v.zero)}
	}},
}

func commentActiveDayDistribution(rc *reportContext) string {
	return sectionComment(activeDayRules, rc, activeDayFallback)
}
