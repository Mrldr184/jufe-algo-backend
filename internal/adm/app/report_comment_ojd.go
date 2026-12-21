package app

import ojdataapp "jufe-algo/internal/ojdata/app"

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
	solved := make([]int64, 0, len(platformOrder))
	var submits, ac, solvedTotal int64
	view := platformActivityView{}
	for i, platform := range platformOrder {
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
		return map[string]string{"platform": platformLabel(platformOrder[v.singleIdx]), "submits": fmtCount(v.submits)}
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
		return map[string]string{"platform": platformLabel(platformOrder[v.topIdx]), "top": fmtCount(v.top), "share": fmtPct(v.top, v.solvedTotal)}
	}},
}

func commentPlatformActivity(rc *reportContext) string {
	return sectionComment(platformActivityRules, rc, platformActivityFallback)
}

// ── 11. leetcode_snapshots · 力扣快照观测 ────────────────────────────

type leetcodeState string

const (
	leetcodeNoEligible         leetcodeState = "NO_ELIGIBLE"
	leetcodeNoSnapshots        leetcodeState = "NO_SNAPSHOTS"
	leetcodeSnapshotNoBaseline leetcodeState = "SNAPSHOT_NO_BASELINE"
	leetcodeNoChange           leetcodeState = "NO_CHANGE"
	leetcodeGrowth             leetcodeState = "GROWTH"
)

var leetcodeStates = []leetcodeState{leetcodeNoEligible, leetcodeNoSnapshots, leetcodeSnapshotNoBaseline, leetcodeNoChange, leetcodeGrowth}

const leetcodeFallback = "力扣快照观测出现暂未覆盖的数据组合，先以栏内数字为准。"

type leetcodeView struct {
	ok             bool
	eligible       int64
	snapshotUsers  int64
	baselineUsers  int64
	increasedUsers int64
	increase       *int64
}

func leetcodeViewFor(rc *reportContext) leetcodeView {
	lc := rc.facts.OJD.Leetcode
	eligible := rc.facts.IAM.EligibleMembers
	ok := eligible >= 0 && lc.SnapshotUsers >= 0 && lc.BaselineUsers >= 0 && lc.IncreasedUsers >= 0 && lc.BaselineUsers <= lc.SnapshotUsers
	return leetcodeView{ok: ok, eligible: eligible, snapshotUsers: lc.SnapshotUsers, baselineUsers: lc.BaselineUsers, increasedUsers: lc.IncreasedUsers, increase: lc.SolvedIncrease}
}

var leetcodeRules = []commentRule[leetcodeState]{
	{state: leetcodeNoEligible, when: func(rc *reportContext) bool { return rc.facts.IAM.EligibleMembers == 0 }, tpl: "目前还没有可统计成员，力扣快照也要再等等，等新成员加入后再看。"},
	{state: leetcodeNoSnapshots, when: func(rc *reportContext) bool {
		v := leetcodeViewFor(rc)
		return v.ok && v.eligible > 0 && v.snapshotUsers == 0 && v.baselineUsers == 0 && v.increase == nil
	}, tpl: "目前还没有成员的力扣快照，这块先留白，等有人绑定后再来点亮。"},
	{state: leetcodeSnapshotNoBaseline, when: func(rc *reportContext) bool {
		v := leetcodeViewFor(rc)
		return v.ok && v.snapshotUsers > 0 && v.baselineUsers == 0 && v.increase == nil
	}, tpl: "已有 {snapshotUsers} 位成员留下力扣快照，覆盖率 {coverage}，先把记录收好。", vars: func(rc *reportContext) map[string]string {
		v := leetcodeViewFor(rc)
		return map[string]string{"snapshotUsers": fmtCount(v.snapshotUsers), "coverage": fmtPct(v.snapshotUsers, v.eligible)}
	}},
	{state: leetcodeNoChange, when: func(rc *reportContext) bool {
		v := leetcodeViewFor(rc)
		return v.ok && v.baselineUsers > 0 && v.increase != nil && *v.increase == 0
	}, tpl: "有 {baselineUsers} 位成员留下期初基线，力扣已解决数没有变化，先按兵不动。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"baselineUsers": fmtCount(leetcodeViewFor(rc).baselineUsers)}
	}},
	{state: leetcodeGrowth, when: func(rc *reportContext) bool {
		v := leetcodeViewFor(rc)
		return v.ok && v.baselineUsers > 0 && v.increase != nil && *v.increase > 0
	}, tpl: "力扣已解决数比基线多了 {increase} 道，{increasedUsers} 位同学迎来新进展。", vars: func(rc *reportContext) map[string]string {
		v := leetcodeViewFor(rc)
		return map[string]string{"increase": fmtCount(*v.increase), "increasedUsers": fmtCount(v.increasedUsers)}
	}},
}

