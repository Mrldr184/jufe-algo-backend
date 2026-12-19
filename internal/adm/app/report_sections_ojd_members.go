package app

import "sort"

func adminClassCell(name string) *string {
	if name == "" {
		return nil
	}
	return cell(name)
}

func buildMembers(rc *reportContext) ReportSection {
	rowsData := rankedMemberRows(rc.facts.Rank.Members, rc.facts.PrevRank.Members)
	if len(rowsData) == 0 {
		return emptySection("members", "成员一览", SectionKindTable, "暂无可统计成员")
	}
	cols := []ReportTableColumn{
		tableColumn("rank", "名次", AlignRight), tableColumn("name", "成员", AlignLeft),
		tableColumn("admin_class", "行政班", AlignLeft), tableColumn("submits", "本期提交", AlignRight),
		tableColumn("ac_submits", "AC 次数", AlignRight), tableColumn("solved_pairs", "去重 AC", AlignRight),
		tableColumn("active_days", "活跃天数", AlignRight), tableColumn("prev_rank", "上期名次", AlignRight),
		tableColumn("rank_change", "名次变化", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rowsData))
	for _, row := range rowsData {
		m := row.Member
		var rankCell, prevCell, changeCell *string
		if row.Rank > 0 {
			rankCell = cellInt(row.Rank)
		}
		if row.PrevRank > 0 {
			prevCell = cellInt(row.PrevRank)
		}
		if row.Rank > 0 {
			change := "新上榜"
			if row.PrevRank > 0 {
				change = signedChange(row.PrevRank - row.Rank)
			}
			changeCell = cell(change)
		}
		rows = append(rows, ReportTableRow{Cells: []*string{rankCell, cell(m.Name), adminClassCell(m.AdminClass),
			cellInt(m.Submits), cellInt(m.ACSubmits), cellInt(m.SolvedPairs), cellInt(m.ActiveDays), prevCell, changeCell}})
	}
	note := "名次为报告周期榜（按本期去重 AC 题次，再比 AC 次数、提交次数、用户 id）的排序序号，不是正式生涯排行榜；solved_pairs=0 不排名。上期=comparison 窗口（同期或上一完整周期，见 comparison.basis）。"
	return tableSection("members", "成员一览", note, cols, rows)
}

func buildRankingMovement(rc *reportContext) ReportSection {
	rowsData := movementRows(rc.facts.Rank.Members, rc.facts.PrevRank.Members)
	if len(rowsData) == 0 {
		return emptySection("ranking_movement", "名次变化 Top 10", SectionKindTable, "本期名次较上期没有上升或新上榜成员")
	}
	cols := []ReportTableColumn{
		tableColumn("name", "成员", AlignLeft), tableColumn("prev_rank", "上期名次", AlignRight),
		tableColumn("rank", "本期名次", AlignRight), tableColumn("change", "变化", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rowsData))
	for _, row := range rowsData {
		var prevCell *string
		change := "新上榜"
		if row.PrevRank > 0 {
			prevCell = cellInt(row.PrevRank)
			change = signedChange(row.PrevRank - row.Rank)
		}
		rows = append(rows, ReportTableRow{Cells: []*string{cell(row.Member.Name), prevCell, cellInt(row.Rank), cell(change)}})
	}
	return tableSection("ranking_movement", "名次变化 Top 10", "只列上升与新上榜（最多 10）；下降不在此表；名次为报告周期榜，不是正式排行榜。", cols, rows)
}

