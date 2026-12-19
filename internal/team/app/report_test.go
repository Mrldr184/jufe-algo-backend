package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct{ value ReportTeamActivity }

func (s *reportStoreStub) TeamActivity(context.Context, time.Time, time.Time) (ReportTeamActivity, error) {
	return s.value, nil
}

func TestReportTeamActivityForwards(t *testing.T) {
	stub := &reportStoreStub{value: ReportTeamActivity{TeamsActive: 3, MembersJoined: 4, ApplicationsApproved: 2}}
	got, err := NewReportService(stub).ReportTeamActivity(context.Background(), time.Time{}, time.Time{})
	if err != nil || got.TeamsActive != 3 || got.MembersJoined != 4 || got.ApplicationsApproved != 2 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
