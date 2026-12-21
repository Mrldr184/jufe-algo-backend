package app

// ── 16. admin_classes · 行政班 / 17. elective_classes · 选课班 ──────

type classStandingState string

const (
	classStandingEmpty          classStandingState = "EMPTY"
	classStandingAllZeroMembers classStandingState = "ALL_ZERO_MEMBERS"
	classStandingNoActivity     classStandingState = "NO_ACTIVITY"
	classStandingNoAC           classStandingState = "NO_AC"
	classStandingSingleClass    classStandingState = "SINGLE_CLASS"
	classStandingTopTie         classStandingState = "TOP_TIE"
	classStandingSoleLeader     classStandingState = "SOLE_LEADER"
	classStandingDominant       classStandingState = "DOMINANT"
	classStandingLead           classStandingState = "LEAD"
)

var classStandingStates = []classStandingState{classStandingEmpty, classStandingAllZeroMembers, classStandingNoActivity, classStandingNoAC, classStandingSingleClass, classStandingTopTie, classStandingSoleLeader, classStandingDominant, classStandingLead}

const (
	adminClassesFallback    = "行政班出现暂未覆盖的数据组合，先以表内数字为准。"
	electiveClassesFallback = "选课班出现暂未覆盖的数据组合，先以表内数字为准。"
)

func classStandingView(rows []OJDReportClass) groupStandingsView {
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

func adminClassesViewFor(rc *reportContext) groupStandingsView {
	return classStandingView(classesOfType(rc.facts.Classes, classTypeAdmin))
}

func electiveClassesViewFor(rc *reportContext) groupStandingsView {
	return classStandingView(classesOfType(rc.facts.Classes, classTypeElective))
}

type classStandingCopy struct {
	label    string
	fallback string
	view     func(*reportContext) groupStandingsView
}

func classStandingRules(c classStandingCopy) []commentRule[classStandingState] {
	return []commentRule[classStandingState]{
		{state: classStandingEmpty, when: func(rc *reportContext) bool { v := c.view(rc); return v.ok && v.n == 0 },
			tpl: "目前没有进行中的" + c.label + "，" + c.label + "表现先留白，等第一间教室亮灯。"},
		{state: classStandingAllZeroMembers, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.n > 0 && v.allZeroMembers
		}, tpl: "目前 {n} 个进行中的" + c.label + "都还没有可统计成员，" + c.label + "表现先安静着。", vars: func(rc *reportContext) map[string]string {
			return map[string]string{"n": fmtCount(int64(c.view(rc).n))}
		}},
		{state: classStandingNoActivity, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.n > 0 && !v.allZeroMembers && v.sumSubmits == 0
		}, tpl: "本期各" + c.label + "都还没有提交，" + c.label + "表现暂时没有动静，等第一声键盘响起。"},
		{state: classStandingNoAC, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.n > 0 && v.sumSubmits > 0 && v.top == 0
		}, tpl: "本期已经有" + c.label + "动起来了，但还没有 AC，" + c.label + "榜单在等第一份通过。"},
		{state: classStandingSingleClass, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.n == 1 && v.top > 0
		}, tpl: "在列仅 1 个" + c.label + "，{top} 个去重 AC 题次、{submits} 次提交。", vars: func(rc *reportContext) map[string]string {
			v := c.view(rc)
			return map[string]string{"top": fmtCount(v.top), "submits": fmtCount(v.sumSubmits)}
		}},
		{state: classStandingTopTie, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.top > 0 && v.topCount >= 2
		}, tpl: "{tieCount} 个" + c.label + "并列领先，各 {top} 个去重 AC 题次，咬得很紧。", vars: func(rc *reportContext) map[string]string {
			v := c.view(rc)
			return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
		}},
		{state: classStandingSoleLeader, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.top > 0 && v.topCount == 1 && v.second == 0
		}, tpl: "榜首" + c.label + "拿下 {top} 个去重 AC 题次，其他" + c.label + "还没有 AC 入账。", vars: func(rc *reportContext) map[string]string {
			return map[string]string{"top": fmtCount(c.view(rc).top)}
		}},
		{state: classStandingDominant, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.top > 0 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
		}, tpl: "榜首" + c.label + "拿下 {top} 个去重 AC 题次，是第二名的两倍以上，领先明显。", vars: func(rc *reportContext) map[string]string {
			return map[string]string{"top": fmtCount(c.view(rc).top)}
		}},
		{state: classStandingLead, when: func(rc *reportContext) bool {
			v := c.view(rc)
			return v.ok && v.top > 0 && v.topCount == 1
		}, tpl: "共 {n} 个" + c.label + "你追我赶，榜首拿下 {top} 个去重 AC 题次。", vars: func(rc *reportContext) map[string]string {
			v := c.view(rc)
			return map[string]string{"n": fmtCount(int64(v.n)), "top": fmtCount(v.top)}
		}},
	}
}

var adminClassesRules = classStandingRules(classStandingCopy{label: "行政班", fallback: adminClassesFallback, view: adminClassesViewFor})

var electiveClassesRules = classStandingRules(classStandingCopy{label: "选课班", fallback: electiveClassesFallback, view: electiveClassesViewFor})

func commentAdminClasses(rc *reportContext) string {
	return sectionComment(adminClassesRules, rc, adminClassesFallback)
}

func commentElectiveClasses(rc *reportContext) string {
	return sectionComment(electiveClassesRules, rc, electiveClassesFallback)
}