func inactiveLess(a, b OJDReportMember) bool {
	aEmpty, bEmpty := a.AdminClass == "", b.AdminClass == ""
	if aEmpty != bEmpty {
		return !aEmpty
	}
	if a.AdminClass != b.AdminClass {
		return a.AdminClass < b.AdminClass
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.UserID < b.UserID
}

func buildInactiveMembers(rc *reportContext) ReportSection {
	inactive := make([]OJDReportMember, 0)
	for _, m := range rc.facts.Rank.Members {
		if m.Submits == 0 {
			inactive = append(inactive, m)
		}
	}
	if len(inactive) == 0 {
		return emptySection("inactive_members", "零活跃成员", SectionKindTable, "本期全员有提交")
	}
	sort.SliceStable(inactive, func(i, j int) bool { return inactiveLess(inactive[i], inactive[j]) })
	cols := []ReportTableColumn{
		tableColumn("name", "成员", AlignLeft), tableColumn("admin_class", "行政班", AlignLeft),
		tableColumn("last_submit", "最近提交", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(inactive))
	for _, m := range inactive {
		var last *string
		if m.LastSubmit != nil {
			last = cell(fmtDateTime(*m.LastSubmit))
		}
		rows = append(rows, ReportTableRow{Cells: []*string{cell(m.Name), adminClassCell(m.AdminClass), last}})
	}
	return tableSection("inactive_members", "零活跃成员", "零活跃 = 窗口内没有提交流水（力扣快照不计活跃）；最近提交取全历史最近一条。", cols, rows)
}

func classTypeLabel(kind string) string {
	if kind == "ADMIN" {
		return "行政班"
	}
	return "选修班"
}

func buildClasses(rc *reportContext) ReportSection {
	if len(rc.facts.Classes) == 0 {
		return emptySection("classes", "班级表现", SectionKindTable, "暂无进行中的班级")
	}
	cols := []ReportTableColumn{
		tableColumn("name", "班级", AlignLeft), tableColumn("type", "类型", AlignLeft),
		tableColumn("members", "成员数", AlignRight), tableColumn("active_members", "活跃成员", AlignRight),
		tableColumn("active_rate", "活跃率", AlignRight), tableColumn("submits", "提交次数", AlignRight),
		tableColumn("ac_submits", "AC 次数", AlignRight), tableColumn("solved_pairs", "去重 AC 题次", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Classes))
	for _, c := range rc.facts.Classes {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(c.Name), cell(classTypeLabel(c.Type)), cellInt(c.Members), cellInt(c.ActiveMembers),
			cellPercent(percentOrNil(c.ActiveMembers, c.Members)), cellInt(c.Submits), cellInt(c.ACSubmits), cellInt(c.SolvedPairs)}})
	}
	return tableSection("classes", "班级表现", "按当前 memberships 的行政班/选课班归属实时统计；同一成员可同时出现在两类班级（不跨行去重）；归档班级不列；成员数仅含可统计成员。", cols, rows)
}

func buildTeams(rc *reportContext) ReportSection {
	if len(rc.facts.Teams) == 0 {
		return emptySection("teams", "团队表现", SectionKindTable, "暂无进行中的团队")
	}
	cols := []ReportTableColumn{
		tableColumn("name", "团队", AlignLeft), tableColumn("members", "成员数", AlignRight),
		tableColumn("active_members", "活跃成员", AlignRight), tableColumn("submits", "提交次数", AlignRight),
		tableColumn("ac_submits", "AC 次数", AlignRight), tableColumn("solved_pairs", "去重 AC 题次", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Teams))
	for _, t := range rc.facts.Teams {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(t.Name), cellInt(t.Members), cellInt(t.ActiveMembers),
			cellInt(t.Submits), cellInt(t.ACSubmits), cellInt(t.SolvedPairs)}})
	}
	return tableSection("teams", "团队表现", "只看当前 ACTIVE 团队；解散团队（成员行已删）不列；成员数仅含可统计成员。", cols, rows)
}

func buildContests(rc *reportContext) ReportSection {
	if len(rc.facts.Contests) == 0 {
		return emptySection("contests", "本期比赛", SectionKindTable, "本期没有本站在册成员参与的比赛记录")
	}
	cols := []ReportTableColumn{
		tableColumn("name", "比赛", AlignLeft), tableColumn("platform", "平台", AlignLeft),
		tableColumn("start_at", "开始", AlignLeft), tableColumn("participants", "参与人数", AlignRight),
		tableColumn("ac_total", "AC 题次合计", AlignRight), tableColumn("ac_max", "最高 AC", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Contests))
	for _, c := range rc.facts.Contests {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(c.Name), cell(c.Platform), cell(fmtDateTime(c.StartAt)),
			cellInt(c.Participants), cellInt(c.ACTotal), cellInt(c.ACMax)}})
	}
	return tableSection("contests", "本期比赛", "参赛记录与 AC 数为站内提交反推 / 赛历物化的聚合，不是官方榜单；官方名次不展示（rank 缺失时存 0，不能当作名次）。", cols, rows)
}
