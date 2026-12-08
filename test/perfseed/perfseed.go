// Package perfseed builds a repeatable performance-baseline fixture for the W4
// TASK judging path (500 users / 200k submissions) and records EXPLAIN plans and
// latency percentiles alongside it.
//
// Safety: it only accepts an explicit DSN for a throwaway PostgreSQL on
// 127.0.0.1:15433 with database "algo" (ValidateDSN refuses everything else) and
// never drops a database. Seeding is idempotent: rows owned by the perf_ / perf-
// prefixes are deleted first and re-created with deterministic UUIDs, so a rerun
// converges to the same fixture.
package perfseed

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// UserPrefix marks fixture users and is the only username prefix cleaned.
	UserPrefix = "perf_"
	// ClassPrefix marks fixture org classes (name prefix).
	ClassPrefix = "perf-"
	// TeamPrefix marks fixture teams (name prefix).
	TeamPrefix = "perf-"
	// TaskPrefix marks fixture tasks (title prefix).
	TaskPrefix = "perf-"

	// PlatformsPerUser is the number of distinct OJ platforms per user.
	PlatformsPerUser = 4
	// KeysPerPlatform is the number of distinct problem keys per user/platform.
	KeysPerPlatform = 20
	// SlotsPerKey is how many submissions each problem key receives.
	SlotsPerKey = 5
	// SubmissionsPerUser is PlatformsPerUser * KeysPerPlatform * SlotsPerKey.
	SubmissionsPerUser = PlatformsPerUser * KeysPerPlatform * SlotsPerKey

	// SpanDays is the submission history span (two years).
	SpanDays = 730
	// WindowDays is the COUNT judging window used by the baseline.
	WindowDays = 30
)

// Config is the fixture scale. Samples is the number of timed runs per query
// (at least 20, per the W4-06 evidence requirement).
type Config struct {
	Users       int
	Classes     int
	Teams       int
	TeamSize    int
	Submissions int
	Tasks       int
	Samples     int
}

// DefaultConfig is the W4-06 baseline: 500 users, 12 classes, 10 teams of 10,
// 200,000 submissions, 40 tasks, 25 latency samples.
func DefaultConfig() Config {
	return Config{
		Users: 500, Classes: 12, Teams: 10, TeamSize: 10,
		Submissions: 500 * SubmissionsPerUser, Tasks: 40, Samples: 25,
	}
}

// Validate rejects shapes the generator cannot express honestly.
func (c Config) Validate() error {
	switch {
	case c.Users < 1:
		return fmt.Errorf("perfseed: users must be > 0")
	case c.Classes < 1:
		return fmt.Errorf("perfseed: classes must be > 0")
	case c.Teams < 1:
		return fmt.Errorf("perfseed: teams must be > 0")
	case c.TeamSize < 1 || c.TeamSize > 10:
		return fmt.Errorf("perfseed: team size must be 1..10, got %d", c.TeamSize)
	case c.Teams*c.TeamSize > c.Users:
		return fmt.Errorf("perfseed: teams*teamSize (%d) exceeds users (%d)", c.Teams*c.TeamSize, c.Users)
	case c.Tasks < 3:
		return fmt.Errorf("perfseed: tasks must be >= 3 to cover all target kinds")
	case c.Samples < 20:
		return fmt.Errorf("perfseed: samples must be >= 20, got %d", c.Samples)
	case c.Submissions != c.Users*SubmissionsPerUser:
		return fmt.Errorf("perfseed: submissions must be users*%d, got %d for %d users",
			SubmissionsPerUser, c.Submissions, c.Users)
	}
	return nil
}

// ValidateDSN enforces the only acceptable target: an explicit postgres DSN on
// loopback port 15433 with database "algo". It never defaults a DSN.
func ValidateDSN(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("perfseed: JUFE_TEST_POSTGRES_DSN is required (127.0.0.1:15433/algo)")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("perfseed: parse DSN: %w", err)
	}
	if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
		return fmt.Errorf("perfseed: DSN scheme must be postgres, got %q", parsed.Scheme)
	}
	host := parsed.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return fmt.Errorf("perfseed: DSN host must be 127.0.0.1/localhost, got %q", host)
	}
	if port := parsed.Port(); port != "15433" {
		return fmt.Errorf("perfseed: DSN port must be 15433, got %q", port)
	}
	if db := strings.TrimPrefix(parsed.Path, "/"); db != "algo" {
		return fmt.Errorf("perfseed: DSN database must be algo, got %q", db)
	}
	return nil
}
