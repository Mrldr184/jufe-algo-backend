package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct {
	state    ReportOJIState
	window   ReportOJIWindow
	ids      []string
	stateNow time.Time
	from, to time.Time
	stateHit int
}

func (s *reportStoreStub) ReportOJIState(_ context.Context, ids []string, now time.Time) (ReportOJIState, error) {
	s.stateHit++
	s.ids = ids
	s.stateNow = now
	return s.state, nil
}
func (s *reportStoreStub) ReportOJIWindow(_ context.Context, ids []string, from, to time.Time) (ReportOJIWindow, error) {
	s.ids = ids
	s.from, s.to = from, to
	return s.window, nil
}

func TestReportServiceSplitsStateAndWindow(t *testing.T) {
	stub := &reportStoreStub{state: ReportOJIState{Bindings: []ReportBinding{{Platform: "CODEFORCES", BoundMembers: 2}}}, window: ReportOJIWindow{SyncJobsCreated: 3}}
	svc := NewReportService(stub)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ids := []string{"u1", "u2"}
	state, err := svc.ReportOJIState(context.Background(), ids, now)
	if err != nil || stub.stateHit != 1 || len(state.Bindings) != 1 || !stub.stateNow.Equal(now) {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	win, err := svc.ReportOJIWindow(context.Background(), ids, now.Add(-24*time.Hour), now)
	if err != nil || win.SyncJobsCreated != 3 || !stub.from.Equal(now.Add(-24*time.Hour)) || !stub.to.Equal(now) {
		t.Fatalf("window=%+v err=%v", win, err)
	}
}
