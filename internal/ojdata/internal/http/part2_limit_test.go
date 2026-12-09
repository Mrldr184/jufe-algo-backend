package http

// R30-6: GET /api/contest-calendar declares limit 1..200 (default 50). The HTTP
// boundary must reject out-of-range values with 400 instead of clamping them.

import (
	"testing"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/problem"
)

func TestResolveCalendarLimit(t *testing.T) {
	cases := []struct {
		name string
		raw  *int
		want int
	}{
		{"absent", nil, app.CalendarDefaultLimit},
		{"explicit zero means default", limitPtr(0), app.CalendarDefaultLimit},
		{"lower bound", limitPtr(1), 1},
		{"upper bound", limitPtr(app.CalendarMaxLimit), app.CalendarMaxLimit},
	}
	for _, tc := range cases {
		got, err := resolveCalendarLimit(tc.raw)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: limit = %d, want %d", tc.name, got, tc.want)
		}
	}

	for _, raw := range []int{-1, app.CalendarMaxLimit + 1} {
		_, err := resolveCalendarLimit(limitPtr(raw))
		perr := problem.AsError(err)
		if perr == nil || perr.Status != 400 || perr.Code != problem.InvalidArgument {
			t.Fatalf("limit=%d err = %v, want 400 INVALID_ARGUMENT", raw, err)
		}
	}
}

func limitPtr(value int) *int { return &value }
