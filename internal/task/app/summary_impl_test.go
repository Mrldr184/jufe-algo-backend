package app

// R30-5: the target type is a PATH parameter; a malformed value is a request
// shape error -> 400 INVALID_ARGUMENT (the contract only declares 400/401/403/404).

import (
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestNormalizeTargetTypeInvalidIs400(t *testing.T) {
	for _, raw := range []string{"", "BOGUS", "ADMIN", "class team"} {
		_, err := normalizeTargetType(raw)
		perr := problem.AsError(err)
		if perr == nil || perr.Status != 400 || perr.Code != problem.InvalidArgument {
			t.Fatalf("normalizeTargetType(%q) err = %v, want 400 INVALID_ARGUMENT", raw, err)
		}
	}

	for raw, want := range map[string]string{"class": "CLASS", " Team ": "TEAM", "user": "USER"} {
		got, err := normalizeTargetType(raw)
		if err != nil || got != want {
			t.Fatalf("normalizeTargetType(%q) = %q/%v, want %q", raw, got, err, want)
		}
	}
}
