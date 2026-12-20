package app

import "math"

// ── 1. overview · 总览 ──────────────────────────────────────────────

type overviewState string

const (
	overviewNoEligibleMembers  overviewState = "NO_ELIGIBLE_MEMBERS"
	overviewBothQuiet          overviewState = "BOTH_QUIET"
	overviewQuietAfterActivity overviewState = "QUIET_AFTER_ACTIVITY"
	overviewFirstActivity      overviewState = "FIRST_ACTIVITY"
	overviewLowSample          overviewState = "LOW_SAMPLE"
	overviewSurge              overviewState = "SURGE"
	overviewDip                overviewState = "DIP"
	overviewFlat               overviewState = "FLAT"
	overviewSteady             overviewState = "STEADY"
)

var overviewStates = []overviewState{overviewNoEligibleMembers, overviewBothQuiet, overviewQuietAfterActivity, overviewFirstActivity, overviewLowSample, overviewSurge, overviewDip, overviewFlat, overviewSteady}

const overviewFallback = "总览出现暂未覆盖的数据组合，先以栏内数字为准。"

func overviewSubmitsMetric(rc *reportContext) ReportMetric {
	return countMetric("submits", "提交次数", rc.facts.OJD.Submits, rc.facts.PrevOJD.Submits)
}

func overviewComparable(rc *reportContext) bool {
	return rc.facts.IAM.EligibleMembers > 0 && rc.facts.OJD.Submits >= 10 && rc.facts.PrevOJD.Submits > 0
}

func overviewDeltaPercent(rc *reportContext) *float64 {
	if !overviewComparable(rc) {
		return nil
	}
	return overviewSubmitsMetric(rc).DeltaPercent
}

func overviewDeltaAbsolute(rc *reportContext) *float64 {
	if !overviewComparable(rc) {
		return nil
	}
	return overviewSubmitsMetric(rc).DeltaAbsolute
}

func overviewDeltaMagnitude(rc *reportContext) string {
	m := overviewSubmitsMetric(rc)
	if m.DeltaAbsolute == nil {
		return ""
	}
	return fmtCount(int64(math.Round(math.Abs(*m.DeltaAbsolute))))
}

func overviewSubmitsVars(rc *reportContext) map[string]string {
	return map[string]string{"submits": fmtCount(rc.facts.OJD.Submits)}
}

func overviewChangeVars(rc *reportContext) map[string]string {
	return map[string]string{"submits": fmtCount(rc.facts.OJD.Submits), "deltaAbs": overviewDeltaMagnitude(rc)}
}

var overviewRules = []commentRule[overviewState]{
	{state: overviewNoEligibleMembers, when: func(rc *reportContext) bool { return rc.facts.IAM.EligibleMembers == 0 }, tpl: "目前还没有可统计成员，总览先留白，等第一批同学加入后再来填满。"},
	{state: overviewBothQuiet, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 0 && rc.facts.OJD.Submits == 0 && rc.facts.PrevOJD.Submits == 0
	}, tpl: "两个周期都还没有提交，总览先安静着，等第一声键盘响起。"},
	{state: overviewQuietAfterActivity, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 0 && rc.facts.OJD.Submits == 0 && rc.facts.PrevOJD.Submits > 0
	}, tpl: "本期还没有提交，上期还有 {prevSubmits} 次，等下一期再把热度接上。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"prevSubmits": fmtCount(rc.facts.PrevOJD.Submits)}
	}},
	{state: overviewFirstActivity, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 0 && rc.facts.OJD.Submits > 0 && rc.facts.PrevOJD.Submits == 0
	}, tpl: "本期提交 {submits} 次，上期还没有记录，总览第一次有了热度。", vars: overviewSubmitsVars},
	{state: overviewLowSample, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 0 && rc.facts.OJD.Submits > 0 && rc.facts.OJD.Submits < 10 && rc.facts.PrevOJD.Submits > 0
	}, tpl: "本期只有 {submits} 次提交，规模还小，先记住这份起步的热度。", vars: overviewSubmitsVars},
	{state: overviewSurge, when: func(rc *reportContext) bool {
		p := overviewDeltaPercent(rc)
		return p != nil && *p >= 20.0
	}, tpl: "本期提交 {submits} 次，比上期多了 {deltaAbs} 次，提交热度明显升温。", vars: overviewChangeVars},
	{state: overviewDip, when: func(rc *reportContext) bool {
		p := overviewDeltaPercent(rc)
		return p != nil && *p <= -20.0
	}, tpl: "本期提交 {submits} 次，比上期少了 {deltaAbs} 次，提交热度有所回落。", vars: overviewChangeVars},
	{state: overviewFlat, when: func(rc *reportContext) bool {
		p, d := overviewDeltaPercent(rc), overviewDeltaAbsolute(rc)
		return p != nil && *p > -20.0 && *p < 20.0 && d != nil && *d == 0
	}, tpl: "本期提交 {submits} 次，与上期分毫不差，节奏稳稳的。", vars: overviewSubmitsVars},
	{state: overviewSteady, when: func(rc *reportContext) bool {
		p, d := overviewDeltaPercent(rc), overviewDeltaAbsolute(rc)
		return p != nil && *p > -20.0 && *p < 20.0 && d != nil && *d != 0
	}, tpl: "本期提交 {submits} 次，与上期大致相当，热度保持平稳。", vars: overviewSubmitsVars},
}

