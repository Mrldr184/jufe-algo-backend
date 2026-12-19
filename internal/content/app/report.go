package app

import (
	"context"
	"time"
)

type ReportStore interface {
	BulletinsCreated(ctx context.Context, from, to time.Time) (int64, error)
}

type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportBulletins(ctx context.Context, from, to time.Time) (int64, error) {
	return s.store.BulletinsCreated(ctx, from, to)
}
