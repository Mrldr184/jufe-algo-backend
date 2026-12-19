package app

import (
	"context"
	"time"
)

// ReportTeamActivity is TEAM's read-only projection for the admin period report.
type ReportTeamActivity struct {
	TeamsActive, TeamsCreated                                int64
	MembersJoined, ApplicationsCreated, ApplicationsApproved int64
}

type ReportStore interface {
	TeamActivity(ctx context.Context, from, to time.Time) (ReportTeamActivity, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportTeamActivity(ctx context.Context, from, to time.Time) (ReportTeamActivity, error) {
	return s.store.TeamActivity(ctx, from, to)
}
