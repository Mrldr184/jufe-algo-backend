package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct{ value ReportExportData }

func (s reportStoreStub) ReportExport(context.Context, time.Time, time.Time) (ReportExportData, error) {
	return s.value, nil
}

func TestReportExportForwards(t *testing.T) {
	got, err := NewReportService(reportStoreStub{value: ReportExportData{JobsCreated: 3, Rows: 9}}).ReportExport(context.Background(), time.Time{}, time.Time{})
	if err != nil || got.JobsCreated != 3 || got.Rows != 9 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}
