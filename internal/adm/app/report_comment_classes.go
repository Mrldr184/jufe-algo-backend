package app

// groupStandingsView is the shared numeric shape of the class/team standings;
// each section keeps its own states, predicates and wording below.
type groupStandingsView struct {
	ok             bool
	n              int
	sumSubmits     int64
	top            int64
	topCount       int
	second         int64
	allZeroMembers bool
}

func newGroupStandingsView(members, submits, solved []int64) groupStandingsView {
	view := groupStandingsView{ok: len(members) == len(submits) && len(submits) == len(solved), n: len(solved)}
	view.ok = view.ok && allNonNegative(members) && allNonNegative(submits) && allNonNegative(solved)
	view.sumSubmits = sumInts(submits)
	view.top, view.topCount, view.second = topStats(solved)
	view.allZeroMembers = true
	for _, value := range members {
		if value != 0 {
			view.allZeroMembers = false
			break
		}
	}
	return view
}

// ── 16. classes · 班级表现 ──────────────────────────────────────────

type classesState string

const (
	classesEmpty          classesState = "EMPTY"
	classesAllZeroMembers classesState = "ALL_ZERO_MEMBERS"
	classesNoActivity     classesState = "NO_ACTIVITY"
	classesNoAC           classesState = "NO_AC"
	classesSingleClass    classesState = "SINGLE_CLASS"
	classesTopTie         classesState = "TOP_TIE"
	classesSoleLeader     classesState = "SOLE_LEADER"
	classesDominant       classesState = "DOMINANT"
	classesLead           classesState = "LEAD"
)

var classesStates = []classesState{classesEmpty, classesAllZeroMembers, classesNoActivity, classesNoAC, classesSingleClass, classesTopTie, classesSoleLeader, classesDominant, classesLead}

const classesFallback = "班级表现出现暂未覆盖的数据组合，先以表内数字为准。"

func classesViewFor(rc *reportContext) groupStandingsView {
	rows := rc.facts.Classes
	members := make([]int64, 0, len(rows))
	submits := make([]int64, 0, len(rows))
	solved := make([]int64, 0, len(rows))
	for _, row := range rows {
		members = append(members, row.Members)
		submits = append(submits, row.Submits)
		solved = append(solved, row.SolvedPairs)
	}
	return newGroupStandingsView(members, submits, solved)
}

var classesRules = []commentRule[classesState]{
	{state: classesEmpty, when: func(rc *reportContext) bool { v := classesViewFor(rc); return v.ok && v.n == 0 }, tpl: "目前没有进行中的班级，班级表现先留白，等第一间教室亮灯。"},
	{state: classesAllZeroMembers, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.n > 0 && v.allZeroMembers
	}, tpl: "目前 {n} 个进行中的班级都还没有可统计成员，班级表现先安静着。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(classesViewFor(rc).n))}
	}},
	{state: classesNoActivity, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.n > 0 && !v.allZeroMembers && v.sumSubmits == 0
	}, tpl: "本期各班都还没有提交，班级表现暂时没有动静，等第一声键盘响起。"},
	{state: classesNoAC, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.n > 0 && v.sumSubmits > 0 && v.top == 0
	}, tpl: "本期已经有班级动起来了，但还没有 AC，班级榜单在等第一份通过。"},
	{state: classesSingleClass, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.n == 1 && v.top > 0
	}, tpl: "目前仅 1 个班级在列，{top} 个去重 AC 题次、{submits} 次提交。", vars: func(rc *reportContext) map[string]string {
		v := classesViewFor(rc)
		return map[string]string{"top": fmtCount(v.top), "submits": fmtCount(v.sumSubmits)}
	}},
	{state: classesTopTie, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "{tieCount} 个班级并列领先，各有 {top} 个去重 AC 题次，咬得很紧。", vars: func(rc *reportContext) map[string]string {
		v := classesViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: classesSoleLeader, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second == 0
	}, tpl: "榜首班级拿下 {top} 个去重 AC 题次，其他班级还没有 AC 入账。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"top": fmtCount(classesViewFor(rc).top)}
	}},
	{state: classesDominant, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
	}, tpl: "榜首班级拿下 {top} 个去重 AC 题次，是第二名的两倍以上，领先很明显。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"top": fmtCount(classesViewFor(rc).top)}
	}},
	{state: classesLead, when: func(rc *reportContext) bool {
		v := classesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1
	}, tpl: "本期 {n} 个班级你追我赶，榜首拿下 {top} 个去重 AC 题次。", vars: func(rc *reportContext) map[string]string {
		v := classesViewFor(rc)
		return map[string]string{"n": fmtCount(int64(v.n)), "top": fmtCount(v.top)}
	}},
}

