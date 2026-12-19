package app

import (
	"context"
	"testing"
	"time"
)

type opsReportStoreStub struct{ value OpsReportData }

func (s opsReportStoreStub) ReportOperations(context.Context, time.Time, time.Time) (OpsReportData, error) {
	return s.value, nil
}

func TestReportOperationsForwardsOwnDomainOps(t *testing.T) {
	value := OpsReportData{Total: 4, Actors: 2, Actions: []OpsActionReport{{Action: "admin.x", Value: 4}}}
	got, err := NewReportOperationsService(opsReportStoreStub{value: value}).ReportOperations(context.Background(), time.Time{}, time.Time{})
	if err != nil || got.Total != 4 || got.Actors != 2 || len(got.Actions) != 1 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