func commentLeetcodeSnapshots(rc *reportContext) string {
	return sectionComment(leetcodeRules, rc, leetcodeFallback)
}

// ── 12. hot_problems · 热门题目 Top 10 ──────────────────────────────

type hotProblemsState string

const (
	hotProblemsEmpty         hotProblemsState = "EMPTY"
	hotProblemsNoAC          hotProblemsState = "NO_AC"
	hotProblemsSingleProblem hotProblemsState = "SINGLE_PROBLEM"
	hotProblemsTopTie        hotProblemsState = "TOP_TIE"
	hotProblemsSoleLeader    hotProblemsState = "SOLE_LEADER"
	hotProblemsDominant      hotProblemsState = "DOMINANT"
	hotProblemsLead          hotProblemsState = "LEAD"
)

var hotProblemsStates = []hotProblemsState{hotProblemsEmpty, hotProblemsNoAC, hotProblemsSingleProblem, hotProblemsTopTie, hotProblemsSoleLeader, hotProblemsDominant, hotProblemsLead}

const hotProblemsFallback = "热门题目榜出现暂未覆盖的数据组合，先以表内数字为准。"

type hotProblemsView struct {
	ok         bool
	n          int
	top        int64
	topCount   int
	topIdx     int
	second     int64
	submitters int64
}

func hotProblemsViewFor(rc *reportContext) hotProblemsView {
	rows := rc.facts.OJD.HotProblems
	values := make([]int64, 0, len(rows))
	ok := true
	for _, row := range rows {
		if row.ACMembers < 0 || row.Submitters < 0 || row.Submits < 0 {
			ok = false
		}
		values = append(values, row.ACMembers)
	}
	top, topCount, second := topStats(values)
	view := hotProblemsView{ok: ok, n: len(rows), top: top, topCount: topCount, second: second}
	if len(rows) > 0 {
		view.topIdx = topIndex(values)
		view.submitters = rows[view.topIdx].Submitters
	}
	return view
}

var hotProblemsRules = []commentRule[hotProblemsState]{
	{state: hotProblemsEmpty, when: func(rc *reportContext) bool { v := hotProblemsViewFor(rc); return v.ok && v.n == 0 }, tpl: "本期还没有提交记录，热门题目榜先留白，等第一道被反复尝试的题出现。"},
	{state: hotProblemsNoAC, when: func(rc *reportContext) bool { v := hotProblemsViewFor(rc); return v.ok && v.n > 0 && v.top == 0 }, tpl: "本期上榜题目还没有人 AC，大家还在同一道坎前反复尝试。"},
	{state: hotProblemsSingleProblem, when: func(rc *reportContext) bool {
		v := hotProblemsViewFor(rc)
		return v.ok && v.n == 1 && v.top > 0
	}, tpl: "本期仅 1 道题上榜，{submitters} 人尝试、{ac} 人 AC，热度很集中。", vars: func(rc *reportContext) map[string]string {
		v := hotProblemsViewFor(rc)
		return map[string]string{"submitters": fmtCount(v.submitters), "ac": fmtCount(v.top)}
	}},
	{state: hotProblemsTopTie, when: func(rc *reportContext) bool {
		v := hotProblemsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "{tieCount} 道题 AC 人数并列最多，各有 {ac} 人通过，榜上很热闹。", vars: func(rc *reportContext) map[string]string {
		v := hotProblemsViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "ac": fmtCount(v.top)}
	}},
	{state: hotProblemsSoleLeader, when: func(rc *reportContext) bool {
		v := hotProblemsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second == 0
	}, tpl: "榜首题有 {ac} 人 AC，其他上榜题还没有人通过，热度集中在一处。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"ac": fmtCount(hotProblemsViewFor(rc).top)}
	}},
	{state: hotProblemsDominant, when: func(rc *reportContext) bool {
		v := hotProblemsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
	}, tpl: "榜首题有 {ac} 人 AC，是第二名的两倍以上，热度格外集中。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"ac": fmtCount(hotProblemsViewFor(rc).top)}
	}},
	{state: hotProblemsLead, when: func(rc *reportContext) bool {
		v := hotProblemsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1
	}, tpl: "榜首题有 {ac} 人 AC，是本期最热的一道题，{submitters} 人尝试。", vars: func(rc *reportContext) map[string]string {
		v := hotProblemsViewFor(rc)
		return map[string]string{"ac": fmtCount(v.top), "submitters": fmtCount(v.submitters)}
	}},
}

