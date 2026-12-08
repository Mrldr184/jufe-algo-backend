package achievement

import (
	"context"
	"testing"
	"time"
)

type fakeStore struct {
	rows map[string]map[string]Unlock
}

func newFakeStore() *fakeStore { return &fakeStore{rows: map[string]map[string]Unlock{}} }

func (f *fakeStore) UpsertUnlocks(_ context.Context, userID string, unlocks []Unlock) error {
	if f.rows[userID] == nil {
		f.rows[userID] = map[string]Unlock{}
	}
	for _, unlock := range unlocks {
		if existing, ok := f.rows[userID][unlock.Key]; ok {
			// idempotent: first unlocked_at wins, progress max-merged
			if unlock.Progress > existing.Progress {
				existing.Progress = unlock.Progress
			}
			f.rows[userID][unlock.Key] = existing
			continue
		}
		f.rows[userID][unlock.Key] = unlock
	}
	return nil
}

func (f *fakeStore) ListUnlocks(_ context.Context, userID string) ([]Unlock, error) {
	out := make([]Unlock, 0, len(f.rows[userID]))
	for _, unlock := range f.rows[userID] {
		out = append(out, unlock)
	}
	return out, nil
}

func TestSyncIsIdempotent(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	clockTimes := []time.Time{
		time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}
	index := 0
	service := NewService(store, func() time.Time { index++; return clockTimes[min(index-1, 1)] })

	signals := Signals{TotalAC: 10, PlatformCount: 3, MaxDailyAC: 5}
	first, err := service.Sync(context.Background(), "u1", signals)
	if err != nil || first.Written == 0 {
		t.Fatalf("first sync = %+v, %v", first, err)
	}
	unlockedAt := store.rows["u1"]["ten-ac"].UnlockedAt
	second, err := service.Sync(context.Background(), "u1", signals)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if second.Written != first.Written {
		t.Fatalf("second sync wrote %d, want %d (idempotent rows)", second.Written, first.Written)
	}
	if got := store.rows["u1"]["ten-ac"].UnlockedAt; !got.Equal(unlockedAt) {
		t.Fatalf("unlocked_at moved on re-run: %v -> %v", unlockedAt, got)
	}
	if store.rows["u1"]["ten-ac"].RuleVersion != RuleVersion {
		t.Fatalf("rule_version = %d, want %d", store.rows["u1"]["ten-ac"].RuleVersion, RuleVersion)
	}
	if _, ok := store.rows["u1"]["hundred-ac"]; ok {
		t.Fatal("locked badge persisted")
	}
}

func TestLoadState(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["u1"] = map[string]Unlock{"first-ac": {Key: "first-ac", Progress: 1, RuleVersion: RuleVersion}}
	service := NewService(store, nil)
	state, err := service.Load(context.Background(), "u1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if state.RuleVersionName != RuleVersionName || len(state.Definitions) != 48 {
		t.Fatalf("state = %s / %d defs", state.RuleVersionName, len(state.Definitions))
	}
	if !state.Unlocks["first-ac"].UnlockedAt.IsZero() {
		t.Fatal("synthetic unlock has time")
	}
}
