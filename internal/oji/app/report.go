package app

import (
	"context"
	"time"
)

// ReportBinding is one platform's eligible bound-member count in the current state.
type ReportBinding struct {
	Platform     string
	BoundMembers int64
}

// ReportSourceHealth mirrors oj.source_health without the free-form error detail.
type ReportSourceHealth struct {
	Platform, Status                    string
	LastUpstreamAt                      *time.Time
	ConsecutiveEmpty, ConsecutiveFailed int64
}

// ReportOJIState is OJI's current-state snapshot (bindings + source health).
type ReportOJIState struct {
	Bindings     []ReportBinding
	SourceHealth []ReportSourceHealth
}

// ReportOJIWindow is OJI's windowed activity projection.
type ReportOJIWindow struct {
	SyncJobsCreated, SyncJobsSucceeded, SyncJobsFailed int64
	PluginRunsStarted, PluginRunsFailed                int64
	BindingsTouched                                    int64
}

type ReportStore interface {
	ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (ReportOJIState, error)
	ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (ReportOJIWindow, error)
}

// ReportService exposes OJI's read-only period-report sources to the ADM orchestrator.
type ReportService struct{ store ReportStore }

func NewReportService(store ReportStore) *ReportService { return &ReportService{store: store} }

func (s *ReportService) ReportOJIState(ctx context.Context, eligibleUserIDs []string, now time.Time) (ReportOJIState, error) {
	return s.store.ReportOJIState(ctx, eligibleUserIDs, now)
}

func (s *ReportService) ReportOJIWindow(ctx context.Context, eligibleUserIDs []string, from, to time.Time) (ReportOJIWindow, error) {
	return s.store.ReportOJIWindow(ctx, eligibleUserIDs, from, to)
}
