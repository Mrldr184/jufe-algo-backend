package domain

import (
	"testing"
	"time"
)

func TestContestPhase(t *testing.T) {
	start := time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	cases := []struct {
		name string
		now  time.Time
		end  *time.Time
		want string
	}{
		{"before", start.Add(-time.Minute), &end, PhaseUpcoming},
		{"running", start.Add(time.Minute), &end, PhaseRunning},
		{"finished", end.Add(time.Minute), &end, PhaseFinished},
		{"open-ended", start.Add(time.Hour), nil, PhaseRunning},
	}
	for _, tc := range cases {
		if got := ContestPhase(start, tc.end, tc.now); got != tc.want {
			t.Fatalf("%s: phase=%s want=%s", tc.name, got, tc.want)
		}
	}
}

func TestValidateRankingScope(t *testing.T) {
	if err := ValidateRankingScope("GLOBAL", ""); err != nil {
		t.Fatalf("global: %v", err)
	}
	if err := ValidateRankingScope("CLASS", "id"); err != nil {
		t.Fatalf("class: %v", err)
	}
	if err := ValidateRankingScope("GLOBAL", "id"); err == nil {
		t.Fatal("global with scope_id accepted")
	}
	if err := ValidateRankingScope("TEAM", ""); err == nil {
		t.Fatal("team without scope_id accepted")
	}
	if err := ValidateRankingScope("BOGUS", ""); err == nil {
		t.Fatal("unknown scope accepted")
	}
}
