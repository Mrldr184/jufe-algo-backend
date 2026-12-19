package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct {
	structure   ReportStructure
	ids         []string
	from, to    time.Time
	eligibleHit int
}

func (s *reportStoreStub) ReportStructure(_ context.Context, from, to time.Time) (ReportStructure, error) {
	s.from, s.to = from, to
	return s.structure, nil
}
func (s *reportStoreStub) EligibleUserIDs(context.Context) ([]string, error) {
	s.eligibleHit++
	return s.ids, nil
}

func TestReportStructureAndEligibleIDsForwards(t *testing.T) {
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	to := from.Add(7 * 24 * time.Hour)
	stub := &reportStoreStub{structure: ReportStructure{EligibleMembers: 7, RoleAdmin: 2}, ids: []string{"a", "b"}}
	svc := NewReportService(stub)
	got, err := svc.ReportStructure(context.Background(), from, to)
	if err != nil || got.EligibleMembers != 7 || got.RoleAdmin != 2 || !stub.from.Equal(from) || !stub.to.Equal(to) {
		t.Fatalf("structure=%+v err=%v range=%v..%v", got, err, stub.from, stub.to)
	}
	ids, err := svc.EligibleUserIDs(context.Background())
	if err != nil || len(ids) != 2 || ids[0] != "a" || stub.eligibleHit != 1 {
		t.Fatalf("ids=%v err=%v hits=%d", ids, err, stub.eligibleHit)
	}
}
