package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct {
	activity ReportActivity
	ranking  ReportRanking
	classes  []ReportClass
	teams    []ReportTeam
	contests []ReportContest
	ach      ReportAchievements
	calls    []string
}

func (s *reportStoreStub) ReportActivity(context.Context, time.Time, time.Time) (ReportActivity, error) {
	s.calls = append(s.calls, "activity")
	return s.activity, nil
}
func (s *reportStoreStub) ReportRanking(context.Context, time.Time, time.Time) (ReportRanking, error) {
	s.calls = append(s.calls, "ranking")
	return s.ranking, nil
}
func (s *reportStoreStub) ReportClasses(context.Context, time.Time, time.Time) ([]ReportClass, error) {
	s.calls = append(s.calls, "classes")
	return s.classes, nil
}
func (s *reportStoreStub) ReportTeams(context.Context, time.Time, time.Time) ([]ReportTeam, error) {
	s.calls = append(s.calls, "teams")
	return s.teams, nil
}
func (s *reportStoreStub) ReportContests(context.Context, time.Time, time.Time) ([]ReportContest, error) {
	s.calls = append(s.calls, "contests")
	return s.contests, nil
}
func (s *reportStoreStub) ReportAchievements(context.Context, time.Time, time.Time) (ReportAchievements, error) {
	s.calls = append(s.calls, "achievements")
	return s.ach, nil
}

func TestReportServiceExposesAllOJDReads(t *testing.T) {
	stub := &reportStoreStub{activity: ReportActivity{Submits: 4}, ranking: ReportRanking{Members: []ReportMember{{UserID: "u"}}}, ach: ReportAchievements{Unlocks: 2}}
	svc := NewReportService(stub)
	ctx := context.Background()
	var err error
	if a, e := svc.ReportActivity(ctx, time.Time{}, time.Time{}); e != nil || a.Submits != 4 {
		t.Fatalf("activity=%+v err=%v", a, e)
	}
	if r, e := svc.ReportRanking(ctx, time.Time{}, time.Time{}); e != nil || len(r.Members) != 1 {
		t.Fatalf("rank=%+v err=%v", r, e)
	}
	if _, err = svc.ReportClasses(ctx, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ReportTeams(ctx, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ReportContests(ctx, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if ach, e := svc.ReportAchievements(ctx, time.Time{}, time.Time{}); e != nil || ach.Unlocks != 2 {
		t.Fatalf("ach=%+v err=%v", ach, e)
	}
	if len(stub.calls) != 6 {
		t.Fatalf("calls=%v", stub.calls)
	}
}

func TestRankReportMembersOwnsTieBreak(t *testing.T) {
	in := []ReportMember{
		{UserID: "z", SolvedPairs: 1, ACSubmits: 5, Submits: 9},
		{UserID: "v", SolvedPairs: 0},
		{UserID: "y", SolvedPairs: 1, ACSubmits: 5, Submits: 9},
		{UserID: "x", SolvedPairs: 1, ACSubmits: 5, Submits: 9},
		{UserID: "w", SolvedPairs: 2, ACSubmits: 1, Submits: 1},
	}
	got := RankReportMembers(in).Members
	wantIDs := []string{"w", "x", "y", "z", "v"}
	wantRanks := []int64{1, 2, 3, 4, 0}
	for i := range wantIDs {
		if got[i].UserID != wantIDs[i] || got[i].Rank != wantRanks[i] {
			t.Fatalf("row %d = %+v, want id=%s rank=%d", i, got[i], wantIDs[i], wantRanks[i])
		}
	}
	if in[0].UserID != "z" || in[0].Rank != 0 {
		t.Fatal("RankReportMembers must not mutate caller slice")
	}
}
