package app

import (
	"context"
	"time"
)

// OpsReportData is ADM's read-only operations-log projection for the period report.
type OpsReportData struct {
	Total, Actors int64
	Actions       []OpsActionReport
}

type OpsActionReport struct {
	Action string
	Value  int64
}

type OpsReportStore interface {
	ReportOperations(ctx context.Context, from, to time.Time) (OpsReportData, error)
}

type ReportOperationsService struct{ store OpsReportStore }

func NewReportOperationsService(store OpsReportStore) *ReportOperationsService {
	return &ReportOperationsService{store: store}
}

func (s *ReportOperationsService) ReportOperations(ctx context.Context, from, to time.Time) (OpsReportData, error) {
	return s.store.ReportOperations(ctx, from, to)
}
