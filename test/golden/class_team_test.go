package golden_test

// W3b-07 — class/team statistics golden tests (08 §1.2 class_detail/team_stats).
//
// The 365-point class series is compared in full: fixed length, ascending dates,
// zero fill, LeetCode excluded (availability declares it), and the per-class
// members/teams blocks.

import (
	"net/http"
	"testing"
)

func TestClassStatisticsGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct {
		classID string
		golden  string
	}{
		{classC1, "class_c1.json"},
		{classC2, "class_c2.json"},
	}
	for _, tc := range cases {
		t.Run(tc.golden, func(t *testing.T) {
			status, body := stack.get(t, "/api/classes/"+tc.classID+"/statistics")
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

func TestTeamStatisticsGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct {
		teamID string
		golden string
	}{
		{teamAlpha, "team_alpha.json"},
		{teamBeta, "team_beta.json"},
		{teamGamma, "team_gamma.json"},
	}
	for _, tc := range cases {
		t.Run(tc.golden, func(t *testing.T) {
			status, body := stack.get(t, "/api/teams/"+tc.teamID+"/statistics")
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

func TestClassAndTeamStatisticsNotFound(t *testing.T) {
	stack := requireStack(t)
	const missing = "0192f0c4-7a3b-7c4d-8e9f-00000000dead"
	status, body := stack.get(t, "/api/classes/"+missing+"/statistics")
	assertProblemStatus(t, status, body, http.StatusNotFound, "NOT_FOUND")
	status, body = stack.get(t, "/api/teams/"+missing+"/statistics")
	assertProblemStatus(t, status, body, http.StatusNotFound, "NOT_FOUND")
}
