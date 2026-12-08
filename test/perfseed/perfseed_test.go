package perfseed_test

// Pure validation coverage: the seeder must refuse any target other than the
// 127.0.0.1:15433/algo rehearsal database, and impossible scales.

import (
	"strings"
	"testing"

	"jufe-algo/test/perfseed"
)

func TestValidateDSNEnforcesRehearsalTarget(t *testing.T) {
	good := "postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable"
	if err := perfseed.ValidateDSN(good); err != nil {
		t.Fatalf("good DSN rejected: %v", err)
	}
	bad := []string{
		"",
		"postgres://postgres:postgres@127.0.0.1:5432/algo?sslmode=disable",
		"postgres://postgres:postgres@10.0.0.5:15433/algo?sslmode=disable",
		"postgres://postgres:postgres@127.0.0.1:15433/algo_test?sslmode=disable",
		"mysql://postgres:postgres@127.0.0.1:15433/algo",
	}
	for _, dsn := range bad {
		if err := perfseed.ValidateDSN(dsn); err == nil {
			t.Fatalf("invalid DSN accepted: %q", dsn)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	cfg := perfseed.DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config rejected: %v", err)
	}
	broken := cfg
	broken.Submissions = cfg.Submissions - 1
	if err := broken.Validate(); err == nil || !strings.Contains(err.Error(), "users*") {
		t.Fatalf("mismatched submissions accepted: %v", err)
	}
	broken = cfg
	broken.Samples = 19
	if err := broken.Validate(); err == nil {
		t.Fatal("19 samples accepted, need >= 20")
	}
	broken = cfg
	broken.TeamSize = 11
	if err := broken.Validate(); err == nil {
		t.Fatal("team size 11 accepted, cap is 10")
	}
}
