package app

// ── 29. organization · 组织与名单概况 ────────────────────────────────

type organizationState string

const (
	organizationEmptyOrg                  organizationState = "EMPTY_ORG"
	organizationNoActiveClassesRoster     organizationState = "NO_ACTIVE_CLASSES_ROSTER"
	organizationNoActiveClassesUnassigned organizationState = "NO_ACTIVE_CLASSES_UNASSIGNED"
	organizationNoActiveClassesOther      organizationState = "NO_ACTIVE_CLASSES_OTHER"
	organizationRosterEmpty               organizationState = "ROSTER_EMPTY"
	organizationImportFailures            organizationState = "IMPORT_FAILURES"
	organizationUnassigned                organizationState = "UNASSIGNED"
	organizationNoClaims                  organizationState = "NO_CLAIMS"
	organizationAllClaimed                organizationState = "ALL_CLAIMED"
	organizationPartialClaims             organizationState = "PARTIAL_CLAIMS"
)

var organizationStates = []organizationState{organizationEmptyOrg, organizationNoActiveClassesRoster, organizationNoActiveClassesUnassigned, organizationNoActiveClassesOther, organizationRosterEmpty, organizationImportFailures, organizationUnassigned, organizationNoClaims, organizationAllClaimed, organizationPartialClaims}

const organizationFallback = "组织与名单概况出现暂未覆盖的数据组合，先以栏内数字为准。"

type organizationView struct {
	ok                   bool
	classesActive        int64
	classesCreated       int64
	membersWithoutClass  int64
	rosterStudents       int64
	rosterClaimed        int64
	rosterUnclaimed      int64
	rosterImports        int64
	rosterImportFailures int64
}

func organizationViewFor(rc *reportContext) organizationView {
	d := rc.facts.Org
	values := []int64{d.ClassesActive, d.ClassesCreated, d.MembersWithoutClass, d.RosterStudents, d.RosterClaimed, d.RosterUnclaimed, d.RosterImports, d.RosterImportFailures}
	ok := allNonNegative(values) && d.RosterClaimed+d.RosterUnclaimed == d.RosterStudents
	return organizationView{ok: ok, classesActive: d.ClassesActive, classesCreated: d.ClassesCreated, membersWithoutClass: d.MembersWithoutClass, rosterStudents: d.RosterStudents, rosterClaimed: d.RosterClaimed, rosterUnclaimed: d.RosterUnclaimed, rosterImports: d.RosterImports, rosterImportFailures: d.RosterImportFailures}
}

func (v organizationView) allZero() bool {
	return v.classesActive == 0 && v.classesCreated == 0 && v.membersWithoutClass == 0 && v.rosterStudents == 0 && v.rosterClaimed == 0 && v.rosterUnclaimed == 0 && v.rosterImports == 0 && v.rosterImportFailures == 0
}

