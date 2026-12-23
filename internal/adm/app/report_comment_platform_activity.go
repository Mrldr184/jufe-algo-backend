package app

import (
	"jufe-algo/internal/ojcatalog"
)

// ── 10. platform_activity · 分平台表现 ──────────────────────────────

type platformActivityState string

const (
	platformActivityEmpty        platformActivityState = "EMPTY"
	platformActivityNoAC         platformActivityState = "NO_AC"
	platformActivitySingleActive platformActivityState = "SINGLE_ACTIVE_PLATFORM"
	platformActivityTopTie       platformActivityState = "TOP_TIE"
	platformActivityTopLead      platformActivityState = "TOP_LEAD"
)

var platformActivityStates = []platformActivityState{platformActivityEmpty, platformActivityNoAC, platformActivitySingleActive, platformActivityTopTie, platformActivityTopLead}

const platformActivityFallback = "分平台表现出现暂未覆盖的数据组合，先以表内数字为准。"

type platformActivityView struct {
	ok          bool
	submits     int64
	acSubmits   int64
	solvedTotal int64
	activeCount int
	singleIdx   int
	top         int64
	topCount    int
	topIdx      int
	second      int64
}

func platformActivityViewFor(rc *reportContext) platformActivityView {
	cur := rc.facts.OJD
	byPlatform := make(map[string]OJDReportPlatform, len(cur.Platforms))
	ok := cur.Submits >= 0 && cur.ACSubmits >= 0 && cur.SolvedPairs >= 0
	for _, p := range cur.Platforms {
		if p.Submits < 0 || p.ACSubmits < 0 || p.SolvedPairs < 0 {
			ok = false
		}
		byPlatform[p.Platform] = p
	}
	order := ojcatalog.HistoryCodes()
	solved := make([]int64, 0, len(order))
	var submits, ac, solvedTotal int64
	view := platformActivityView{}
	for i, platform := range order {
		p := byPlatform[platform]
		submits += p.Submits
		ac += p.ACSubmits
		solvedTotal += p.SolvedPairs
		solved = append(solved, p.SolvedPairs)
		if p.Submits > 0 {
			view.activeCount++
			view.singleIdx = i
		}
	}
	top, topCount, second := topStats(solved)
	view.ok = ok && submits == cur.Submits && ac == cur.ACSubmits && solvedTotal == cur.SolvedPairs
	view.submits, view.acSubmits, view.solvedTotal = cur.Submits, cur.ACSubmits, solvedTotal
	view.top, view.topCount, view.topIdx, view.second = top, topCount, topIndex(solved), second
	return view
}

var platformActivityRules = []commentRule[platformActivityState]{
	{state: platformActivityEmpty, when: func(rc *reportContext) bool { v := platformActivityViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本期还没有提交，分平台表现先留白，等第一个平台亮起来。"},
	{state: platformActivityNoAC, when: func(rc *reportContext) bool { v := platformActivityViewFor(rc); return v.ok && v.acSubmits == 0 }, tpl: "本期提交还没有换来 AC，大家都在热身，下一份通过就在路上。"},
	{state: platformActivitySingleActive, when: func(rc *reportContext) bool {
		v := platformActivityViewFor(rc)
		return v.ok && v.activeCount == 1
	}, tpl: "本期只有 {platform} 有提交，共 {submits} 次，其他平台静候开张。", vars: func(rc *reportContext) map[string]string {
		v := platformActivityViewFor(rc)
		order := ojcatalog.HistoryCodes()
		return map[string]string{"platform": ojcatalog.LabelFor(order[v.singleIdx]), "submits": fmtCount(v.submits)}
	}},
	{state: platformActivityTopTie, when: func(rc *reportContext) bool {
		v := platformActivityViewFor(rc)
		return v.ok && v.activeCount >= 2 && v.topCount >= 2
	}, tpl: "{tieCount} 个平台在去重 AC 题次上并列领先，各有 {top} 个。", vars: func(rc *reportContext) map[string]string {
		v := platformActivityViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: platformActivityTopLead, when: func(rc *reportContext) bool {
		v := platformActivityViewFor(rc)
		return v.ok && v.activeCount >= 2 && v.topCount == 1 && v.top > 0
	}, tpl: "{platform}领跑，{top} 个去重 AC 题次，占 {share}。", vars: func(rc *reportContext) map[string]string {
		v := platformActivityViewFor(rc)
		order := ojcatalog.HistoryCodes()
		return map[string]string{"platform": ojcatalog.LabelFor(order[v.topIdx]), "top": fmtCount(v.top), "share": fmtPct(v.top, v.solvedTotal)}
	}},
}

func commentPlatformActivity(rc *reportContext) string {
	return sectionComment(platformActivityRules, rc, platformActivityFallback)
}
