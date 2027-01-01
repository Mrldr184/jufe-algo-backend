package app_test

// W3 signals defect regression tests at the service boundary (GOLDEN-REPORT D1/D2/
// D3/D5). The fake repo hands the Signals job exactly what the SQL read model hands
// it in production: stored verdict enums (WRONG_ANSWER/COMPILE_ERROR), lifetime
// platform aggregates and the per-member team aggregate. The job must normalize the
// verdict, fill every lifetime field, and use career AC for the team numerator.

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/achievement"
	"jufe-algo/internal/ojdata/internal/domain"
)

type fixSignalRepo struct {
	users  []string
	events []app.SignalEvent
	totals []app.SignalTotals
	teams  map[string]domain.TeamAgg
}

func (f *fixSignalRepo) ListEligibleSignalUsers(context.Context) ([]string, error) {
	return f.users, nil
}
func (f *fixSignalRepo) ListSignalEvents(context.Context) ([]app.SignalEvent, error) {
	return f.events, nil
}
func (f *fixSignalRepo) ListSignalPlatformTotals(context.Context) ([]app.SignalTotals, error) {
	return f.totals, nil
}
func (f *fixSignalRepo) ListSignalPasswordCounts(context.Context) (map[string]int, error) {
	return map[string]int{}, nil
}
func (f *fixSignalRepo) ListSignalTeamAggregates(context.Context) (map[string]domain.TeamAgg, error) {
	return f.teams, nil
}

type fixClock struct{ now time.Time }

func (c fixClock) Now() time.Time                  { return c.now }
func (c fixClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func fixSignalAt(day, hour, minute int) time.Time {
	return time.Date(2026, 11, day, hour, minute, 0, 0, domain.Shanghai).UTC()
}

func fixSignalsFor(t *testing.T, repo app.SignalRepo) achievement.Signals {
	t.Helper()
	clock := fixClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, domain.Shanghai)}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := app.NewSignalsService(repo, clock, nil, logger)
	signals, err := service.ComputeAll(context.Background())
	if err != nil {
		t.Fatalf("ComputeAll: %v", err)
	}
	if len(signals) != 1 {
		t.Fatalf("signals = %d, want 1", len(signals))
	}
	return signals[0]
}

// TestFixSignalsServiceInputs feeds one adversarial user through SignalsService:
// stored verdicts, a 04:30 submission, WA/CE history and a team aggregate built
// from career AC. All D1/D2/D3/D5 fields must be filled consistently.
func TestFixSignalsServiceInputs(t *testing.T) {
	events := make([]app.SignalEvent, 0, 30)
	// 8 stored WRONG_ANSWER rows inside one hour and one AC.
	for i := 0; i < 8; i++ {
		events = append(events, app.SignalEvent{UserID: "u1", Event: domain.Event{
			ProblemKey: "cf-1-A", Verdict: "WRONG_ANSWER", At: fixSignalAt(1, 10, i),
		}})
	}
	events = append(events, app.SignalEvent{UserID: "u1", Event: domain.Event{
		ProblemKey: "cf-1-A", Verdict: "AC", At: fixSignalAt(1, 11, 0),
	}})
	// 10 COMPILE_ERROR rows (G#11).
	for i := 0; i < 10; i++ {
		events = append(events, app.SignalEvent{UserID: "u1", Event: domain.Event{
			ProblemKey: "cf-2-B", Verdict: "COMPILE_ERROR", At: fixSignalAt(2, 9, i),
		}})
	}
	// 04:30 submission (G#14, any verdict).
	events = append(events, app.SignalEvent{UserID: "u1", Event: domain.Event{
		ProblemKey: "cf-3-C", Verdict: "WRONG_ANSWER", At: fixSignalAt(3, 4, 30),
	}})

	repo := &fixSignalRepo{
		users:  []string{"u1"},
		events: events,
		totals: []app.SignalTotals{
			{UserID: "u1", Platform: domain.PlatformTotal{
				Platform: "CODEFORCES", Solved: 3, TotalSubmit: 10, ACSubmit: 1}},
			{UserID: "u1", Platform: domain.PlatformTotal{
				Platform: "LEETCODE", Solved: 1, TotalAC: 5, TotalSubmit: 30, ACSubmit: 5}},
		},
		teams: map[string]domain.TeamAgg{"u1": {TeamAC: 10, TeamWA: 10}},
	}
	signals := fixSignalsFor(t, repo)

	if signals.TotalWA != 9 {
		t.Errorf("TotalWA = %d, want 9", signals.TotalWA)
	}
	if signals.TotalCE != 10 {
		t.Errorf("TotalCE = %d, want 10", signals.TotalCE)
	}
	if !signals.SubmitAt4 {
		t.Error("SubmitAt4 = false, want true (04:30 submission)")
	}
	if signals.MaxWAIn1h != 8 {
		t.Errorf("MaxWAIn1h = %d, want 8", signals.MaxWAIn1h)
	}
	// career AC = 3 non-LeetCode solved + GREATEST(5, 1) = 8 (《统计怎么算》).
	if signals.TotalAC != 8 {
		t.Errorf("TotalAC = %d, want 8", signals.TotalAC)
	}
	if signals.MemberAC != 8 {
		t.Errorf("MemberAC = %d, want 8 (career AC, not 3 solved rows)", signals.MemberAC)
	}
	if signals.MemberWA != 9 {
		t.Errorf("MemberWA = %d, want 9", signals.MemberWA)
	}
	if signals.MemberSubmit != 40 {
		t.Errorf("MemberSubmit = %d, want 40 (10 CF + 30 LeetCode submits)", signals.MemberSubmit)
	}

	for _, key := range []string{"luogu-at-four", "compiler-victim", "hands-off"} {
		def, ok := achievement.DefinitionByKey(key)
		if !ok {
			t.Fatalf("unknown rule %q", key)
		}
		if unlocked, progress := def.Evaluate(signals); !unlocked {
			t.Errorf("%s unlocked = false (progress %d), want true", key, progress)
		}
	}
	// 8/10 AC = 80%: solo-carry unlocks; 9/10 WA = 90%: little-jail-bro unlocks.
	for _, key := range []string{"solo-carry-double-pit", "little-jail-bro"} {
		def, ok := achievement.DefinitionByKey(key)
		if !ok {
			t.Fatalf("unknown rule %q", key)
		}
		if unlocked, progress := def.Evaluate(signals); !unlocked {
			t.Errorf("%s unlocked = false (progress %d), want true", key, progress)
		}
	}
}