var organizationRules = []commentRule[organizationState]{
	{state: organizationEmptyOrg, when: func(rc *reportContext) bool { v := organizationViewFor(rc); return v.ok && v.allZero() }, tpl: "目前还没有班级和名单，组织概况先留白，等第一批班级建起来。"},
	{state: organizationNoActiveClassesRoster, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive == 0 && v.rosterStudents > 0
	}, tpl: "目前还没有进行中的班级，名单里已有 {roster} 位同学，等分班把大家接进来。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"roster": fmtCount(organizationViewFor(rc).rosterStudents)}
	}},
	{state: organizationNoActiveClassesUnassigned, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive == 0 && v.rosterStudents == 0 && v.membersWithoutClass > 0
	}, tpl: "目前还没有进行中的班级，{uncl} 位成员的班级归属还空着，等分班落定。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"uncl": fmtCount(organizationViewFor(rc).membersWithoutClass)}
	}},
	{state: organizationNoActiveClassesOther, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive == 0 && v.rosterStudents == 0 && v.membersWithoutClass == 0
	}, tpl: "目前还没有进行中的班级，组织概况里其他数字先静静候场，等下一次开班。"},
	{state: organizationRosterEmpty, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents == 0
	}, tpl: "目前有 {active} 个班级在列，名单还没有导入，等名单到齐再来点名。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"active": fmtCount(organizationViewFor(rc).classesActive)}
	}},
	{state: organizationImportFailures, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents > 0 && v.rosterImportFailures > 0
	}, tpl: "本期名单导入失败 {failures} 次，名单里已有 {roster} 位同学，下次补齐。", vars: func(rc *reportContext) map[string]string {
		v := organizationViewFor(rc)
		return map[string]string{"failures": fmtCount(v.rosterImportFailures), "roster": fmtCount(v.rosterStudents)}
	}},
	{state: organizationUnassigned, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents > 0 && v.rosterImportFailures == 0 && v.membersWithoutClass > 0
	}, tpl: "目前有 {uncl} 位成员还没有班级归属，{active} 个班级照常运转。", vars: func(rc *reportContext) map[string]string {
		v := organizationViewFor(rc)
		return map[string]string{"uncl": fmtCount(v.membersWithoutClass), "active": fmtCount(v.classesActive)}
	}},
	{state: organizationNoClaims, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents > 0 && v.rosterImportFailures == 0 && v.membersWithoutClass == 0 && v.rosterClaimed == 0
	}, tpl: "名单里 {roster} 位同学还没有人认领，{active} 个班级先等着大家报到。", vars: func(rc *reportContext) map[string]string {
		v := organizationViewFor(rc)
		return map[string]string{"roster": fmtCount(v.rosterStudents), "active": fmtCount(v.classesActive)}
	}},
	{state: organizationAllClaimed, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents > 0 && v.rosterImportFailures == 0 && v.membersWithoutClass == 0 && v.rosterClaimed > 0 && v.rosterUnclaimed == 0
	}, tpl: "名单里 {roster} 位同学全认领完毕，{active} 个班级齐整，阵容很有精神。", vars: func(rc *reportContext) map[string]string {
		v := organizationViewFor(rc)
		return map[string]string{"roster": fmtCount(v.rosterStudents), "active": fmtCount(v.classesActive)}
	}},
	{state: organizationPartialClaims, when: func(rc *reportContext) bool {
		v := organizationViewFor(rc)
		return v.ok && v.classesActive > 0 && v.rosterStudents > 0 && v.rosterImportFailures == 0 && v.membersWithoutClass == 0 && v.rosterClaimed > 0 && v.rosterUnclaimed > 0
	}, tpl: "名单里 {claimed} 位已认领，还有 {unclaimed} 位在等，班级队伍慢慢齐起来。", vars: func(rc *reportContext) map[string]string {
		v := organizationViewFor(rc)
		return map[string]string{"claimed": fmtCount(v.rosterClaimed), "unclaimed": fmtCount(v.rosterUnclaimed)}
	}},
}

func commentOrganization(rc *reportContext) string {
	return sectionComment(organizationRules, rc, organizationFallback)
}

// ── 30. oj_bindings · 平台绑定覆盖 ──────────────────────────────────

type ojBindingsState string

const (
	ojBindingsNoEligible     ojBindingsState = "NO_ELIGIBLE"
	ojBindingsNoBindings     ojBindingsState = "NO_BINDINGS"
	ojBindingsSinglePlatform ojBindingsState = "SINGLE_PLATFORM"
	ojBindingsTopTie         ojBindingsState = "TOP_TIE"
	ojBindingsDominant       ojBindingsState = "DOMINANT"
	ojBindingsLead           ojBindingsState = "LEAD"
)

var ojBindingsStates = []ojBindingsState{ojBindingsNoEligible, ojBindingsNoBindings, ojBindingsSinglePlatform, ojBindingsTopTie, ojBindingsDominant, ojBindingsLead}

const ojBindingsFallback = "平台绑定覆盖出现暂未覆盖的数据组合，先以表内数字为准。"

var ojBindingPlatformOrder = []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}

