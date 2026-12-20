package app

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	taskapp "jufe-algo/internal/task/app"
)

type fakeClock struct {
	now   time.Time
	calls int
}

func (f *fakeClock) Now() time.Time                  { f.calls++; return f.now }
func (f *fakeClock) Since(t time.Time) time.Duration { return f.now.Sub(t) }

type fakeTx struct{ calls int }

func (f *fakeTx) WithTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	return fn(ctx)
}

type fakeReportSources struct {
	iam            IAMReportData
	org            ORGReportData
	team           TeamActivityData
	task           TaskReportData
	ojd            OJDReportActivity
	rank           OJDReportRanking
	classes        []OJDReportClass
	teams          []OJDReportTeam
	contests       []OJDReportContest
	ach            OJDReportAchievements
	ojiState       OJIReportState
	oji            OJIReportWindow
	eligible       []string
	culture        CultureReportData
	bulletins      int64
	export         ExportReportData
	ops            OpsReportData
	activityRanges [][2]time.Time
	ojiStateCalls  int
	ojiRanges      [][2]time.Time
	taskActor      taskapp.Actor
	errMethod      string
}

func (f *fakeReportSources) ReportStructure(context.Context, time.Time, time.Time) (IAMReportData, error) {
	return f.iam, nil
}
func (f *fakeReportSources) EligibleUserIDs(context.Context) ([]string, error) {
	return f.eligible, nil
}
func (f *fakeReportSources) ReportOrganization(context.Context, time.Time, time.Time) (ORGReportData, error) {
	if f.errMethod == "organization" {
		return ORGReportData{}, errors.New("org failed")
	}
	return f.org, nil
}
func (f *fakeReportSources) ReportTeamActivity(context.Context, time.Time, time.Time) (TeamActivityData, error) {
	return f.team, nil
}
func (f *fakeReportSources) ReportTasks(_ context.Context, actor taskapp.Actor, _, _ time.Time) (TaskReportData, error) {
	f.taskActor = actor
	return f.task, nil
}
func (f *fakeReportSources) ReportActivity(_ context.Context, from, to time.Time) (OJDReportActivity, error) {
	f.activityRanges = append(f.activityRanges, [2]time.Time{from, to})
	if f.errMethod == "activity" {
		return OJDReportActivity{}, errors.New("ojd failed")
	}
	return f.ojd, nil
}
func (f *fakeReportSources) ReportRanking(context.Context, time.Time, time.Time) (OJDReportRanking, error) {
	return f.rank, nil
}
func (f *fakeReportSources) ReportClasses(context.Context, time.Time, time.Time) ([]OJDReportClass, error) {
	return f.classes, nil
}
func (f *fakeReportSources) ReportTeams(context.Context, time.Time, time.Time) ([]OJDReportTeam, error) {
	return f.teams, nil
}
func (f *fakeReportSources) ReportContests(context.Context, time.Time, time.Time) ([]OJDReportContest, error) {
	return f.contests, nil
}
func (f *fakeReportSources) ReportAchievements(context.Context, time.Time, time.Time) (OJDReportAchievements, error) {
	return f.ach, nil
}
func (f *fakeReportSources) ReportOJIState(_ context.Context, ids []string, _ time.Time) (OJIReportState, error) {
	f.ojiStateCalls++
	if len(ids) != len(f.eligible) {
		panic("unexpected eligible ids")
	}
	return f.ojiState, nil
}
func (f *fakeReportSources) ReportOJIWindow(_ context.Context, ids []string, from, to time.Time) (OJIReportWindow, error) {
	if len(ids) != len(f.eligible) {
		panic("unexpected eligible ids")
	}
	f.ojiRanges = append(f.ojiRanges, [2]time.Time{from, to})
	return f.oji, nil
}
func (f *fakeReportSources) ReportCulture(context.Context, time.Time, time.Time, time.Time) (CultureReportData, error) {
	return f.culture, nil
}
func (f *fakeReportSources) ReportBulletins(context.Context, time.Time, time.Time) (int64, error) {
	return f.bulletins, nil
}
func (f *fakeReportSources) ReportExport(context.Context, time.Time, time.Time) (ExportReportData, error) {
	return f.export, nil
}
func (f *fakeReportSources) ReportOperations(context.Context, time.Time, time.Time) (OpsReportData, error) {
	return f.ops, nil
}

func newFakeReport(f *fakeReportSources, now time.Time) (*PeriodReportService, *fakeClock, *fakeTx) {
	clk := &fakeClock{now: now}
	tx := &fakeTx{}
	src := PeriodReportSources{IAM: f, ORG: f, Team: f, Task: f, OJD: f, OJI: f, Culture: f, Content: f, Export: f, Ops: f}
	return NewPeriodReportService(clk, tx, src, nil), clk, tx
}

