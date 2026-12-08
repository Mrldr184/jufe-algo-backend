package app

import (
	"context"

	"jufe-algo/internal/task/internal/domain"
)

// Judge is the ONLY completion entry point (R-W4-1): detail/progress/
// statistics/target-summary/badge all call it. There is no cache, no TTL and
// no invalidator — facts are read from OJD on every call.
type Judge struct {
	checks CheckRepo
	source JudgeSource
}

// NewJudge wires the judging engine.
func NewJudge(checks CheckRepo, source JudgeSource) *Judge {
	return &Judge{checks: checks, source: source}
}

// Judge computes every member's completion on one task.
//
// Batch shape (hard constraint from the OJD perf baseline, .tmp/w4/perf/
// PERF-BASELINE.md, 500 users / 200k submissions / real PG):
//   - PROBLEM items are grouped by platform: ONE SolvedKeys([all members],
//     platform, union of that platform's keys) per platform — never per item;
//   - COUNT items share the task window, so ONE
//     CountDistinctACInWindow([all members], start_at, due_at) total;
//   - MANUAL items hit no port (task_checks only).
//
// Therefore one Judge call = len(distinct platforms) + 1 OJD calls when the
// task has a COUNT item, else len(distinct platforms). Measured batch P95:
// SolvedKeys 5.84ms (500 users), CountDistinctACInWindow 3.79ms (500 users),
// single class 1.56ms / 1.04ms — O(平台数+1) is what keeps a class-wide
// statistics request inside a few tens of milliseconds.
func (j *Judge) Judge(ctx context.Context, task domain.Task, members []domain.Member) (domain.Judgement, error) {
	if len(members) == 0 || len(task.Items) == 0 {
		return domain.Aggregate(task.Items, members, nil, nil, nil), nil
	}
	checks, err := j.checks.ListByTask(ctx, task.ID)
	if err != nil {
		return domain.Judgement{}, err
	}
	userIDs := memberIDs(members)
	solved, err := j.solvedKeys(ctx, task.Items, userIDs)
	if err != nil {
		return domain.Judgement{}, err
	}
	windowAC, err := j.windowAC(ctx, task, userIDs)
	if err != nil {
		return domain.Judgement{}, err
	}
	return domain.Aggregate(task.Items, members, checks, solved, windowAC), nil
}

// solvedKeys fetches career AC per platform (one call per distinct platform).
func (j *Judge) solvedKeys(ctx context.Context, items []domain.Item, userIDs []string) (map[string]map[string]bool, error) {
	solved := make(map[string]map[string]bool, len(userIDs))
	for platform, keys := range problemKeysByPlatform(items) {
		result, err := j.source.SolvedKeys(ctx, userIDs, platform, keys)
		if err != nil {
			return nil, err
		}
		for userID, hits := range result {
			for key, ok := range hits {
				if !ok {
					continue
				}
				if solved[userID] == nil {
					solved[userID] = make(map[string]bool)
				}
				solved[userID][domain.ProblemRef(platform, key)] = true
			}
		}
	}
	return solved, nil
}

// windowAC fetches the distinct AC count in [start_at, due_at) once.
func (j *Judge) windowAC(ctx context.Context, task domain.Task, userIDs []string) (map[string]int, error) {
	if !hasCountItem(task.Items) {
		return map[string]int{}, nil
	}
	return j.source.CountDistinctACInWindow(ctx, userIDs, task.StartAt, task.DueAt)
}

// problemKeysByPlatform groups PROBLEM item keys per stored platform enum.
func problemKeysByPlatform(items []domain.Item) map[string][]string {
	grouped := make(map[string][]string, 5)
	seen := make(map[string]map[string]bool, 5)
	for _, item := range items {
		if item.Type != domain.ItemTypeProblem {
			continue
		}
		if seen[item.Platform] == nil {
			seen[item.Platform] = make(map[string]bool)
		}
		if seen[item.Platform][item.ProblemKey] {
			continue
		}
		seen[item.Platform][item.ProblemKey] = true
		grouped[item.Platform] = append(grouped[item.Platform], item.ProblemKey)
	}
	return grouped
}

func hasCountItem(items []domain.Item) bool {
	for _, item := range items {
		if item.IsCount() {
			return true
		}
	}
	return false
}

func memberIDs(members []domain.Member) []string {
	ids := make([]string, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	return ids
}
