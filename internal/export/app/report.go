package app

import (
	"context"
	"time"
)

type ReportExportData struct {
	JobsCreated, JobsSucceeded, JobsFailed int64
	Rows, Bytes                            int64
}

type ReportStore interface {
	ReportExport(ctx context.Context, from, to time.Time) (ReportExportData, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportExport(ctx context.Context, from, to time.Time) (ReportExportData, error) {
	return s.store.ReportExport(ctx, from, to)
}