func commentHotProblems(rc *reportContext) string {
	return sectionComment(hotProblemsRules, rc, hotProblemsFallback)
}

// ── 23. achievements · 成就概览 ─────────────────────────────────────

type achievementsState string

const (
	achievementsNoneBoth     achievementsState = "NONE_BOTH"
	achievementsNoneNow      achievementsState = "NONE_NOW"
	achievementsFirstUnlocks achievementsState = "FIRST_UNLOCKS"
	achievementsMore         achievementsState = "MORE"
	achievementsFewer        achievementsState = "FEWER"
	achievementsSame         achievementsState = "SAME"
)

var achievementsStates = []achievementsState{achievementsNoneBoth, achievementsNoneNow, achievementsFirstUnlocks, achievementsMore, achievementsFewer, achievementsSame}

const achievementsFallback = "成就概览出现暂未覆盖的数据组合，先以栏内数字为准。"

type achievementsView struct {
	ok          bool
	unlocks     int64
	prevUnlocks int64
	members     int64
}

func achievementsViewFor(rc *reportContext) achievementsView {
	cur, prev := rc.facts.Achievements, rc.facts.PrevAch
	return achievementsView{ok: cur.Unlocks >= 0 && prev.Unlocks >= 0 && cur.UnlockedMembers >= 0 && cur.UnlockedMembers <= cur.Unlocks, unlocks: cur.Unlocks, prevUnlocks: prev.Unlocks, members: cur.UnlockedMembers}
}

func achievementsDelta(rc *reportContext) string {
	v := achievementsViewFor(rc)
	delta := v.unlocks - v.prevUnlocks
	if delta < 0 {
		delta = -delta
	}
	return fmtCount(delta)
}

var achievementsRules = []commentRule[achievementsState]{
	{state: achievementsNoneBoth, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks == 0 && v.prevUnlocks == 0
	}, tpl: "两个周期都没有新解锁的徽章，成就墙先安静一会儿，等下一次点亮。"},
	{state: achievementsNoneNow, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks == 0 && v.prevUnlocks > 0
	}, tpl: "本期还没有新解锁的徽章，上期还有 {prev} 次解锁，成就墙先歇口气。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"prev": fmtCount(achievementsViewFor(rc).prevUnlocks)}
	}},
	{state: achievementsFirstUnlocks, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks > 0 && v.prevUnlocks == 0
	}, tpl: "本期解锁 {unlocks} 次，{members} 位成员收获新徽章，上期还没有记录。", vars: func(rc *reportContext) map[string]string {
		v := achievementsViewFor(rc)
		return map[string]string{"unlocks": fmtCount(v.unlocks), "members": fmtCount(v.members)}
	}},
	{state: achievementsMore, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks > v.prevUnlocks && v.prevUnlocks > 0
	}, tpl: "解锁 {unlocks} 次，比上期多 {delta} 次，{members} 人收获新徽章。", vars: func(rc *reportContext) map[string]string {
		v := achievementsViewFor(rc)
		return map[string]string{"unlocks": fmtCount(v.unlocks), "delta": achievementsDelta(rc), "members": fmtCount(v.members)}
	}},
	{state: achievementsFewer, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks > 0 && v.unlocks < v.prevUnlocks
	}, tpl: "解锁 {unlocks} 次，比上期少 {delta} 次，{members} 人收获新徽章。", vars: func(rc *reportContext) map[string]string {
		v := achievementsViewFor(rc)
		return map[string]string{"unlocks": fmtCount(v.unlocks), "delta": achievementsDelta(rc), "members": fmtCount(v.members)}
	}},
	{state: achievementsSame, when: func(rc *reportContext) bool {
		v := achievementsViewFor(rc)
		return v.ok && v.unlocks == v.prevUnlocks && v.unlocks > 0
	}, tpl: "本期解锁 {unlocks} 次，和上期一样多，{members} 位同学收获新徽章。", vars: func(rc *reportContext) map[string]string {
		v := achievementsViewFor(rc)
		return map[string]string{"unlocks": fmtCount(v.unlocks), "members": fmtCount(v.members)}
	}},
}

