package app

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestPeriodSectionsRegistryOrderAndKinds(t *testing.T) {
	if len(periodSections) != 34 {
		t.Fatalf("registry=%d", len(periodSections))
	}
	keyPattern := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	seen := map[string]bool{}
	week, month := 0, 0
	for i, spec := range periodSections {
		if !keyPattern.MatchString(spec.key) || seen[spec.key] {
			t.Fatalf("bad/duplicate key %q at %d", spec.key, i)
		}
		seen[spec.key] = true
		if spec.kinds&weekMask != 0 {
			week++
		}
		if spec.kinds&monthMask != 0 {
			month++
		}
		if spec.kinds == 0 {
			t.Fatalf("section %s has no period mask", spec.key)
		}
	}
	if week != 33 || month != 34 {
		t.Fatalf("week=%d month=%d", week, month)
	}
	if periodSections[0].key != "overview" || periodSections[33].key != "source_health" {
		t.Fatal("order")
	}
	if periodSections[6].key != "submit_weekday_distribution" || periodSections[6].kinds != monthMask {
		t.Fatal("weekday config")
	}
	if periodSections[15].key != "admin_classes" || periodSections[16].key != "elective_classes" {
		t.Fatal("class sections must stay at the old class position, admin first")
	}
	for i, want := range []string{"sync_activity", "export_activity", "ops_actions", "source_health"} {
		if got := periodSections[30+i].key; got != want {
			t.Fatalf("section[%d]=%q, want %q", 30+i, got, want)
		}
	}
}

func TestActiveDayBucketsWeekAndMonth(t *testing.T) {
	now := mustRC(t, "2026-12-16T10:00:00+08:00")
	f := &fakeReportSources{iam: IAMReportData{EligibleMembers: 4}, ojd: OJDReportActivity{DayCounts: map[int]int64{0: 1, 1: 1, 3: 1, 7: 1}}}
	svc, _, _ := newFakeReport(f, now)
	week, err := svc.Generate(context.Background(), PeriodReportInput{Period: "WEEK"})
	if err != nil {
		t.Fatal(err)
	}
	sec := findSection(t, week, "active_day_distribution")
	if sec.Status != SectionOK || sec.Bars == nil || len(*sec.Bars) != 5 {
		t.Fatalf("week bars=%+v", sec)
	}
	values := []int64{(*sec.Bars)[0].Value, (*sec.Bars)[1].Value, (*sec.Bars)[2].Value, (*sec.Bars)[3].Value, (*sec.Bars)[4].Value}
	if values[0] != 1 || values[1] != 1 || values[2] != 1 || values[3] != 0 || values[4] != 1 {
		t.Fatalf("week values=%v", values)
	}
	month, err := svc.Generate(context.Background(), PeriodReportInput{Period: "MONTH"})
	if err != nil {
		t.Fatal(err)
	}
	m := findSection(t, month, "active_day_distribution")
	if m.Bars == nil || len(*m.Bars) != 6 || (*m.Bars)[1].Value != 2 || (*m.Bars)[2].Value != 1 {
		t.Fatalf("month bars=%+v", m.Bars)
	}
}

func TestOverviewMetricFormulasAndDeltas(t *testing.T) {
	cur := OJDReportActivity{Submits: 10, ACSubmits: 5, ActiveMembers: 4, ACMembers: 3, SolvedPairs: 7, FirstACPairs: 2, DistinctACProblems: 5, ActiveDaysSum: 8}
	prev := OJDReportActivity{Submits: 8, ACSubmits: 4, ActiveMembers: 3, ACMembers: 2, SolvedPairs: 6, FirstACPairs: 1, DistinctACProblems: 4, ActiveDaysSum: 9}
	// Build directly so current and comparison values are both controlled.
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	facts := reportFacts{IAM: IAMReportData{EligibleMembers: 5, NewMembers: 2}, PrevIAM: IAMReportData{EligibleMembers: 5, NewMembers: 1},
		OJD: cur, PrevOJD: prev, Rank: OJDReportRanking{}, PrevRank: OJDReportRanking{}}
	rep := buildPeriodReport(w, w.WindowEnd, facts)
	ov := findSection(t, rep, "overview")
	if got := metricByKey(t, ov, "submits"); got.Value == nil || *got.Value != 10 || got.Previous == nil || *got.Previous != 8 || got.DeltaAbsolute == nil || *got.DeltaAbsolute != 2 || got.DeltaPercent == nil || *got.DeltaPercent != 25 {
		t.Fatalf("submits=%+v", got)
	}
	if got := metricByKey(t, ov, "ac_rate"); got.Value == nil || *got.Value != 50 || got.Previous == nil || *got.Previous != 50 || got.DeltaPercent != nil {
		t.Fatalf("ac_rate=%+v", got)
	}
	if got := metricByKey(t, ov, "active_rate"); got.Value == nil || *got.Value != 80 || got.Previous == nil || *got.Previous != 60 || got.DeltaAbsolute == nil || *got.DeltaAbsolute != 20 || got.DeltaPercent != nil {
		t.Fatalf("active_rate=%+v", got)
	}
	if got := metricByKey(t, ov, "avg_submits_per_active"); got.Value == nil || *got.Value != 2.5 {
		t.Fatalf("avg submits=%+v", got)
	}
	if got := metricByKey(t, ov, "avg_active_days_per_active"); got.Value == nil || *got.Value != 2 || got.Previous == nil || *got.Previous != 3 {
		t.Fatalf("avg days=%+v", got)
	}
}