type ojBindingsView struct {
	ok        bool
	eligible  int64
	values    []int64
	positive  int
	singleIdx int
	top       int64
	topCount  int
	topIdx    int
	second    int64
}

func ojBindingsViewFor(rc *reportContext) ojBindingsView {
	byPlatform := make(map[string]int64, len(rc.facts.OJIState.Bindings))
	for _, binding := range rc.facts.OJIState.Bindings {
		byPlatform[binding.Platform] = binding.BoundMembers
	}
	values := make([]int64, 0, len(ojBindingPlatformOrder))
	ok := rc.facts.IAM.EligibleMembers >= 0
	for _, platform := range ojBindingPlatformOrder {
		bound := byPlatform[platform]
		if bound < 0 {
			ok = false
		}
		values = append(values, bound)
	}
	top, topCount, second := topStats(values)
	view := ojBindingsView{ok: ok, eligible: rc.facts.IAM.EligibleMembers, values: values, top: top, topCount: topCount, topIdx: topIndex(values), second: second}
	for i, bound := range values {
		if bound > 0 {
			view.positive++
			view.singleIdx = i
		}
	}
	return view
}

var ojBindingsRules = []commentRule[ojBindingsState]{
	{state: ojBindingsNoEligible, when: func(rc *reportContext) bool { v := ojBindingsViewFor(rc); return v.ok && v.eligible == 0 }, tpl: "目前还没有可统计成员，平台绑定覆盖先留白，等新成员加入后再来点亮。"},
	{state: ojBindingsNoBindings, when: func(rc *reportContext) bool {
		v := ojBindingsViewFor(rc)
		return v.ok && v.eligible > 0 && v.positive == 0
	}, tpl: "目前还没有成员绑定平台，六个平台都在等第一位同学。"},
	{state: ojBindingsSinglePlatform, when: func(rc *reportContext) bool {
		v := ojBindingsViewFor(rc)
		return v.ok && v.eligible > 0 && v.positive == 1
	}, tpl: "只有 {platform} 有绑定，{top} 位同学已连上，其他平台还在等。", vars: func(rc *reportContext) map[string]string {
		v := ojBindingsViewFor(rc)
		return map[string]string{"platform": platformLabel(ojBindingPlatformOrder[v.singleIdx]), "top": fmtCount(v.top)}
	}},
	{state: ojBindingsTopTie, when: func(rc *reportContext) bool {
		v := ojBindingsViewFor(rc)
		return v.ok && v.eligible > 0 && v.positive >= 2 && v.topCount >= 2
	}, tpl: "{tieCount} 个平台绑定人数并列最多，各有 {top} 位成员，口味很分散。", vars: func(rc *reportContext) map[string]string {
		v := ojBindingsViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: ojBindingsDominant, when: func(rc *reportContext) bool {
		v := ojBindingsViewFor(rc)
		return v.ok && v.eligible > 0 && v.positive >= 2 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
	}, tpl: "{platform}是绑定大户，{top} 位成员已连上，是第二名的两倍以上。", vars: func(rc *reportContext) map[string]string {
		v := ojBindingsViewFor(rc)
		return map[string]string{"platform": platformLabel(ojBindingPlatformOrder[v.topIdx]), "top": fmtCount(v.top)}
	}},
	{state: ojBindingsLead, when: func(rc *reportContext) bool {
		v := ojBindingsViewFor(rc)
		return v.ok && v.eligible > 0 && v.positive >= 2 && v.topCount == 1
	}, tpl: "{platform}最受欢迎，{top} 位成员已连上，覆盖率 {share}。", vars: func(rc *reportContext) map[string]string {
		v := ojBindingsViewFor(rc)
		return map[string]string{"platform": platformLabel(ojBindingPlatformOrder[v.topIdx]), "top": fmtCount(v.top), "share": fmtPct(v.top, v.eligible)}
	}},
}

func commentOJIBindings(rc *reportContext) string {
	return sectionComment(ojBindingsRules, rc, ojBindingsFallback)
}
