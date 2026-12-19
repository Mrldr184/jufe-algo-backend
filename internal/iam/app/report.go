package app

import (
	"context"
	"time"
)

// ReportStructure is IAM's read-only account projection for the admin period report.
type ReportStructure struct {
	AccountsTotal, EligibleMembers                                    int64
	ExcludedDeleted, ExcludedTest, ExcludedTeacher, ExcludedNonActive int64
	NewMembers                                                        int64
	RoleStudent, RoleAssistant, RoleAdmin, RoleTeacher                int64
}

// ReportStore is the tx-aware persistence seam owned by IAM.
type ReportStore interface {
	ReportStructure(ctx context.Context, from, to time.Time) (ReportStructure, error)
	EligibleUserIDs(ctx context.Context) ([]string, error)
}

// ReportService exposes IAM's report read surface to the ADM orchestrator.
type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportStructure(ctx context.Context, from, to time.Time) (ReportStructure, error) {
	return s.store.ReportStructure(ctx, from, to)
}

func (s *ReportService) EligibleUserIDs(ctx context.Context) ([]string, error) {
	return s.store.EligibleUserIDs(ctx)
}