func commentOverview(rc *reportContext) string {
	return sectionComment(overviewRules, rc, overviewFallback)
}

// ── 2. member_scope · 成员范围 ──────────────────────────────────────

type memberScopeState string

const (
	memberScopeNoAccounts   memberScopeState = "NO_ACCOUNTS"
	memberScopeNoEligible   memberScopeState = "NO_ELIGIBLE"
	memberScopeSingleActive memberScopeState = "SINGLE_ACTIVE"
	memberScopeSingleIdle   memberScopeState = "SINGLE_IDLE"
	memberScopeAllZero      memberScopeState = "ALL_ZERO"
	memberScopeAllActive    memberScopeState = "ALL_ACTIVE"
	memberScopePartial      memberScopeState = "PARTIAL"
)

var memberScopeStates = []memberScopeState{memberScopeNoAccounts, memberScopeNoEligible, memberScopeSingleActive, memberScopeSingleIdle, memberScopeAllZero, memberScopeAllActive, memberScopePartial}

const memberScopeFallback = "成员范围出现暂未覆盖的数据组合，先以栏内数字为准。"

var memberScopeRules = []commentRule[memberScopeState]{
	{state: memberScopeNoAccounts, when: func(rc *reportContext) bool { return rc.facts.IAM.AccountsTotal == 0 }, tpl: "平台还没有账号，成员范围先留白，等第一批成员加入后再来盘点。"},
	{state: memberScopeNoEligible, when: func(rc *reportContext) bool {
		return rc.facts.IAM.AccountsTotal > 0 && rc.facts.IAM.EligibleMembers == 0
	}, tpl: "现有 {accounts} 个账号，但还没有可统计成员，等名单整理好再来盘点。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"accounts": fmtCount(rc.facts.IAM.AccountsTotal)}
	}},
	{state: memberScopeSingleActive, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers == 1 && rc.facts.OJD.ActiveMembers == 1
	}, tpl: "目前只有 1 位可统计成员，本期已经提交，先点亮一盏灯。"},
	{state: memberScopeSingleIdle, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers == 1 && rc.facts.OJD.ActiveMembers == 0
	}, tpl: "目前只有 1 位可统计成员，本期还没提交，等下一次点亮。"},
	{state: memberScopeAllZero, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 1 && rc.facts.OJD.ActiveMembers == 0
	}, tpl: "本期 {eligible} 位可统计成员都还没有提交，成员区先安静着。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"eligible": fmtCount(rc.facts.IAM.EligibleMembers)}
	}},
	{state: memberScopeAllActive, when: func(rc *reportContext) bool {
		return rc.facts.IAM.EligibleMembers > 1 && rc.facts.OJD.ActiveMembers == rc.facts.IAM.EligibleMembers
	}, tpl: "本期 {eligible} 位可统计成员都有提交，出勤整整齐齐，一个都没落下。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"eligible": fmtCount(rc.facts.IAM.EligibleMembers)}
	}},
	{state: memberScopePartial, when: func(rc *reportContext) bool {
		eligible, active := rc.facts.IAM.EligibleMembers, rc.facts.OJD.ActiveMembers
		return eligible > 1 && active > 0 && active < eligible
	}, tpl: "{eligible} 位可统计成员里，{active} 位已提交，{zero} 位暂未现身。", vars: func(rc *reportContext) map[string]string {
		eligible, active := rc.facts.IAM.EligibleMembers, rc.facts.OJD.ActiveMembers
		return map[string]string{"eligible": fmtCount(eligible), "active": fmtCount(active), "zero": fmtCount(eligible - active)}
	}},
}

