package app

// ── 19. team_activity · 团队动态 ────────────────────────────────────

type teamActivityState string

const (
	teamActivityNoTeamsQuiet        teamActivityState = "NO_TEAMS_QUIET"
	teamActivityActiveTeamsQuiet    teamActivityState = "ACTIVE_TEAMS_QUIET"
	teamActivityNewTeamsJoined      teamActivityState = "NEW_TEAMS_JOINED"
	teamActivityNewTeamsQuiet       teamActivityState = "NEW_TEAMS_QUIET"
	teamActivityJoinOnly            teamActivityState = "JOIN_ONLY"
	teamActivityApplicationsCreated teamActivityState = "APPLICATIONS_CREATED"
	teamActivityApprovedOnly        teamActivityState = "APPROVED_ONLY"
)

var teamActivityStates = []teamActivityState{teamActivityNoTeamsQuiet, teamActivityActiveTeamsQuiet, teamActivityNewTeamsJoined, teamActivityNewTeamsQuiet, teamActivityJoinOnly, teamActivityApplicationsCreated, teamActivityApprovedOnly}

const teamActivityFallback = "团队动态出现暂未覆盖的数据组合，先以栏内数字为准。"

type teamActivityView struct {
	ok           bool
	teamsActive  int64
	teamsCreated int64
	joined       int64
	appsCreated  int64
	appsApproved int64
	curSum       int64
}

func teamActivityViewFor(rc *reportContext) teamActivityView {
	cur := rc.facts.Team
	values := []int64{cur.TeamsActive, cur.TeamsCreated, cur.MembersJoined, cur.ApplicationsCreated, cur.ApplicationsApproved}
	curSum := cur.TeamsCreated + cur.MembersJoined + cur.ApplicationsCreated + cur.ApplicationsApproved
	// Team rows and the team activity counter share the ACTIVE-team snapshot.
	ok := allNonNegative(values) && cur.TeamsActive == int64(len(rc.facts.Teams))
	return teamActivityView{ok: ok, teamsActive: cur.TeamsActive, teamsCreated: cur.TeamsCreated, joined: cur.MembersJoined, appsCreated: cur.ApplicationsCreated, appsApproved: cur.ApplicationsApproved, curSum: curSum}
}

var teamActivityRules = []commentRule[teamActivityState]{
	{state: teamActivityNoTeamsQuiet, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive == 0 && v.curSum == 0
	}, tpl: "目前没有进行中的团队，本期也没有新的组队动静，等第一支队伍出现。"},
	{state: teamActivityActiveTeamsQuiet, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.curSum == 0
	}, tpl: "目前有 {active} 支团队在列，本期没有新建、入队或申请，日子过得安稳。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"active": fmtCount(teamActivityViewFor(rc).teamsActive)}
	}},
	{state: teamActivityNewTeamsJoined, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.teamsCreated > 0 && v.joined > 0
	}, tpl: "本期新成立 {teams} 支团队，{joined} 位成员加入，组队气氛热起来了。", vars: func(rc *reportContext) map[string]string {
		v := teamActivityViewFor(rc)
		return map[string]string{"teams": fmtCount(v.teamsCreated), "joined": fmtCount(v.joined)}
	}},
	{state: teamActivityNewTeamsQuiet, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.teamsCreated > 0 && v.joined == 0
	}, tpl: "本期新成立 {teams} 支团队，新成员还没入队，队伍刚刚起步。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"teams": fmtCount(teamActivityViewFor(rc).teamsCreated)}
	}},
	{state: teamActivityJoinOnly, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.teamsCreated == 0 && v.joined > 0
	}, tpl: "本期没有新团队，但有 {joined} 位成员加入现有队伍，团队在慢慢壮大。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"joined": fmtCount(teamActivityViewFor(rc).joined)}
	}},
	{state: teamActivityApplicationsCreated, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.teamsCreated == 0 && v.joined == 0 && v.appsCreated > 0
	}, tpl: "本期收到 {apps} 份入队申请，团队招新热闹起来了。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"apps": fmtCount(teamActivityViewFor(rc).appsCreated)}
	}},
	{state: teamActivityApprovedOnly, when: func(rc *reportContext) bool {
		v := teamActivityViewFor(rc)
		return v.ok && v.teamsActive > 0 && v.teamsCreated == 0 && v.joined == 0 && v.appsCreated == 0 && v.appsApproved > 0
	}, tpl: "本期通过了 {approved} 份入队申请，团队招新有了新进展。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"approved": fmtCount(teamActivityViewFor(rc).appsApproved)}
	}},
}

