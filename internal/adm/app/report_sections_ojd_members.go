package app

import "sort"

func adminClassCell(name string) *string {
	if name == "" {
		return nil
	}
	return cell(name)
}

func buildMembers(rc *reportContext) ReportSection {
	rowsData := topMemberRows(rc.facts.Rank.Members, rc.facts.PrevRank.Members)
	comment := commentMembers(rc)
	if len(rowsData) == 0 {
		return emptySection("members", "成员一览", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("rank", "本期名次", AlignRight), tableColumn("name", "成员", AlignLeft),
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
	return tableSection("members", "成员一览", comment, cols, rows)
}

// topMemberRows is the recognition table: only ranked members, capped at ten.
func topMemberRows(cur, prev []OJDReportMember) []rankedMemberRow {
	rows := rankedMemberRows(cur, prev)
	out := make([]rankedMemberRow, 0, 10)
	for _, row := range rows {
		if row.Rank <= 0 {
			continue
		}
		out = append(out, row)
		if len(out) == 10 {
			break
		}
	}
	return out
}

func buildRankingMovement(rc *reportContext) ReportSection {
	rowsData := movementRows(rc.facts.Rank.Members, rc.facts.PrevRank.Members)
	comment := commentRankingMovement(rc)
	if len(rowsData) == 0 {
		return emptySection("ranking_movement", "名次变化 Top 10", SectionKindTable, comment)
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
	return tableSection("ranking_movement", "名次变化 Top 10", comment, cols, rows)
}

func inactiveLess(a, b OJDReportMember) bool {
	if (a.LastSubmit == nil) != (b.LastSubmit == nil) {
		return a.LastSubmit == nil
	}
	if a.LastSubmit != nil && !a.LastSubmit.Equal(*b.LastSubmit) {
		return a.LastSubmit.Before(*b.LastSubmit)
	}
	if a.StudentID != b.StudentID {
		return a.StudentID < b.StudentID
	}
	return a.UserID < b.UserID
}

func studentIDCell(id string) *string {
	if id == "" {
		return nil
	}
	return cell(id)
}

func buildInactiveMembers(rc *reportContext) ReportSection {
	comment := commentInactiveMembers(rc)
	inactive := make([]OJDReportMember, 0)
	for _, m := range rc.facts.Rank.Members {
		if m.Submits == 0 {
			inactive = append(inactive, m)
		}
	}
	if len(inactive) == 0 {
		return emptySection("inactive_members", "零活跃成员", SectionKindTable, comment)
	}
	sort.SliceStable(inactive, func(i, j int) bool { return inactiveLess(inactive[i], inactive[j]) })
	if len(inactive) > 10 {
		inactive = inactive[:10]
	}
	cols := []ReportTableColumn{
		tableColumn("student_id", "学号", AlignLeft), tableColumn("admin_class", "行政班", AlignLeft),
		tableColumn("last_submit", "最近一次提交", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(inactive))
	for _, m := range inactive {
		var last *string
		if m.LastSubmit != nil {
			last = cell(fmtDateTime(*m.LastSubmit))
		}
		rows = append(rows, ReportTableRow{Cells: []*string{studentIDCell(m.StudentID), adminClassCell(m.AdminClass), last}})
	}
	return tableSection("inactive_members", "零活跃成员", comment, cols, rows)
}

const (
	classTypeAdmin    = "ADMIN"
	classTypeElective = "ELECTIVE"
)

func classesOfType(rows []OJDReportClass, kind string) []OJDReportClass {
	out := make([]OJDReportClass, 0, len(rows))
	for _, row := range rows {
		if row.Type == kind {
			out = append(out, row)
		}
	}
	return out
}

func buildClassesByType(classRows []OJDReportClass, key, title, comment string) ReportSection {
	if len(classRows) == 0 {
		return emptySection(key, title, SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("name", "班级", AlignLeft),
		tableColumn("members", "可统计成员", AlignRight), tableColumn("active_members", "活跃成员", AlignRight),
		tableColumn("active_rate", "活跃率", AlignRight), tableColumn("submits", "提交次数", AlignRight),
		tableColumn("ac_submits", "AC 次数", AlignRight), tableColumn("solved_pairs", "去重 AC 题次", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(classRows))
	for _, c := range classRows {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(c.Name), cellInt(c.Members), cellInt(c.ActiveMembers),
			cellPercent(percentOrNil(c.ActiveMembers, c.Members)), cellInt(c.Submits), cellInt(c.ACSubmits), cellInt(c.SolvedPairs)}})
	}
	return tableSection(key, title, comment, cols, rows)
}

func buildAdminClasses(rc *reportContext) ReportSection {
	return buildClassesByType(classesOfType(rc.facts.Classes, classTypeAdmin), "admin_classes", "行政班", commentAdminClasses(rc))
}

func buildElectiveClasses(rc *reportContext) ReportSection {
	return buildClassesByType(classesOfType(rc.facts.Classes, classTypeElective), "elective_classes", "选课班", commentElectiveClasses(rc))
}

func buildTeams(rc *reportContext) ReportSection {
	comment := commentTeams(rc)
	if len(rc.facts.Teams) == 0 {
		return emptySection("teams", "团队表现", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("name", "团队", AlignLeft), tableColumn("members", "可统计成员", AlignRight),
		tableColumn("active_members", "活跃成员", AlignRight), tableColumn("submits", "提交次数", AlignRight),
		tableColumn("ac_submits", "AC 次数", AlignRight), tableColumn("solved_pairs", "去重 AC 题次", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Teams))
	for _, t := range rc.facts.Teams {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(t.Name), cellInt(t.Members), cellInt(t.ActiveMembers),
			cellInt(t.Submits), cellInt(t.ACSubmits), cellInt(t.SolvedPairs)}})
	}
	return tableSection("teams", "团队表现", comment, cols, rows)
}

func buildContests(rc *reportContext) ReportSection {
	comment := commentContests(rc)
	if len(rc.facts.Contests) == 0 {
		return emptySection("contests", "本期比赛", SectionKindTable, comment)
	}
	cols := []ReportTableColumn{
		tableColumn("name", "比赛", AlignLeft), tableColumn("platform", "平台", AlignLeft),
		tableColumn("start_at", "开始时间", AlignLeft), tableColumn("participants", "参与人数", AlignRight),
		tableColumn("ac_total", "AC 题次合计", AlignRight), tableColumn("ac_max", "最高 AC", AlignRight),
	}
	rows := make([]ReportTableRow, 0, len(rc.facts.Contests))
	for _, c := range rc.facts.Contests {
		rows = append(rows, ReportTableRow{Cells: []*string{cell(c.Name), cell(c.Platform), cell(fmtDateTime(c.StartAt)),
			cellInt(c.Participants), cellInt(c.ACTotal), cellInt(c.ACMax)}})
	}
	return tableSection("contests", "本期比赛", comment, cols, rows)
}