func TestMemberTableRanksAndInactive(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	// OJD owns ordering and ranks; ADM only merges the two owner projections.
	cur := []OJDReportMember{
		{UserID: "a", Name: "甲", StudentID: "2026000001", AdminClass: "一班", Submits: 3, ACSubmits: 2, SolvedPairs: 1, Rank: 1},
		{UserID: "b", Name: "乙", StudentID: "2026000002", AdminClass: "一班", Submits: 3, ACSubmits: 2, SolvedPairs: 1, Rank: 2},
		{UserID: "c", Name: "丙", StudentID: "2026000003", Submits: 0, Rank: 0},
		{UserID: "d", Name: "丁", Submits: 2, ACSubmits: 0, SolvedPairs: 0, Rank: 0},
		{UserID: "e", Name: "戊", Submits: 0, Rank: 0},
	}
	prev := []OJDReportMember{{UserID: "a", Name: "甲", Submits: 2, ACSubmits: 2, SolvedPairs: 2, Rank: 1}, {UserID: "b", Name: "乙", Submits: 1, ACSubmits: 1, SolvedPairs: 1, Rank: 2}, {UserID: "c", Name: "丙", Rank: 0}}
	facts := reportFacts{IAM: IAMReportData{EligibleMembers: 5}, OJD: OJDReportActivity{Submits: 8, ActiveMembers: 3}, Rank: OJDReportRanking{Members: cur}, PrevRank: OJDReportRanking{Members: prev}}
	rep := buildPeriodReport(w, w.WindowEnd, facts)
	members := findSection(t, rep, "members")
	if members.Status != SectionOK || members.Rows == nil || len(*members.Rows) != 2 {
		t.Fatalf("members rows=%+v", members.Rows)
	}
	first := (*members.Rows)[0]
	if first.Cells[0] == nil || *first.Cells[0] != "1" || *first.Cells[1] != "甲" {
		t.Fatalf("first row=%v", first.Cells)
	}
	// prev rank for a is 1, current 1; b prev 2, current 2; c unranked.
	if *(first.Cells[7]) != "1" || *(first.Cells[8]) != "0" {
		t.Fatalf("a movement=%v/%v", *first.Cells[7], *first.Cells[8])
	}
	if second := (*members.Rows)[1]; second.Cells[1] == nil || *second.Cells[1] != "乙" {
		t.Fatalf("second row=%v, want only ranked members", second.Cells)
	}
	for _, row := range *members.Rows {
		for _, c := range row.Cells {
			if c != nil && (*c == "丙" || *c == "丁" || *c == "戊") {
				t.Fatalf("members leaked unranked member: %v", row.Cells)
			}
		}
	}
	inactive := findSection(t, rep, "inactive_members")
	if inactive.Status != SectionOK || inactive.Rows == nil || len(*inactive.Rows) != 2 {
		t.Fatalf("inactive=%+v", inactive.Rows)
	}
	assertInactiveColumns(t, inactive)
	var sawStudentID, sawBlank bool
	for _, row := range *inactive.Rows {
		switch {
		case row.Cells[0] == nil:
			sawBlank = true
		case *row.Cells[0] == "2026000003":
			sawStudentID = true
		default:
			t.Fatalf("unexpected student_id cell=%q", *row.Cells[0])
		}
		assertNoMemberIdentity(t, row, cur)
	}
	if !sawStudentID || !sawBlank {
		t.Fatalf("inactive must show student_id and blank for missing student_id: sawID=%v sawBlank=%v", sawStudentID, sawBlank)
	}
}

