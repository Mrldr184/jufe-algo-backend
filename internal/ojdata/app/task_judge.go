package app

// TASK judging read port (08 §2.11-2 / 06 W4-04).
//
// TASK decides PROBLEM/COUNT items against OJD facts. It must not read the ojdata
// schema itself (ADR-019), so this domain exposes the two narrow batch reads it
// needs. Both are read-only and never write.

import (
	"context"
	"time"
)

// TaskJudgeSource is the narrow batch read port for TASK's judging engine.
//
// Contract:
//   - One call covers every requested user; callers must never fan out per user.
//   - Empty input returns an empty map without touching the database.
//   - An absent user key means "no matching rows"; callers treat it as an empty
//     set / zero count.
type TaskJudgeSource interface {
	// SolvedKeys returns, per user, the problem keys AC'd on platform. It reads
	// the ojdata.v_solved_problems view only, so ACs earned before a task was
	// assigned still count (08 §2.11-2 "布置前 AC 也算").
	SolvedKeys(ctx context.Context, userIDs []string, platform string, keys []string) (map[string]map[string]bool, error)

	// CountDistinctACInWindow returns, per user, the number of distinct
	// (platform, problem_key) ACs inside the half-open window [from, to). It reads
	// ojdata.submissions only and excludes LEETCODE inside SQL because LeetCode is
	// not a valid COUNT option (08 §2.11-2).
	CountDistinctACInWindow(ctx context.Context, userIDs []string, from, to time.Time) (map[string]int, error)
}