func commentClasses(rc *reportContext) string {
	return sectionComment(classesRules, rc, classesFallback)
}

// ── 17. teams · 团队表现 ────────────────────────────────────────────

type teamsState string

const (
	teamsEmpty          teamsState = "EMPTY"
	teamsAllZeroMembers teamsState = "ALL_ZERO_MEMBERS"
	teamsNoActivity     teamsState = "NO_ACTIVITY"
	teamsNoAC           teamsState = "NO_AC"
	teamsSingleTeam     teamsState = "SINGLE_TEAM"
	teamsTopTie         teamsState = "TOP_TIE"
	teamsSoleLeader     teamsState = "SOLE_LEADER"
	teamsDominant       teamsState = "DOMINANT"
	teamsLead           teamsState = "LEAD"
)

var teamsStates = []teamsState{teamsEmpty, teamsAllZeroMembers, teamsNoActivity, teamsNoAC, teamsSingleTeam, teamsTopTie, teamsSoleLeader, teamsDominant, teamsLead}

const teamsFallback = "团队表现出现暂未覆盖的数据组合，先以表内数字为准。"

func teamsViewFor(rc *reportContext) groupStandingsView {
	rows := rc.facts.Teams
	members := make([]int64, 0, len(rows))
	submits := make([]int64, 0, len(rows))
	solved := make([]int64, 0, len(rows))
	for _, row := range rows {
		members = append(members, row.Members)
		submits = append(submits, row.Submits)
		solved = append(solved, row.SolvedPairs)
	}
	return newGroupStandingsView(members, submits, solved)
}

var teamsRules = []commentRule[teamsState]{
	{state: teamsEmpty, when: func(rc *reportContext) bool { v := teamsViewFor(rc); return v.ok && v.n == 0 }, tpl: "目前没有进行中的团队，团队表现先留白，等第一支队伍集结。"},
	{state: teamsAllZeroMembers, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.n > 0 && v.allZeroMembers
	}, tpl: "目前 {n} 个进行中的团队都还没有可统计成员，团队表现先安静着。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(teamsViewFor(rc).n))}
	}},
	{state: teamsNoActivity, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.n > 0 && !v.allZeroMembers && v.sumSubmits == 0
	}, tpl: "本期各团队都还没有提交，团队表现暂时没有动静，等第一声键盘响起。"},
	{state: teamsNoAC, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.n > 0 && v.sumSubmits > 0 && v.top == 0
	}, tpl: "本期已经有团队动起来了，但还没有 AC，团队榜单在等第一份通过。"},
	{state: teamsSingleTeam, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.n == 1 && v.top > 0
	}, tpl: "目前仅 1 支团队在列，{top} 个去重 AC 题次、{submits} 次提交。", vars: func(rc *reportContext) map[string]string {
		v := teamsViewFor(rc)
		return map[string]string{"top": fmtCount(v.top), "submits": fmtCount(v.sumSubmits)}
	}},
	{state: teamsTopTie, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "{tieCount} 支团队并列领先，各有 {top} 个去重 AC 题次，咬得很紧。", vars: func(rc *reportContext) map[string]string {
		v := teamsViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: teamsSoleLeader, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second == 0
	}, tpl: "榜首团队拿下 {top} 个去重 AC 题次，其他团队还没有 AC 入账。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"top": fmtCount(teamsViewFor(rc).top)}
	}},
	{state: teamsDominant, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
	}, tpl: "榜首团队拿下 {top} 个去重 AC 题次，是第二名的两倍以上，领先很明显。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"top": fmtCount(teamsViewFor(rc).top)}
	}},
	{state: teamsLead, when: func(rc *reportContext) bool {
		v := teamsViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1
	}, tpl: "本期 {n} 支团队你追我赶，榜首拿下 {top} 个去重 AC 题次。", vars: func(rc *reportContext) map[string]string {
		v := teamsViewFor(rc)
		return map[string]string{"n": fmtCount(int64(v.n)), "top": fmtCount(v.top)}
	}},
}

