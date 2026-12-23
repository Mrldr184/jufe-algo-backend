package app

import "testing"

func reportClassFacts() reportFacts {
	return reportFacts{Classes: []OJDReportClass{
		{Name: "行政一班", Type: "ADMIN", Members: 2, ActiveMembers: 1, Submits: 3, ACSubmits: 2, SolvedPairs: 2},
		{Name: "选课一班", Type: "ELECTIVE", Members: 5, ActiveMembers: 2, Submits: 4, ACSubmits: 1, SolvedPairs: 1},
		{Name: "选课二班", Type: "ELECTIVE", Members: 4, ActiveMembers: 0, Submits: 0, ACSubmits: 0, SolvedPairs: 0},
	}}
}

func TestPeriodReportSplitsAdminAndElectiveClasses(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	rep := buildPeriodReport(w, w.WindowEnd, reportClassFacts())
	if len(rep.Sections) != 33 {
		t.Fatalf("week sections=%d, want 33", len(rep.Sections))
	}
	adminAt, electiveAt := -1, -1
	for i, section := range rep.Sections {
		switch section.Key {
		case "admin_classes":
			adminAt = i
		case "elective_classes":
			electiveAt = i
		}
	}
	if adminAt < 0 || electiveAt != adminAt+1 || rep.Sections[adminAt-1].Key != "inactive_members" || rep.Sections[electiveAt+1].Key != "teams" {
		t.Fatalf("class sections missing or misplaced: admin=%d elective=%d", adminAt, electiveAt)
	}
	for _, section := range rep.Sections {
		if section.Key == "classes" {
			t.Fatal("legacy classes section must not be emitted")
		}
	}
	for i, want := range []string{"export_activity", "ops_actions", "source_health"} {
		last := len(rep.Sections) - 3 + i
		if got := rep.Sections[last].Key; got != want {
			t.Fatalf("restored section[%d]=%q, want %q", last, got, want)
		}
	}
	admin := findSection(t, rep, "admin_classes")
	elective := findSection(t, rep, "elective_classes")
	if admin.Title != "行政班表现" || elective.Title != "选课班表现" {
		t.Fatalf("titles admin=%q elective=%q", admin.Title, elective.Title)
	}
	wantColumns := []ReportTableColumn{
		{Key: "name", Label: "班级", Align: AlignLeft},
		{Key: "active_rate", Label: "活跃率", Align: AlignRight},
		{Key: "solved_pairs", Label: "去重 AC 题次", Align: AlignRight},
	}
	if admin.Columns == nil || elective.Columns == nil || len(*admin.Columns) != len(wantColumns) || len(*elective.Columns) != len(wantColumns) {
		t.Fatalf("class column counts admin=%v elective=%v", admin.Columns, elective.Columns)
	}
	for _, columns := range [][]ReportTableColumn{*admin.Columns, *elective.Columns} {
		for i, want := range wantColumns {
			if columns[i] != want {
				t.Fatalf("class column[%d]=%+v, want %+v", i, columns[i], want)
			}
		}
	}
	if admin.Status != SectionOK || admin.Rows == nil || len(*admin.Rows) != 1 {
		t.Fatalf("admin rows=%+v", admin.Rows)
	}
	if got := *(*admin.Rows)[0].Cells[0]; got != "行政一班" {
		t.Fatalf("admin row leaked another class type: %q", got)
	}
	wantAdmin := []string{"行政一班", "50.0%", "2"}
	if len((*admin.Rows)[0].Cells) != len(wantAdmin) {
		t.Fatalf("admin cells=%d want %d", len((*admin.Rows)[0].Cells), len(wantAdmin))
	}
	for i, want := range wantAdmin {
		if got := cellText((*admin.Rows)[0].Cells[i]); got != want {
			t.Fatalf("admin cell %d=%q want %q", i, got, want)
		}
	}
	if elective.Status != SectionOK || elective.Rows == nil || len(*elective.Rows) != 2 {
		t.Fatalf("elective rows=%+v", elective.Rows)
	}
	for _, row := range *elective.Rows {
		if row.Cells[0] == nil || *row.Cells[0] == "行政一班" {
			t.Fatalf("elective row leaked admin class: %v", row.Cells)
		}
	}
	if got := cellText((*elective.Rows)[0].Cells[0]); got != "选课一班" {
		t.Fatalf("first elective row=%q", got)
	}
	wantElective := []string{"选课一班", "40.0%", "1"}
	for i, want := range wantElective {
		if got := cellText((*elective.Rows)[0].Cells[i]); got != want {
			t.Fatalf("elective first cell %d=%q want %q", i, got, want)
		}
	}
}

func TestPeriodReportClassSectionsUseOwnCollectionForEmptyAndComment(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	facts := reportFacts{Classes: []OJDReportClass{
		{Name: "行政一班", Type: "ADMIN", Members: 2, ActiveMembers: 2, Submits: 5, ACSubmits: 4, SolvedPairs: 3},
	}}
	rep := buildPeriodReport(w, w.WindowEnd, facts)
	admin := findSection(t, rep, "admin_classes")
	elective := findSection(t, rep, "elective_classes")
	if admin.Status != SectionOK || admin.Comment != commentAdminClasses(&reportContext{window: w, facts: facts}) {
		t.Fatalf("admin section=%+v", admin)
	}
	if elective.Status != SectionEmpty || elective.Rows != nil {
		t.Fatalf("elective empty state=%+v", elective)
	}
	wantEmpty := "目前没有进行中的选课班，选课班表现先留白，等第一间教室亮灯。"
	if elective.Comment != wantEmpty || elective.Comment == admin.Comment {
		t.Fatalf("elective comment=%q admin comment=%q", elective.Comment, admin.Comment)
	}
}

func cellText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