func assertInactiveColumns(t *testing.T, sec ReportSection) {
	t.Helper()
	want := []struct{ key, label string }{{"student_id", "学号"}, {"admin_class", "行政班"}, {"last_submit", "最近一次提交"}}
	if sec.Columns == nil || len(*sec.Columns) != len(want) {
		t.Fatalf("inactive columns=%+v, want %v", sec.Columns, want)
	}
	for i, col := range *sec.Columns {
		if col.Key != want[i].key || col.Label != want[i].label {
			t.Fatalf("inactive column[%d]=%+v, want %v", i, col, want[i])
		}
		if strings.Contains(col.Key, "name") || strings.Contains(col.Label, "姓名") || col.Label == "成员" {
			t.Fatalf("inactive column %q must not expose identities", col.Label)
		}
	}
}

func assertNoMemberIdentity(t *testing.T, row ReportTableRow, members []OJDReportMember) {
	t.Helper()
	for _, c := range row.Cells {
		if c == nil {
			continue
		}
		for _, m := range members {
			if m.Name != "" && strings.Contains(*c, m.Name) {
				t.Fatalf("inactive cell %q leaked member name %q", *c, m.Name)
			}
			if m.UserID != "" && strings.Contains(*c, m.UserID) {
				t.Fatalf("inactive cell %q leaked user id %q", *c, m.UserID)
			}
		}
	}
}

func TestMembersListsOnlyRankedTopTen(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	cur := make([]OJDReportMember, 0, 13)
	for i := 1; i <= 12; i++ {
		cur = append(cur, OJDReportMember{UserID: "u" + string(rune('a'+i-1)), Name: "上榜" + string(rune('A'+i-1)),
			Submits: int64(20 - i), ACSubmits: int64(20 - i), SolvedPairs: int64(20 - i), Rank: int64(i)})
	}
	cur = append(cur, OJDReportMember{UserID: "u-unranked", Name: "未上榜", Submits: 5, ACSubmits: 0, SolvedPairs: 0, Rank: 0})
	rep := buildPeriodReport(w, w.WindowEnd, reportFacts{IAM: IAMReportData{EligibleMembers: int64(len(cur))}, Rank: OJDReportRanking{Members: cur}})
	members := findSection(t, rep, "members")
	if members.Status != SectionOK || members.Rows == nil || len(*members.Rows) != 10 {
		t.Fatalf("members rows=%+v", members.Rows)
	}
	for i, row := range *members.Rows {
		wantRank := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"}[i]
		if row.Cells[0] == nil || *row.Cells[0] != wantRank || row.Cells[1] == nil || *row.Cells[1] != "上榜"+string(rune('A'+i)) {
			t.Fatalf("members row %d=%v, want rank %s and ranked name", i, row.Cells, wantRank)
		}
	}
	for _, row := range *members.Rows {
		for _, c := range row.Cells {
			if c == nil {
				continue
			}
			if *c == "上榜K" || *c == "上榜L" || *c == "未上榜" {
				t.Fatalf("members leaked row beyond top ten: %v", row.Cells)
			}
		}
	}
	// Members with no AC rank receive no row at all: the section is EMPTY.
	onlyUnranked := []OJDReportMember{{UserID: "u1", Name: "有提交无 AC", Submits: 3, Rank: 0}, {UserID: "u2", Name: "零活跃", Submits: 0, Rank: 0}}
	rep = buildPeriodReport(w, w.WindowEnd, reportFacts{IAM: IAMReportData{EligibleMembers: 2}, Rank: OJDReportRanking{Members: onlyUnranked}})
	if members = findSection(t, rep, "members"); members.Status != SectionEmpty || members.Rows != nil {
		t.Fatalf("unranked-only members=%+v, want EMPTY", members)
	}
}