func findSection(t *testing.T, rep PeriodReport, key string) ReportSection {
	t.Helper()
	for _, s := range rep.Sections {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("section %q missing", key)
	return ReportSection{}
}

func metricByKey(t *testing.T, sec ReportSection, key string) ReportMetric {
	t.Helper()
	if sec.Metrics == nil {
		t.Fatalf("section %s has no metrics", sec.Key)
	}
	for _, m := range *sec.Metrics {
		if m.Key == key {
			return m
		}
	}
	t.Fatalf("metric %s missing in %s", key, sec.Key)
	return ReportMetric{}
}

func TestGenerateWeekUsesOneClockReadAndBothWindows(t *testing.T) {
	now := mustRC(t, "2026-12-16T10:00:00+08:00")
	f := &fakeReportSources{iam: IAMReportData{EligibleMembers: 3}, ojd: OJDReportActivity{Submits: 4, ActiveMembers: 2, ActiveDaysSum: 5}, eligible: []string{"u-1", "u-2"}}
	svc, clk, tx := newFakeReport(f, now)
	actor := taskapp.Actor{ID: "admin-real", Name: "管理员", Role: "ADMIN", RequestID: "req-1"}
	rep, err := svc.Generate(context.Background(), PeriodReportInput{Period: "WEEK", Actor: actor})
	if err != nil {
		t.Fatal(err)
	}
	if clk.calls != 1 || tx.calls != 1 {
		t.Fatalf("clock=%d tx=%d", clk.calls, tx.calls)
	}
	if len(rep.Sections) != 32 {
		t.Fatalf("week sections=%d", len(rep.Sections))
	}
	if rep.Sections[0].Key != "overview" || rep.Sections[len(rep.Sections)-1].Key != "source_health" {
		t.Fatal("section order")
	}
	for _, s := range rep.Sections {
		if s.Key == "submit_weekday_distribution" {
			t.Fatal("week must omit weekday distribution")
		}
	}
	if len(f.activityRanges) != 2 {
		t.Fatalf("activity calls=%d", len(f.activityRanges))
	}
	if !f.activityRanges[0][0].Equal(rep.StartsAt) || !f.activityRanges[0][1].Equal(rep.WindowEnd) {
		t.Fatal("current OJD range")
	}
	if !f.activityRanges[1][0].Equal(rep.Comparison.StartsAt) || !f.activityRanges[1][1].Equal(rep.Comparison.WindowEnd) {
		t.Fatal("comparison OJD range")
	}
	if f.ojiStateCalls != 1 || len(f.ojiRanges) != 2 {
		t.Fatalf("oji state=%d windows=%d", f.ojiStateCalls, len(f.ojiRanges))
	}
	if !f.ojiRanges[0][0].Equal(rep.StartsAt) || !f.ojiRanges[0][1].Equal(rep.WindowEnd) ||
		!f.ojiRanges[1][0].Equal(rep.Comparison.StartsAt) || !f.ojiRanges[1][1].Equal(rep.Comparison.WindowEnd) {
		t.Fatal("oji windows")
	}
	if f.taskActor != actor {
		t.Fatalf("task actor=%+v want %+v", f.taskActor, actor)
	}
	if rep.Scope.EligibleMembers != 3 || rep.Scope.ActiveMembers != 2 || len(rep.Scope.ExcludedPlatforms) != 1 || rep.Scope.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("scope=%+v", rep.Scope)
	}
	if rep.GeneratedAt != now.UTC() || rep.Sections[0].Comment == "" {
		t.Fatalf("generated=%v comment=%q", rep.GeneratedAt, rep.Sections[0].Comment)
	}
	ov := findSection(t, rep, "overview")
	if len(*ov.Metrics) != 12 {
		t.Fatalf("overview metrics=%d", len(*ov.Metrics))
	}
	if m := metricByKey(t, ov, "submits"); m.Value == nil || *m.Value != 4 {
		t.Fatalf("submits=%+v", m)
	}
}

func TestGenerateMonthIncludesWeekdayAndEmptyStillHas33(t *testing.T) {
	now := mustRC(t, "2026-12-19T10:00:00+08:00")
	f := &fakeReportSources{}
	svc, _, _ := newFakeReport(f, now)
	rep, err := svc.Generate(context.Background(), PeriodReportInput{Period: "MONTH", Anchor: anchorPtr("2026-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Sections) != 33 {
		t.Fatalf("month sections=%d", len(rep.Sections))
	}
	findSection(t, rep, "submit_weekday_distribution")
	for _, s := range rep.Sections {
		if s.Key == "overview" || s.Kind == SectionKindMetrics {
			if s.Status != SectionOK {
				t.Fatalf("metrics %s status=%s", s.Key, s.Status)
			}
			continue
		}
		if s.Comment == "" {
			t.Fatalf("section %s lacks comment", s.Key)
		}
		if s.Note != nil {
			t.Fatalf("section %s note=%q, want nil compatibility placeholder", s.Key, *s.Note)
		}
	}
	if rep.Notes == nil || len(rep.Notes) != 0 {
		t.Fatalf("notes=%#v, want non-nil empty compatibility placeholder", rep.Notes)
	}
	if rep.AnchorDate != "2026-12-01" || rep.IsComplete {
		t.Fatalf("anchor=%s complete=%v", rep.AnchorDate, rep.IsComplete)
	}
}

func TestGenerateIsDeterministicAtTheSameClock(t *testing.T) {
	f := &fakeReportSources{iam: IAMReportData{EligibleMembers: 2}, ojd: OJDReportActivity{Submits: 3, ActiveMembers: 1}}
	svc, _, _ := newFakeReport(f, mustRC(t, "2026-12-16T10:00:00+08:00"))
	first, err := svc.Generate(context.Background(), PeriodReportInput{Period: "WEEK"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.Generate(context.Background(), PeriodReportInput{Period: "WEEK"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("same clock and data must produce an identical report")
	}
}

func TestGeneratePropagatesSourceError(t *testing.T) {
	f := &fakeReportSources{errMethod: "organization"}
	svc, _, _ := newFakeReport(f, mustRC(t, "2026-12-16T10:00:00+08:00"))
	_, err := svc.Generate(context.Background(), PeriodReportInput{Period: "WEEK"})
	if err == nil || !strings.Contains(err.Error(), "org failed") {
		t.Fatalf("error=%v, want wrapped org failed", err)
	}
}
