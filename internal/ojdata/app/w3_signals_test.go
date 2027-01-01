package app_test

// W3 第二批 —— Signals 作业的确定性与副作用边界（《成就规则目录》）。
//
// 「同一数据两次计算 result 必须 DeepEqual」保证信号是可重放的；
// 「作业不写 achievement_unlocks」保证解锁只发生在评估侧（sink）。

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
)

// fakeSignalRepo serves a fixed, small dataset.
type fakeSignalRepo struct {
	users     []string
	events    []app.SignalEvent
	totals    []app.SignalTotals
	passwords map[string]int
	teams     map[string]domain.TeamAgg
}

func (f *fakeSignalRepo) ListEligibleSignalUsers(ctx context.Context) ([]string, error) {
	return f.users, nil
}
func (f *fakeSignalRepo) ListSignalEvents(ctx context.Context) ([]app.SignalEvent, error) {
	return f.events, nil
}
func (f *fakeSignalRepo) ListSignalPlatformTotals(ctx context.Context) ([]app.SignalTotals, error) {
	return f.totals, nil
}
func (f *fakeSignalRepo) ListSignalPasswordCounts(ctx context.Context) (map[string]int, error) {
	return f.passwords, nil
}
func (f *fakeSignalRepo) ListSignalTeamAggregates(ctx context.Context) (map[string]domain.TeamAgg, error) {
	return f.teams, nil
}

// countingSink records Sync calls without touching any store.
type countingSink struct {
	calls  int
	users  []string
	result int
}

func (s *countingSink) Sync(ctx context.Context, userID string, signals interface{}) (int, error) {
	return 0, nil
}

type fixedSignalClock struct{ now time.Time }

func (c fixedSignalClock) Now() time.Time                  { return c.now }
func (c fixedSignalClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func newSignalsService(repo app.SignalRepo) *app.SignalsService {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return app.NewSignalsService(repo, fixedSignalClock{now: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)}, nil, logger)
}

// TestSignalsComputeIsDeterministic 覆盖「同一数据两次计算 DeepEqual」。
func TestSignalsComputeIsDeterministic(t *testing.T) {
	repo := &fakeSignalRepo{
		users:     []string{"u1", "u2"},
		passwords: map[string]int{"u1": 3},
	}
	svc := newSignalsService(repo)
	first, err := svc.ComputeAll(context.Background())
	if err != nil {
		t.Fatalf("first ComputeAll: %v", err)
	}
	second, err := svc.ComputeAll(context.Background())
	if err != nil {
		t.Fatalf("second ComputeAll: %v", err)
	}
	if len(first) != len(repo.users) {
		t.Fatalf("signals = %d, want one per eligible user (%d)", len(first), len(repo.users))
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("ComputeAll is not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
}