func commentTeams(rc *reportContext) string {
	return sectionComment(teamsRules, rc, teamsFallback)
}

// ── 21. contests · 本期比赛 ─────────────────────────────────────────

type contestsState string

const (
	contestsEmpty         contestsState = "EMPTY"
	contestsNoAC          contestsState = "NO_AC"
	contestsSingleContest contestsState = "SINGLE_CONTEST"
	contestsTopTie        contestsState = "TOP_TIE"
	contestsSoleBest      contestsState = "SOLE_BEST"
	contestsDominant      contestsState = "DOMINANT"
	contestsLead          contestsState = "LEAD"
)

var contestsStates = []contestsState{contestsEmpty, contestsNoAC, contestsSingleContest, contestsTopTie, contestsSoleBest, contestsDominant, contestsLead}

const contestsFallback = "本期比赛出现暂未覆盖的数据组合，先以表内数字为准。"

type contestsView struct {
	ok           bool
	n            int
	best         int64
	topCount     int
	second       int64
	participants int64
}

func contestsViewFor(rc *reportContext) contestsView {
	rows := rc.facts.Contests
	values := make([]int64, 0, len(rows))
	ok := true
	for _, row := range rows {
		if row.ACMax < 0 || row.Participants < 0 || row.ACTotal < 0 {
			ok = false
		}
		values = append(values, row.ACMax)
	}
	best, topCount, second := topStats(values)
	view := contestsView{ok: ok, n: len(rows), best: best, topCount: topCount, second: second}
	if len(rows) == 1 {
		view.participants = rows[0].Participants
	}
	return view
}

var contestsRules = []commentRule[contestsState]{
	{state: contestsEmpty, when: func(rc *reportContext) bool { v := contestsViewFor(rc); return v.ok && v.n == 0 }, tpl: "本期还没有成员参加比赛，赛场先安静着，等下一次开赛。"},
	{state: contestsNoAC, when: func(rc *reportContext) bool { v := contestsViewFor(rc); return v.ok && v.n > 0 && v.best == 0 }, tpl: "本期有 {n} 场比赛留下了身影，暂时还没有 AC，先攒一波赛场经验。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(contestsViewFor(rc).n))}
	}},
	{state: contestsSingleContest, when: func(rc *reportContext) bool {
		v := contestsViewFor(rc)
		return v.ok && v.n == 1 && v.best > 0
	}, tpl: "本期仅 1 场比赛，{participants} 人上场，最高 AC {best} 题。", vars: func(rc *reportContext) map[string]string {
		v := contestsViewFor(rc)
		return map[string]string{"participants": fmtCount(v.participants), "best": fmtCount(v.best)}
	}},
	{state: contestsTopTie, when: func(rc *reportContext) bool {
		v := contestsViewFor(rc)
		return v.ok && v.best > 0 && v.topCount >= 2
	}, tpl: "本期 {tieCount} 场最高 AC 并列 {best} 题，赛场上的高光不止一处。", vars: func(rc *reportContext) map[string]string {
		v := contestsViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "best": fmtCount(v.best)}
	}},
	{state: contestsSoleBest, when: func(rc *reportContext) bool {
		v := contestsViewFor(rc)
		return v.ok && v.best > 0 && v.topCount == 1 && v.second == 0
	}, tpl: "本期最高 AC 是 {best} 题，其他场次还没有 AC 入账。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"best": fmtCount(contestsViewFor(rc).best)}
	}},
	{state: contestsDominant, when: func(rc *reportContext) bool {
		v := contestsViewFor(rc)
		return v.ok && v.best > 0 && v.topCount == 1 && v.second > 0 && v.best >= 2*v.second
	}, tpl: "本期最高 AC 达到 {best} 题，是第二名的两倍以上，赛场表现很抢眼。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"best": fmtCount(contestsViewFor(rc).best)}
	}},
	{state: contestsLead, when: func(rc *reportContext) bool {
		v := contestsViewFor(rc)
		return v.ok && v.best > 0 && v.topCount == 1
	}, tpl: "赛场上你追我赶，最高 AC {best} 题，第二名也有 {second} 题。", vars: func(rc *reportContext) map[string]string {
		v := contestsViewFor(rc)
		return map[string]string{"best": fmtCount(v.best), "second": fmtCount(v.second)}
	}},
}

func commentContests(rc *reportContext) string {
	return sectionComment(contestsRules, rc, contestsFallback)
}