func commentMemberScope(rc *reportContext) string {
	return sectionComment(memberScopeRules, rc, memberScopeFallback)
}

// ── 3. account_roles · 账号角色分布 ────────────────────────────────

type accountRolesState string

const (
	accountRolesEmpty     accountRolesState = "EMPTY"
	accountRolesLowVolume accountRolesState = "LOW_VOLUME"
	accountRolesTieTop    accountRolesState = "TIE_TOP"
	accountRolesDominant  accountRolesState = "DOMINANT"
	accountRolesLead      accountRolesState = "LEAD"
)

var accountRolesStates = []accountRolesState{accountRolesEmpty, accountRolesLowVolume, accountRolesTieTop, accountRolesDominant, accountRolesLead}

const accountRolesFallback = "账号角色分布出现暂未覆盖的数据组合，先以栏内数字为准。"

type accountRolesView struct {
	ok       bool
	total    int64
	top      int64
	topCount int
	topRole  string
}

var accountRoleLabels = []string{"学生", "助教", "管理员", "教师"}

func accountRolesViewFor(rc *reportContext) accountRolesView {
	iam := rc.facts.IAM
	values := []int64{iam.RoleStudent, iam.RoleAssistant, iam.RoleAdmin, iam.RoleTeacher}
	top, topCount, _ := topStats(values)
	view := accountRolesView{ok: allNonNegative(values), total: sumInts(values), top: top, topCount: topCount}
	if view.ok && topCount == 1 {
		view.topRole = accountRoleLabels[topIndex(values)]
	}
	return view
}

var accountRolesRules = []commentRule[accountRolesState]{
	{state: accountRolesEmpty, when: func(rc *reportContext) bool { v := accountRolesViewFor(rc); return v.ok && v.total == 0 }, tpl: "暂时没有可展示的账号，角色分布先留白，等新成员加入后再来盘点。"},
	{state: accountRolesLowVolume, when: func(rc *reportContext) bool { v := accountRolesViewFor(rc); return v.ok && v.total > 0 && v.total < 3 }, tpl: "目前能看到 {total} 个账号，角色分布还是刚起步的模样。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"total": fmtCount(accountRolesViewFor(rc).total)}
	}},
	{state: accountRolesTieTop, when: func(rc *reportContext) bool {
		v := accountRolesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount >= 2
	}, tpl: "{tieCount} 种角色并列最多，各有 {top} 个账号，阵容很均衡。", vars: func(rc *reportContext) map[string]string {
		v := accountRolesViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: accountRolesDominant, when: func(rc *reportContext) bool {
		v := accountRolesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.top*2 > v.total
	}, tpl: "{topRole}最多，有 {top} 个，占了 {share}，是账号里的绝对主力。", vars: func(rc *reportContext) map[string]string {
		v := accountRolesViewFor(rc)
		return map[string]string{"topRole": v.topRole, "top": fmtCount(v.top), "share": fmtPct(v.top, v.total)}
	}},
	{state: accountRolesLead, when: func(rc *reportContext) bool {
		v := accountRolesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.top*2 <= v.total
	}, tpl: "{topRole}最多，有 {top} 个，占了 {share}，其他角色也各有位置。", vars: func(rc *reportContext) map[string]string {
		v := accountRolesViewFor(rc)
		return map[string]string{"topRole": v.topRole, "top": fmtCount(v.top), "share": fmtPct(v.top, v.total)}
	}},
}

func commentAccountRoles(rc *reportContext) string {
	return sectionComment(accountRolesRules, rc, accountRolesFallback)
}

// ── 4. daily_activity · 每日活跃趋势 ────────────────────────────────

type dailyActivityState string

const (
	dailyActivityEmpty        dailyActivityState = "EMPTY"
	dailyActivityOneDay       dailyActivityState = "ONE_DAY"
	dailyActivityPeakTie      dailyActivityState = "PEAK_TIE"
	dailyActivityPeakDominant dailyActivityState = "PEAK_DOMINANT"
	dailyActivityAllDays      dailyActivityState = "ALL_DAYS"
	dailyActivitySpread       dailyActivityState = "SPREAD"
)

var dailyActivityStates = []dailyActivityState{dailyActivityEmpty, dailyActivityOneDay, dailyActivityPeakTie, dailyActivityPeakDominant, dailyActivityAllDays, dailyActivitySpread}

const dailyActivityFallback = "每日活跃趋势出现暂未覆盖的数据组合，先以图形和表内数字为准。"

