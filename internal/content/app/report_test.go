package app

import (
	"context"
	"testing"
	"time"
)

type reportStoreStub struct{ value int64 }

func (s reportStoreStub) BulletinsCreated(context.Context, time.Time, time.Time) (int64, error) {
	return s.value, nil
}

func TestReportBulletinsForwards(t *testing.T) {
	got, err := NewReportService(reportStoreStub{value: 5}).ReportBulletins(context.Background(), time.Time{}, time.Time{})
	if err != nil || got != 5 {
		t.Fatalf("got=%d err=%v", got, err)
	}
}