func commentAchievements(rc *reportContext) string {
	return sectionComment(achievementsRules, rc, achievementsFallback)
}

// ── 24. achievement_badges · 本期新解锁徽章 ─────────────────────────

type achievementBadgesState string

const (
	achievementBadgesEmpty     achievementBadgesState = "EMPTY"
	achievementBadgesAllHidden achievementBadgesState = "ALL_HIDDEN"
	achievementBadgesTopTie    achievementBadgesState = "TOP_TIE"
	achievementBadgesLead      achievementBadgesState = "LEAD"
)

var achievementBadgesStates = []achievementBadgesState{achievementBadgesEmpty, achievementBadgesAllHidden, achievementBadgesTopTie, achievementBadgesLead}

const achievementBadgesFallback = "本期新解锁徽章出现暂未覆盖的数据组合，先以栏内数字为准。"

type achievementBadgesView struct {
	ok       bool
	unlocks  int64
	top      int64
	topCount int
}

func achievementBadgesViewFor(rc *reportContext) achievementBadgesView {
	cur := rc.facts.Achievements
	ok := cur.Unlocks >= 0
	var counted int64
	for _, n := range cur.Counts {
		if n < 0 {
			ok = false
		}
		counted += n
	}
	public := make([]int64, 0, 16)
	for _, badge := range ojdataapp.PeriodReportBadgeCatalog() {
		if badge.Hidden {
			continue
		}
		public = append(public, cur.Counts[badge.Key])
	}
	top, topCount, _ := topStats(public)
	return achievementBadgesView{ok: ok && counted == cur.Unlocks, unlocks: cur.Unlocks, top: top, topCount: topCount}
}

var achievementBadgesRules = []commentRule[achievementBadgesState]{
	{state: achievementBadgesEmpty, when: func(rc *reportContext) bool { v := achievementBadgesViewFor(rc); return v.ok && v.unlocks == 0 }, tpl: "本期没有新解锁的徽章，成就墙先安静着，等下一次点亮。"},
	{state: achievementBadgesAllHidden, when: func(rc *reportContext) bool {
		v := achievementBadgesViewFor(rc)
		return v.ok && v.unlocks > 0 && v.top == 0
	}, tpl: "本期解锁了 {unlocks} 次尚未公开的成就，先把这份神秘感留住。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"unlocks": fmtCount(achievementBadgesViewFor(rc).unlocks)}
	}},
	{state: achievementBadgesTopTie, when: func(rc *reportContext) bool {
		v := achievementBadgesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "公开徽章里 {tieCount} 枚并列解锁最多，各有 {top} 次，大家各有偏爱。", vars: func(rc *reportContext) map[string]string {
		v := achievementBadgesViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: achievementBadgesLead, when: func(rc *reportContext) bool {
		v := achievementBadgesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1
	}, tpl: "解锁最多的公开徽章有 {top} 次，占全部解锁的 {share}，人气很旺。", vars: func(rc *reportContext) map[string]string {
		v := achievementBadgesViewFor(rc)
		return map[string]string{"top": fmtCount(v.top), "share": fmtPct(v.top, v.unlocks)}
	}},
}

func commentAchievementBadges(rc *reportContext) string {
	return sectionComment(achievementBadgesRules, rc, achievementBadgesFallback)
}
