package app

// ── 13. members · 成员一览 ──────────────────────────────────────────

type membersState string

const (
	membersEmpty             membersState = "EMPTY"
	membersNoSubmits         membersState = "NO_SUBMITS"
	membersNoAC              membersState = "NO_AC"
	membersLowSample         membersState = "LOW_SAMPLE"
	membersFullAttendance    membersState = "FULL_ATTENDANCE"
	membersPartialAttendance membersState = "PARTIAL_ATTENDANCE"
)

var membersStates = []membersState{membersEmpty, membersNoSubmits, membersNoAC, membersLowSample, membersFullAttendance, membersPartialAttendance}

const membersFallback = "成员一览出现暂未覆盖的数据组合，先以表内数字为准。"

type membersView struct {
	ok          bool
	total       int64
	activeCount int64
	rankedCount int64
}

func membersViewFor(rc *reportContext) membersView {
	members := rc.facts.Rank.Members
	view := membersView{ok: true, total: int64(len(members))}
	for _, member := range members {
		if member.Submits < 0 || member.ACSubmits < 0 || member.SolvedPairs < 0 || member.Rank < 0 {
			view.ok = false
		}
		if member.Submits > 0 {
			view.activeCount++
		}
		if member.Rank > 0 {
			view.rankedCount++
		}
	}
	if view.rankedCount > 0 && view.activeCount == 0 {
		view.ok = false
	}
	return view
}

var membersRules = []commentRule[membersState]{
	{state: membersEmpty, when: func(rc *reportContext) bool { v := membersViewFor(rc); return v.ok && v.total == 0 }, tpl: "目前还没有可统计成员，成员一览先空着，等新面孔加入后再来点名。"},
	{state: membersNoSubmits, when: func(rc *reportContext) bool {
		v := membersViewFor(rc)
		return v.ok && v.total > 0 && v.activeCount == 0
	}, tpl: "本期 {total} 位成员都还没有提交，这张名单先安静地放着。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"total": fmtCount(membersViewFor(rc).total)}
	}},
	{state: membersNoAC, when: func(rc *reportContext) bool {
		v := membersViewFor(rc)
		return v.ok && v.activeCount > 0 && v.rankedCount == 0
	}, tpl: "本期已经有人提交，但还没人 AC，名次先空着，等第一份通过。"},
	{state: membersLowSample, when: func(rc *reportContext) bool {
		v := membersViewFor(rc)
		return v.ok && v.total <= 2 && v.rankedCount > 0
	}, tpl: "目前只有 {total} 位可统计成员，已有 {ranked} 人上榜，榜单刚起步。", vars: func(rc *reportContext) map[string]string {
		v := membersViewFor(rc)
		return map[string]string{"total": fmtCount(v.total), "ranked": fmtCount(v.rankedCount)}
	}},
	{state: membersFullAttendance, when: func(rc *reportContext) bool {
		v := membersViewFor(rc)
		return v.ok && v.total > 0 && v.activeCount == v.total && v.rankedCount > 0
	}, tpl: "本期全员都有提交，{ranked} 人榜上有名，这张名单热热闹闹。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"ranked": fmtCount(membersViewFor(rc).rankedCount)}
	}},
	{state: membersPartialAttendance, when: func(rc *reportContext) bool {
		v := membersViewFor(rc)
		return v.ok && v.activeCount > 0 && v.activeCount < v.total && v.rankedCount > 0
	}, tpl: "本期 {active} 人提交过，{ranked} 人上榜，{zero} 人还没现身。", vars: func(rc *reportContext) map[string]string {
		v := membersViewFor(rc)
		return map[string]string{"active": fmtCount(v.activeCount), "ranked": fmtCount(v.rankedCount), "zero": fmtCount(v.total - v.activeCount)}
	}},
}

func commentMembers(rc *reportContext) string {
	return sectionComment(membersRules, rc, membersFallback)
}

// ── 14. ranking_movement · 名次变化 Top 10 ─────────────────────────

type rankingMovementState string

const (
	rankingMovementEmptyNoRanked   rankingMovementState = "EMPTY_NO_RANKED"
	rankingMovementEmptyNoMovement rankingMovementState = "EMPTY_NO_MOVEMENT"
	rankingMovementOnlyNewcomers   rankingMovementState = "ONLY_NEWCOMERS"
	rankingMovementOnlyRising      rankingMovementState = "ONLY_RISING"
	rankingMovementMixed           rankingMovementState = "MIXED"
)

var rankingMovementStates = []rankingMovementState{rankingMovementEmptyNoRanked, rankingMovementEmptyNoMovement, rankingMovementOnlyNewcomers, rankingMovementOnlyRising, rankingMovementMixed}

const rankingMovementFallback = "名次变化榜出现暂未覆盖的数据组合，先以表内数字为准。"

type rankingMovementView struct {
	hasRanked        bool
	n                int
	rising           int64
	newcomers        int64
	maxGain          int64
	bestNewcomerRank int64
}

func rankingMovementViewFor(rc *reportContext) rankingMovementView {
	view := rankingMovementView{}
	for _, member := range rc.facts.Rank.Members {
		if member.Rank > 0 {
			view.hasRanked = true
			break
		}
	}
	rows := movementRows(rc.facts.Rank.Members, rc.facts.PrevRank.Members)
	view.n = len(rows)
	for _, row := range rows {
		if row.PrevRank == 0 {
			view.newcomers++
			if view.bestNewcomerRank == 0 || row.Rank < view.bestNewcomerRank {
				view.bestNewcomerRank = row.Rank
			}
			continue
		}
		view.rising++
		if gain := row.PrevRank - row.Rank; gain > view.maxGain {
			view.maxGain = gain
		}
	}
	return view
}