func commentTeamActivity(rc *reportContext) string {
	return sectionComment(teamActivityRules, rc, teamActivityFallback)
}

// ── 20. task_overview · 任务概览 ────────────────────────────────────

type taskOverviewState string

const (
	taskOverviewAllQuiet     taskOverviewState = "ALL_QUIET"
	taskOverviewNoDue        taskOverviewState = "NO_DUE"
	taskOverviewNoDueMembers taskOverviewState = "NO_DUE_MEMBERS"
	taskOverviewAllDone      taskOverviewState = "ALL_DONE"
	taskOverviewNoneDone     taskOverviewState = "NONE_DONE"
	taskOverviewInProgress   taskOverviewState = "IN_PROGRESS"
)

var taskOverviewStates = []taskOverviewState{taskOverviewAllQuiet, taskOverviewNoDue, taskOverviewNoDueMembers, taskOverviewAllDone, taskOverviewNoneDone, taskOverviewInProgress}

const taskOverviewFallback = "任务概览出现暂未覆盖的数据组合，先以栏内数字为准。"

type taskOverviewView struct {
	ok                             bool
	created, due, archived, manual int64
	avg                            *float64
	doneSum, totalSum              int64
}

func taskOverviewViewFor(rc *reportContext) taskOverviewView {
	tasks := rc.facts.Tasks
	ok := tasks.TasksCreated >= 0 && tasks.TasksDue >= 0 && tasks.TasksArchived >= 0 && tasks.ManualChecks >= 0
	var doneSum, totalSum int64
	for _, row := range tasks.Due {
		if row.TotalMembers < 0 || row.DoneMembers < 0 || row.DoneMembers > row.TotalMembers {
			ok = false
		}
		if row.TotalMembers > 0 {
			totalSum += row.TotalMembers
			doneSum += row.DoneMembers
		}
	}
	return taskOverviewView{ok: ok, created: tasks.TasksCreated, due: tasks.TasksDue, archived: tasks.TasksArchived, manual: tasks.ManualChecks, avg: percentOrNil(doneSum, totalSum), doneSum: doneSum, totalSum: totalSum}
}

var taskOverviewRules = []commentRule[taskOverviewState]{
	{state: taskOverviewAllQuiet, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.created == 0 && v.due == 0 && v.archived == 0 && v.manual == 0
	}, tpl: "本期没有新建、到期或归档任务，任务区先安静着，等第一项任务上线。"},
	{state: taskOverviewNoDue, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.due == 0
	}, tpl: "本期没有到期任务，任务区先松一口气，其他节奏照常。"},
	{state: taskOverviewNoDueMembers, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.due > 0 && v.avg == nil
	}, tpl: "本期到期的 {due} 项任务都还没有成员参加，完成率暂时先空着。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"due": fmtCount(taskOverviewViewFor(rc).due)}
	}},
	{state: taskOverviewAllDone, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.avg != nil && *v.avg == 100
	}, tpl: "本期有成员的到期任务全部完成，完成率 {avg}，收尾很漂亮。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"avg": fmtPctValue(*taskOverviewViewFor(rc).avg)}
	}},
	{state: taskOverviewNoneDone, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.avg != nil && *v.avg == 0
	}, tpl: "本期有成员的到期任务还没有人完成，第一份答卷还在路上。"},
	{state: taskOverviewInProgress, when: func(rc *reportContext) bool {
		v := taskOverviewViewFor(rc)
		return v.ok && v.avg != nil && *v.avg > 0 && *v.avg < 100
	}, tpl: "到期任务完成 {avg}，{done} 人次交卷，{remaining} 人次还在路上。", vars: func(rc *reportContext) map[string]string {
		v := taskOverviewViewFor(rc)
		return map[string]string{"avg": fmtPctValue(*v.avg), "done": fmtCount(v.doneSum), "remaining": fmtCount(v.totalSum - v.doneSum)}
	}},
}