type dailyActivityView struct {
	ok         bool
	submits    int64
	activeDays int
	totalDays  int
	peak       int64
	peakCount  int
	peakDay    string
}

func shortMonthDay(date string) string {
	if len(date) >= 10 {
		return date[5:10]
	}
	return date
}

func dailyActivityViewFor(rc *reportContext) dailyActivityView {
	series := fillDailySeries(rc.window, rc.facts.OJD.Daily)
	values := make([]int64, 0, len(series))
	view := dailyActivityView{submits: rc.facts.OJD.Submits, totalDays: len(series)}
	nonNegative := rc.facts.OJD.Submits >= 0
	for _, point := range series {
		if point.Submits < 0 {
			nonNegative = false
		}
		values = append(values, point.Submits)
		if point.Submits > 0 {
			view.activeDays++
		}
	}
	top, count, _ := topStats(values)
	view.peak, view.peakCount = top, count
	view.ok = nonNegative && sumInts(values) == view.submits
	if count == 1 {
		for _, point := range series {
			if point.Submits == top {
				view.peakDay = shortMonthDay(point.Date)
				break
			}
		}
	}
	return view
}

func dailyActivityShare(rc *reportContext) string {
	v := dailyActivityViewFor(rc)
	return fmtPct(v.peak, v.submits)
}

var dailyActivityRules = []commentRule[dailyActivityState]{
	{state: dailyActivityEmpty, when: func(rc *reportContext) bool { v := dailyActivityViewFor(rc); return v.ok && v.submits == 0 }, tpl: "本期还没有提交，日趋势先是一条安静的地平线，等下一位同学来点亮。"},
	{state: dailyActivityOneDay, when: func(rc *reportContext) bool { v := dailyActivityViewFor(rc); return v.ok && v.activeDays == 1 }, tpl: "全期只有 {peakDay} 一天有提交，共 {submits} 次，热度都聚在这一天。", vars: func(rc *reportContext) map[string]string {
		v := dailyActivityViewFor(rc)
		return map[string]string{"peakDay": v.peakDay, "submits": fmtCount(v.submits)}
	}},
	{state: dailyActivityPeakTie, when: func(rc *reportContext) bool {
		v := dailyActivityViewFor(rc)
		return v.ok && v.activeDays > 1 && v.peakCount >= 2
	}, tpl: "本期有 {tieCount} 天并列最热闹，各有 {peak} 次提交，节奏很均匀。", vars: func(rc *reportContext) map[string]string {
		v := dailyActivityViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.peakCount)), "peak": fmtCount(v.peak)}
	}},
	{state: dailyActivityPeakDominant, when: func(rc *reportContext) bool {
		v := dailyActivityViewFor(rc)
		return v.ok && v.peakCount == 1 && v.peak*2 > v.submits
	}, tpl: "{peakDay} 一天贡献 {peak} 次提交，占全期 {share}，热度最集中。", vars: func(rc *reportContext) map[string]string {
		v := dailyActivityViewFor(rc)
		return map[string]string{"peakDay": v.peakDay, "peak": fmtCount(v.peak), "share": fmtPct(v.peak, v.submits)}
	}},
	{state: dailyActivityAllDays, when: func(rc *reportContext) bool {
		v := dailyActivityViewFor(rc)
		return v.ok && v.peakCount == 1 && v.peak*2 <= v.submits && v.activeDays == v.totalDays
	}, tpl: "本期 {totalDays} 天每天都有提交，{peakDay} 最热闹，有 {peak} 次。", vars: func(rc *reportContext) map[string]string {
		v := dailyActivityViewFor(rc)
		return map[string]string{"totalDays": fmtCount(int64(v.totalDays)), "peakDay": v.peakDay, "peak": fmtCount(v.peak)}
	}},
	{state: dailyActivitySpread, when: func(rc *reportContext) bool {
		v := dailyActivityViewFor(rc)
		return v.ok && v.peakCount == 1 && v.peak*2 <= v.submits && v.activeDays < v.totalDays
	}, tpl: "本期有 {activeDays} 天留下提交，{peakDay} 最热闹，有 {peak} 次。", vars: func(rc *reportContext) map[string]string {
		v := dailyActivityViewFor(rc)
		return map[string]string{"activeDays": fmtCount(int64(v.activeDays)), "peakDay": v.peakDay, "peak": fmtCount(v.peak)}
	}},
}

func commentDailyActivity(rc *reportContext) string {
	return sectionComment(dailyActivityRules, rc, dailyActivityFallback)
}
