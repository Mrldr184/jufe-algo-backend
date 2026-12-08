package golden_test

// W3b-07 — contests/matrix/calendar golden tests (08 §2.16).
//
// The site matrix is deliberately asserted with official_rank_available=false: OJI's
// official-rank pull (W3c-11) is not implemented yet, so the current contract must
// stay honest instead of pretending a rank exists. TODO(W3c-11): add the official
// rank branch once external data lands.

import (
	"net/http"
	"testing"
)

func TestContestsGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct{ name, path, golden string }{
		{"all", "/api/contests?user_id=" + userAlice + "&limit=20", "contests.json"},
		{"finished", "/api/contests?user_id=" + userAlice + "&phase=FINISHED&limit=20", "contests_finished.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t, tc.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

func TestContestMatrixGolden(t *testing.T) {
	stack := requireStack(t)
	status, body := stack.get(t, "/api/contests/"+contestCF+"/matrix")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", status, body)
	}
	stack.assertGoldenJSON(t, body, "matrix.json")
}

func TestContestMatrixNotFound(t *testing.T) {
	stack := requireStack(t)
	status, body := stack.get(t, "/api/contests/0192f0c4-7a3b-7c4d-8e9f-00000000dead/matrix")
	assertProblemStatus(t, status, body, http.StatusNotFound, "NOT_FOUND")
}

func TestContestCalendarGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct{ name, path, golden string }{
		{"all", "/api/contest-calendar?from=2026-12-01&to=2026-12-10&limit=50", "calendar.json"},
		{"running", "/api/contest-calendar?from=2026-12-01&to=2026-12-10&phase=RUNNING&limit=50", "calendar_running.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t, tc.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

func TestContestCalendarValidation(t *testing.T) {
	stack := requireStack(t)
	cases := []struct{ name, path string }{
		{"reversed-range", "/api/contest-calendar?from=2026-12-10&to=2026-12-01"},
		{"bad-phase", "/api/contest-calendar?phase=FUTURE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t, tc.path)
			assertProblemStatus(t, status, body, http.StatusBadRequest, "INVALID_ARGUMENT")
		})
	}

	// The oapi-codegen query binder rejects an unparsable date before the handler.
	// It returns 400, but as text/plain instead of problem+json: recorded as a
	// contract deviation in .tmp/w3/GOLDEN-REPORT.md (the generated wrapper owns
	// this path; the handler's own parameter errors are problem+json).
	if status, body := stack.get(t, "/api/contest-calendar?from=not-a-date"); status != http.StatusBadRequest {
		t.Fatalf("bad date status = %d, want 400; body=%s", status, body)
	}
}
