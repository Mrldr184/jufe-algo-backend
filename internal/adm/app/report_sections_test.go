package app

import (
	"context"
	"regexp"
	"testing"
)

func TestPeriodSectionsRegistryOrderAndKinds(t *testing.T) {
	if len(periodSections) != 33 {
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
	if week != 32 || month != 33 {
		t.Fatalf("week=%d month=%d", week, month)
	}
	if periodSections[0].key != "overview" || periodSections[32].key != "source_health" {
		t.Fatal("order")
	}
	if periodSections[6].key != "submit_weekday_distribution" || periodSections[6].kinds != monthMask {
		t.Fatal("weekday config")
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
		{UserID: "a", Name: "甲", AdminClass: "一班", Submits: 3, ACSubmits: 2, SolvedPairs: 1, Rank: 1},
		{UserID: "b", Name: "乙", AdminClass: "一班", Submits: 3, ACSubmits: 2, SolvedPairs: 1, Rank: 2},
		{UserID: "c", Name: "丙", Submits: 0, Rank: 0},
	}
	prev := []OJDReportMember{{UserID: "a", Name: "甲", Submits: 2, ACSubmits: 2, SolvedPairs: 2, Rank: 1}, {UserID: "b", Name: "乙", Submits: 1, ACSubmits: 1, SolvedPairs: 1, Rank: 2}, {UserID: "c", Name: "丙", Rank: 0}}
	facts := reportFacts{IAM: IAMReportData{EligibleMembers: 3}, OJD: OJDReportActivity{Submits: 6, ActiveMembers: 2}, Rank: OJDReportRanking{Members: cur}, PrevRank: OJDReportRanking{Members: prev}}
	rep := buildPeriodReport(w, w.WindowEnd, facts)
	members := findSection(t, rep, "members")
	if members.Rows == nil || len(*members.Rows) != 3 {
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
	inactive := findSection(t, rep, "inactive_members")
	if inactive.Status != SectionOK || len(*inactive.Rows) != 1 || *(*inactive.Rows)[0].Cells[0] != "丙" {
		t.Fatalf("inactive=%+v", inactive.Rows)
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