func TestInactiveMembersTopTenSortedAndAnonymous(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	at := func(day int) *time.Time {
		v := time.Date(2026, 11, day, 2, 0, 0, 0, time.UTC)
		return &v
	}
	cur := []OJDReportMember{
		{UserID: "u-n1", Name: "姓名一", StudentID: "2026000002", Submits: 0, Rank: 0},
		{UserID: "u-n2", Name: "姓名二", StudentID: "2026000001", Submits: 0, Rank: 0},
		{UserID: "u-t1", Name: "姓名三", StudentID: "2026000010", LastSubmit: at(1), Submits: 0, Rank: 0},
		{UserID: "u-t2", Name: "姓名四", LastSubmit: at(2), Submits: 0, Rank: 0},
		{UserID: "u-t5a", Name: "姓名五", StudentID: "2026000009", LastSubmit: at(5), Submits: 0, Rank: 0},
		{UserID: "u-t5b", Name: "姓名六", StudentID: "2026000003", LastSubmit: at(5), Submits: 0, Rank: 0},
		{UserID: "u-t6", Name: "姓名七", StudentID: "2026000011", LastSubmit: at(6), Submits: 0, Rank: 0},
		{UserID: "u-t7", Name: "姓名八", StudentID: "2026000012", LastSubmit: at(7), Submits: 0, Rank: 0},
		{UserID: "u-t8", Name: "姓名九", StudentID: "2026000013", LastSubmit: at(8), Submits: 0, Rank: 0},
		{UserID: "u-t9", Name: "姓名十", StudentID: "2026000014", LastSubmit: at(9), Submits: 0, Rank: 0},
		{UserID: "u-t10", Name: "被截断十", StudentID: "2026000015", LastSubmit: at(10), Submits: 0, Rank: 0},
		{UserID: "u-t11", Name: "被截断十一", StudentID: "2026000016", LastSubmit: at(11), Submits: 0, Rank: 0},
		{UserID: "u-active", Name: "在榜者", StudentID: "2026000099", Submits: 2, ACSubmits: 1, SolvedPairs: 1, Rank: 1, LastSubmit: at(12)},
	}
	rep := buildPeriodReport(w, w.WindowEnd, reportFacts{IAM: IAMReportData{EligibleMembers: int64(len(cur))}, Rank: OJDReportRanking{Members: cur}})
	inactive := findSection(t, rep, "inactive_members")
	assertInactiveColumns(t, inactive)
	if inactive.Status != SectionOK || inactive.Rows == nil || len(*inactive.Rows) != 10 {
		t.Fatalf("inactive rows=%+v", inactive.Rows)
	}
	wantIDs := []string{"2026000001", "2026000002", "2026000010", "", "2026000003", "2026000009", "2026000011", "2026000012", "2026000013", "2026000014"}
	for i, row := range *inactive.Rows {
		if wantIDs[i] == "" {
			if row.Cells[0] != nil {
				t.Fatalf("inactive row %d blank student_id=%q, want nil", i, *row.Cells[0])
			}
		} else if row.Cells[0] == nil || *row.Cells[0] != wantIDs[i] {
			t.Fatalf("inactive row %d student_id=%v, want %s", i, row.Cells[0], wantIDs[i])
		}
		assertNoMemberIdentity(t, row, cur)
	}
	if (*inactive.Rows)[4].Cells[2] == nil || *(*inactive.Rows)[4].Cells[2] != fmtDateTime(*at(5)) {
		t.Fatalf("tie at last_submit must keep time value: %v", (*inactive.Rows)[4].Cells)
	}
	if (*inactive.Rows)[2].Cells[2] == nil || *(*inactive.Rows)[2].Cells[2] != fmtDateTime(*at(1)) {
		t.Fatalf("oldest submitted row=%v, want last_submit ascending", (*inactive.Rows)[2].Cells)
	}
	if (*inactive.Rows)[0].Cells[2] != nil {
		t.Fatalf("never-submitted row must have blank last_submit: %v", (*inactive.Rows)[0].Cells)
	}
}

func TestOJBindingsShowsPlatformDisplayLabels(t *testing.T) {
	w, err := ResolvePeriodWindow(PeriodWeek, nil, mustRC(t, "2026-12-16T10:00:00+08:00"))
	if err != nil {
		t.Fatal(err)
	}
	facts := reportFacts{
		IAM: IAMReportData{EligibleMembers: 4},
		OJIState: OJIReportState{Bindings: []OJIReportBinding{
			{Platform: "CODEFORCES", BoundMembers: 2}, {Platform: "ATCODER", BoundMembers: 1},
		}},
	}
	rep := buildPeriodReport(w, w.WindowEnd, facts)
	sec := findSection(t, rep, "oj_bindings")
	if sec.Rows == nil || len(*sec.Rows) < 2 {
		t.Fatalf("oj_bindings rows=%+v", sec.Rows)
	}
	if got := *(*sec.Rows)[0].Cells[0]; got != "Codeforces" {
		t.Fatalf("platform label=%q, want Codeforces", got)
	}
	if got := *(*sec.Rows)[1].Cells[0]; got != "AtCoder" {
		t.Fatalf("platform label=%q, want AtCoder", got)
	}
}
