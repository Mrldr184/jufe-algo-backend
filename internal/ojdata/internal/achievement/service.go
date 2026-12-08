package achievement

import (
	"context"
	"time"
)

// Unlock is one persisted achievement unlock row (ojdata.achievement_unlocks).
type Unlock struct {
	Key         string
	Progress    int
	RuleVersion int
	Source      string
	UnlockedAt  time.Time
	ComputedAt  time.Time
}

// Store persists unlocks. The PostgreSQL implementation lives in OJD's repo
// package; this interface exists so the service is unit-testable without DB.
type Store interface {
	// UpsertUnlocks writes only unlocked badges; it must be idempotent
	// (PK user_id+achievement_key, first unlocked_at wins).
	UpsertUnlocks(ctx context.Context, userID string, unlocks []Unlock) error
	// ListUnlocks returns the user's persisted unlocks.
	ListUnlocks(ctx context.Context, userID string) ([]Unlock, error)
}

// Service evaluates rules and persists unlocks.
type Service struct {
	store Store
	now   func() time.Time
}

// NewService wires the achievement service (now enables deterministic tests).
func NewService(store Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, now: now}
}

// SyncResult reports what one evaluation run persisted.
type SyncResult struct {
	Unlocked int
	Written  int
}

// Sync evaluates every rule for one user and persists newly reached badges.
//
// Idempotent: repeated runs write the same rows (progress is max-merged by the
// store), and already-unlocked badges keep their first unlocked_at.
func (s *Service) Sync(ctx context.Context, userID string, signals Signals) (SyncResult, error) {
	results := EvaluateAll(signals)
	pending := make([]Unlock, 0, len(results))
	for _, result := range results {
		if !result.Unlocked {
			continue
		}
		pending = append(pending, Unlock{
			Key: result.Key, Progress: result.Progress,
			RuleVersion: result.RuleVersion, Source: "ALGO",
			UnlockedAt: s.now(), ComputedAt: s.now(),
		})
	}
	if len(pending) > 0 {
		if err := s.store.UpsertUnlocks(ctx, userID, pending); err != nil {
			return SyncResult{}, err
		}
	}
	return SyncResult{Unlocked: len(pending), Written: len(pending)}, nil
}

// State is the API projection: definitions plus the user's persisted unlocks.
type State struct {
	RuleVersionName string
	Definitions     []Definition
	Unlocks         map[string]Unlock
}

// Load returns definitions and the user's unlocks (single query, no site-wide work).
func (s *Service) Load(ctx context.Context, userID string) (State, error) {
	unlocks, err := s.store.ListUnlocks(ctx, userID)
	if err != nil {
		return State{}, err
	}
	byKey := make(map[string]Unlock, len(unlocks))
	for _, unlock := range unlocks {
		byKey[unlock.Key] = unlock
	}
	return State{RuleVersionName: RuleVersionName, Definitions: All(), Unlocks: byKey}, nil
}