var rankingMovementRules = []commentRule[rankingMovementState]{
	{state: rankingMovementEmptyNoRanked, when: func(rc *reportContext) bool { return !rankingMovementViewFor(rc).hasRanked }, tpl: "本期还没有人上榜，名次变化先留白，等第一位同学来破局。"},
	{state: rankingMovementEmptyNoMovement, when: func(rc *reportContext) bool {
		v := rankingMovementViewFor(rc)
		return v.hasRanked && v.n == 0
	}, tpl: "本期名次没有人上升或新上榜，榜单格局暂时很稳。"},
	{state: rankingMovementOnlyNewcomers, when: func(rc *reportContext) bool {
		v := rankingMovementViewFor(rc)
		return v.n > 0 && v.rising == 0
	}, tpl: "本期 {n} 位新面孔上榜，最高排到第 {rank} 名，榜单添了新气象。", vars: func(rc *reportContext) map[string]string {
		v := rankingMovementViewFor(rc)
		return map[string]string{"n": fmtCount(v.newcomers), "rank": fmtCount(v.bestNewcomerRank)}
	}},
	{state: rankingMovementOnlyRising, when: func(rc *reportContext) bool {
		v := rankingMovementViewFor(rc)
		return v.n > 0 && v.newcomers == 0
	}, tpl: "本期有 {r} 位同学名次上升，最高前进 {delta} 名，向上势头很足。", vars: func(rc *reportContext) map[string]string {
		v := rankingMovementViewFor(rc)
		return map[string]string{"r": fmtCount(v.rising), "delta": fmtCount(v.maxGain)}
	}},
	{state: rankingMovementMixed, when: func(rc *reportContext) bool {
		v := rankingMovementViewFor(rc)
		return v.n > 0 && v.rising > 0 && v.newcomers > 0
	}, tpl: "本期 {r} 位同学名次上升，{n} 位新面孔上榜，榜单活力十足。", vars: func(rc *reportContext) map[string]string {
		v := rankingMovementViewFor(rc)
		return map[string]string{"r": fmtCount(v.rising), "n": fmtCount(v.newcomers)}
	}},
}

func commentRankingMovement(rc *reportContext) string {
	return sectionComment(rankingMovementRules, rc, rankingMovementFallback)
}

// ── 15. inactive_members · 零活跃成员 ───────────────────────────────

type inactiveMembersState string

const (
	inactiveMembersNoMembers        inactiveMembersState = "NO_MEMBERS"
	inactiveMembersAllActive        inactiveMembersState = "ALL_ACTIVE"
	inactiveMembersAllInactive      inactiveMembersState = "ALL_INACTIVE"
	inactiveMembersMajorityInactive inactiveMembersState = "MAJORITY_INACTIVE"
	inactiveMembersSomeInactive     inactiveMembersState = "SOME_INACTIVE"
)

var inactiveMembersStates = []inactiveMembersState{inactiveMembersNoMembers, inactiveMembersAllActive, inactiveMembersAllInactive, inactiveMembersMajorityInactive, inactiveMembersSomeInactive}

const inactiveMembersFallback = "零活跃成员出现暂未覆盖的数据组合，先以表内数字为准。"

type inactiveMembersView struct {
	ok       bool
	total    int64
	inactive int64
}

func inactiveMembersViewFor(rc *reportContext) inactiveMembersView {
	members := rc.facts.Rank.Members
	view := inactiveMembersView{ok: true, total: int64(len(members))}
	for _, member := range members {
		if member.Submits < 0 {
			view.ok = false
		}
		if member.Submits == 0 {
			view.inactive++
		}
	}
	return view
}

var inactiveMembersRules = []commentRule[inactiveMembersState]{
	{state: inactiveMembersNoMembers, when: func(rc *reportContext) bool { v := inactiveMembersViewFor(rc); return v.ok && v.total == 0 }, tpl: "目前还没有可统计成员，零活跃名单也就空着，等新成员加入。"},
	{state: inactiveMembersAllActive, when: func(rc *reportContext) bool {
		v := inactiveMembersViewFor(rc)
		return v.ok && v.total > 0 && v.inactive == 0
	}, tpl: "本期全员都有提交，零活跃名单空着，这份整齐值得记一笔。"},
	{state: inactiveMembersAllInactive, when: func(rc *reportContext) bool {
		v := inactiveMembersViewFor(rc)
		return v.ok && v.total > 0 && v.inactive == v.total
	}, tpl: "本期 {n} 位可统计成员都还没有提交，零活跃名单里是全部成员。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(inactiveMembersViewFor(rc).total)}
	}},
	{state: inactiveMembersMajorityInactive, when: func(rc *reportContext) bool {
		v := inactiveMembersViewFor(rc)
		return v.ok && v.inactive > 0 && v.inactive < v.total && v.inactive*2 > v.total
	}, tpl: "本期超过一半的成员暂未提交，零活跃名单有 {n} 位，最近提交都记在表里。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(inactiveMembersViewFor(rc).inactive)}
	}},
	{state: inactiveMembersSomeInactive, when: func(rc *reportContext) bool {
		v := inactiveMembersViewFor(rc)
		return v.ok && v.inactive > 0 && v.inactive < v.total && v.inactive*2 <= v.total
	}, tpl: "本期有 {n} 位成员暂时没有提交，最近一次提交的时间都记在表里。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(inactiveMembersViewFor(rc).inactive)}
	}},
}

func commentInactiveMembers(rc *reportContext) string {
	return sectionComment(inactiveMembersRules, rc, inactiveMembersFallback)
}
