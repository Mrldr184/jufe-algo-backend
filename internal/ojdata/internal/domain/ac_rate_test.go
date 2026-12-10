package domain_test

// 08 §1 period_ac_rate pure rule: AC submission rows over submission rows, with a
// null (not zero) result when the denominator is empty.

import (
	"testing"

	"jufe-algo/internal/ojdata/internal/domain"
)

func TestACRate(t *testing.T) {
	cases := []struct {
		name    string
		ac      int64
		submits int64
		wantNil bool
		want    float64
	}{
		{"zero denominator is null", 0, 0, true, 0},
		{"no AC yet", 0, 5, false, 0},
		{"half", 3, 6, false, 0.5},
		{"submission-level ratio", 4, 5, false, 0.8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.ACRate(tc.ac, tc.submits)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("ACRate(%d, %d) = %v, want nil", tc.ac, tc.submits, *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("ACRate(%d, %d) = nil, want %v", tc.ac, tc.submits, tc.want)
			}
			if *got != tc.want {
				t.Fatalf("ACRate(%d, %d) = %v, want %v", tc.ac, tc.submits, *got, tc.want)
			}
		})
	}
}
