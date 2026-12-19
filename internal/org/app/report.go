package app

import (
	"context"
	"time"
)

// ReportOrganization is ORG's read-only projection for the admin period report.
type ReportOrganization struct {
	ClassesActive, ClassesCreated                  int64
	MembersWithoutClass                            int64
	RosterStudents, RosterClaimed, RosterUnclaimed int64
	RosterImports, RosterImportFailures            int64
}

type ReportStore interface {
	OrganizationCounts(ctx context.Context, from, to time.Time) (ReportOrganization, error)
	StudentIDs(ctx context.Context) ([]string, error)
}

// ReportService owns ORG's report projection and the batched IAM claim lookup.
type ReportService struct {
	store ReportStore
	iam   IAMReader
}

func NewReportService(store ReportStore, iam IAMReader) *ReportService {
	return &ReportService{store: store, iam: iam}
}

func (s *ReportService) ReportOrganization(ctx context.Context, from, to time.Time) (ReportOrganization, error) {
	out, err := s.store.OrganizationCounts(ctx, from, to)
	if err != nil {
		return ReportOrganization{}, err
	}
	ids, err := s.store.StudentIDs(ctx)
	if err != nil {
		return ReportOrganization{}, err
	}
	claimed := 0
	if len(ids) > 0 && s.iam != nil {
		users, err := s.iam.GetUsersByStudentIDs(ctx, ids)
		if err != nil {
			return ReportOrganization{}, err
		}
		claimed = len(users)
	}
	out.RosterClaimed = int64(claimed)
	out.RosterUnclaimed = out.RosterStudents - out.RosterClaimed
	return out, nil
}
