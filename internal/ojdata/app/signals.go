package app

// Achievement Signals read-model job (SIGNALS-SPEC): compute every eligible
// user's Signals, fill the site-wide distribution fields, then hand each set to
// the achievement writer (injected sink). Distribution is never persisted.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"

	"jufe-algo/internal/platform/clock"
)

// SignalEvent is one submission row joined with its user.
type SignalEvent struct {
	UserID string
	Event  domain.Event
}

// SignalTotals is one user/platform lifetime aggregate row.
type SignalTotals struct {
	UserID   string
	Platform domain.PlatformTotal
}

// SignalRepo loads the raw inputs of the Signals computation.
type SignalRepo interface {
	ListEligibleSignalUsers(ctx context.Context) ([]string, error)
	ListSignalEvents(ctx context.Context) ([]SignalEvent, error)
	ListSignalPlatformTotals(ctx context.Context) ([]SignalTotals, error)
	ListSignalPasswordCounts(ctx context.Context) (map[string]int, error)
	ListSignalTeamAggregates(ctx context.Context) (map[string]domain.TeamAgg, error)
}

// SignalSink writes achievement unlocks for one user (idempotent).
type SignalSink interface {
	Sync(ctx context.Context, userID string, signals achievement.Signals) (achievement.SyncResult, error)
}

// SignalRun summarises one job run.
type SignalRun struct {
	Users    int
	Unlocked int
}

// SignalsService computes and publishes Signals.
type SignalsService struct {
	repo  SignalRepo
	clock clock.Clock
	sink  SignalSink
	log   *slog.Logger
}

// NewSignalsService builds the Signals job (sink may be nil for dry runs).
func NewSignalsService(repo SignalRepo, clock clock.Clock, sink SignalSink, log *slog.Logger) *SignalsService {
	if log == nil {
		log = slog.Default()
	}
	return &SignalsService{repo: repo, clock: clock, sink: sink, log: log}
}

// ComputeAll builds the Signals for every eligible user (distribution applied).
func (s *SignalsService) ComputeAll(ctx context.Context) ([]achievement.Signals, error) {
	userIDs, err := s.repo.ListEligibleSignalUsers(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.repo.ListSignalEvents(ctx)
	if err != nil {
		return nil, err
	}
	totals, err := s.repo.ListSignalPlatformTotals(ctx)
	if err != nil {
		return nil, err
	}
	passwords, err := s.repo.ListSignalPasswordCounts(ctx)
	if err != nil {
		return nil, err
	}
	teams, err := s.repo.ListSignalTeamAggregates(ctx)
	if err != nil {
		return nil, err
	}
	eventsByUser := make(map[string][]domain.Event, len(userIDs))
	for _, item := range events {
		eventsByUser[item.UserID] = append(eventsByUser[item.UserID], item.Event)
	}
	platformsByUser := make(map[string][]domain.PlatformTotal, len(userIDs))
	for _, item := range totals {
		platformsByUser[item.UserID] = append(platformsByUser[item.UserID], item.Platform)
	}
	now := s.clock.Now()
	facts := make([]domain.Facts, 0, len(userIDs))
	for _, userID := range userIDs {
		signals, userFacts := domain.ComputeUser(domain.UserInput{
			UserID: userID, PasswordChangeCount: passwords[userID],
			Platforms: platformsByUser[userID], Events: eventsByUser[userID],
			Team: teams[userID],
		}, now)
		userFacts.UserID = userID
		facts = append(facts, userFacts)
		_ = signals
	}
	distributed := domain.ApplyDistribution(facts)
	for i := range facts {
		facts[i].Signals = distributed[i]
	}
	out := make([]achievement.Signals, 0, len(facts))
	for _, fact := range facts {
		out = append(out, fact.Signals)
	}
	return out, nil
}

// Run computes Signals, publishes unlocks and reports the run summary.
func (s *SignalsService) Run(ctx context.Context) (SignalRun, error) {
	signals, err := s.ComputeAll(ctx)
	if err != nil {
		return SignalRun{}, err
	}
	run := SignalRun{Users: len(signals)}
	if s.sink == nil {
		return run, nil
	}
	// Re-read the ordered user ids so index alignment is explicit.
	userIDs, err := s.repo.ListEligibleSignalUsers(ctx)
	if err != nil {
		return SignalRun{}, err
	}
	if len(userIDs) != len(signals) {
		return SignalRun{}, fmt.Errorf("signals: user list changed during run")
	}
	for i, userID := range userIDs {
		result, err := s.sink.Sync(ctx, userID, signals[i])
		if err != nil {
			return SignalRun{}, fmt.Errorf("signals: sync %s: %w", userID, err)
		}
		run.Unlocked += result.Unlocked
	}
	s.log.Info("ojdata: signals published", "users", run.Users, "unlocked", run.Unlocked)
	return run, nil
}

var _ = time.Now
