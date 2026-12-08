package golden_test

// W3b-07 — personal metrics golden tests (08 §1: career/week/today/heatmap/platforms).
//
// All expected values are derived by hand in testdata/NOTES.md from the fixture in
// fixture_test.go; the tests only move JSON over the real HTTP surface.

import (
	"net/http"
	"testing"
)

func TestPersonalStatisticsGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct {
		period string
		golden string
	}{
		{"career", "statistics_career.json"},
		{"week", "statistics_week.json"},
		{"today", "statistics_today.json"},
		{"month", "statistics_month.json"},
		{"year", "statistics_year.json"},
	}
	for _, tc := range cases {
		t.Run(tc.period, func(t *testing.T) {
			status, body := stack.get(t, "/api/users/"+userAlice+"/statistics?period="+tc.period)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

// TestPersonalStatisticsUnknownPeriodFallsBackToCareer pins the contract's period
// normalisation: unknown values are CAREER, never an error (08 §2.10-1 lists five
// periods; the handler historically normalises instead of rejecting).
func TestPersonalStatisticsUnknownPeriodFallsBackToCareer(t *testing.T) {
	stack := requireStack(t)
	status, body := stack.get(t, "/api/users/"+userAlice+"/statistics?period=fortnight")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", status, body)
	}
	stack.assertGoldenJSON(t, body, "statistics_career.json")
}

func TestPersonalHeatmapGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct {
		mode   string
		golden string
	}{
		{"submit", "heatmap_submit.json"},
		{"ac", "heatmap_ac.json"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			status, body := stack.get(t,
				"/api/users/"+userAlice+"/statistics/heatmap?from=2026-12-01&to=2026-12-08&mode="+tc.mode)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

// TestPersonalHeatmapRangeValidation covers the two documented range errors
// (domain.ValidateRange: to>=from, at most 366 days) as HTTP 400 INVALID_ARGUMENT.
func TestPersonalHeatmapRangeValidation(t *testing.T) {
	stack := requireStack(t)
	cases := []struct{ name, from, to string }{
		{"reversed", "2026-12-08", "2026-12-01"},
		{"too_long", "2025-01-01", "2026-12-08"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t,
				"/api/users/"+userAlice+"/statistics/heatmap?from="+tc.from+"&to="+tc.to+"&mode=submit")
			assertProblemStatus(t, status, body, http.StatusBadRequest, "INVALID_ARGUMENT")
		})
	}
}

func TestPersonalPlatformsGolden(t *testing.T) {
	stack := requireStack(t)
	status, body := stack.get(t, "/api/users/"+userAlice+"/statistics/platforms")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", status, body)
	}
	stack.assertGoldenJSON(t, body, "platforms.json")
}