func commentTaskOverview(rc *reportContext) string {
	return sectionComment(taskOverviewRules, rc, taskOverviewFallback)
}

// ── 21. tasks_due · 本期到期任务 ────────────────────────────────────

type tasksDueState string

const (
	tasksDueEmpty          tasksDueState = "EMPTY"
	tasksDueAllZeroMembers tasksDueState = "ALL_ZERO_MEMBERS"
	tasksDueAllDone        tasksDueState = "ALL_DONE"
	tasksDueNoneDone       tasksDueState = "NONE_DONE"
	tasksDuePartial        tasksDueState = "PARTIAL"
)

var tasksDueStates = []tasksDueState{tasksDueEmpty, tasksDueAllZeroMembers, tasksDueAllDone, tasksDueNoneDone, tasksDuePartial}

const tasksDueFallback = "本期到期任务出现暂未覆盖的数据组合，先以表内数字为准。"

type tasksDueView struct {
	ok         bool
	n          int
	memberRows int
	completed  int
	pending    int
}

func tasksDueViewFor(rc *reportContext) tasksDueView {
	rows := rc.facts.Tasks.Due
	view := tasksDueView{ok: true, n: len(rows)}
	for _, row := range rows {
		if row.TotalMembers < 0 || row.DoneMembers < 0 || row.DoneMembers > row.TotalMembers {
			view.ok = false
		}
		if row.TotalMembers == 0 {
			continue
		}
		view.memberRows++
		if row.DoneMembers == row.TotalMembers {
			view.completed++
		} else {
			view.pending++
		}
	}
	return view
}

var tasksDueRules = []commentRule[tasksDueState]{
	{state: tasksDueEmpty, when: func(rc *reportContext) bool { v := tasksDueViewFor(rc); return v.ok && v.n == 0 }, tpl: "本期没有到期任务，任务区先松一口气，不用赶截止日。"},
	{state: tasksDueAllZeroMembers, when: func(rc *reportContext) bool {
		v := tasksDueViewFor(rc)
		return v.ok && v.n > 0 && v.memberRows == 0
	}, tpl: "本期到期的 {n} 项任务都还没有成员参加，完成率先留白。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(tasksDueViewFor(rc).n))}
	}},
	{state: tasksDueAllDone, when: func(rc *reportContext) bool {
		v := tasksDueViewFor(rc)
		return v.ok && v.memberRows > 0 && v.pending == 0
	}, tpl: "本期有成员的 {n} 项到期任务全部完成，都交出了满分答卷。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(tasksDueViewFor(rc).memberRows))}
	}},
	{state: tasksDueNoneDone, when: func(rc *reportContext) bool {
		v := tasksDueViewFor(rc)
		return v.ok && v.memberRows > 0 && v.completed == 0
	}, tpl: "本期有成员的 {n} 项到期任务还没人完成，第一份答卷还在路上。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(tasksDueViewFor(rc).memberRows))}
	}},
	{state: tasksDuePartial, when: func(rc *reportContext) bool {
		v := tasksDueViewFor(rc)
		return v.ok && v.completed > 0 && v.pending > 0
	}, tpl: "本期到期任务里已有 {complete} 项全部完成，还有 {remaining} 项在收尾。", vars: func(rc *reportContext) map[string]string {
		v := tasksDueViewFor(rc)
		return map[string]string{"complete": fmtCount(int64(v.completed)), "remaining": fmtCount(int64(v.pending))}
	}},
}

func commentTasksDue(rc *reportContext) string {
	return sectionComment(tasksDueRules, rc, tasksDueFallback)
}
