//go:build integration

package perfseed

// Task fixture: 40 ACTIVE tasks, each with one PROBLEM, one COUNT and one MANUAL
// item, cycling through CLASS/TEAM/USER targets, plus a slice of manual checks.

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const checksPerTask = 20

func seedTasks(ctx context.Context, pool *pgxpool.Pool, cfg Config, fx *fixture) error {
	fx.taskIDs = make([]uuid.UUID, cfg.Tasks)
	tasks := make([][]any, 0, cfg.Tasks)
	items := make([][]any, 0, cfg.Tasks*3)
	targets := make([][]any, 0, cfg.Tasks)
	checks := make([][]any, 0, cfg.Tasks*checksPerTask)

	for i := 0; i < cfg.Tasks; i++ {
		taskID := fixtureID("task", i)
		fx.taskIDs[i] = taskID
		startAt := fx.startedAt.Add(-time.Duration(i%20+1) * 24 * time.Hour)
		dueAt := startAt.Add(14 * 24 * time.Hour)
		tasks = append(tasks, []any{
			taskID, fmt.Sprintf("perf-任务%03d", i+1), "perfseed",
			fx.teacherID, "TEACHER", startAt, dueAt, "ACTIVE",
		})
		items = append(items, taskItems(i, taskID, fx)...)
		targets = append(targets, taskTarget(i, taskID, fx))
		checks = append(checks, taskChecks(i, taskID, fx)...)
	}

	if err := copyRows(ctx, pool, []string{"id", "title", "description", "creator_id",
		"creator_role", "start_at", "due_at", "status"}, "task", "tasks", tasks); err != nil {
		return err
	}
	if err := copyRows(ctx, pool, []string{"id", "task_id", "type", "sort", "platform",
		"problem_key", "problem_name", "target_count", "manual_title", "manual_desc"},
		"task", "task_items", items); err != nil {
		return err
	}
	if err := copyRows(ctx, pool, []string{"id", "task_id", "target_type", "target_id"},
		"task", "task_targets", targets); err != nil {
		return err
	}
	return copyRows(ctx, pool, []string{"task_id", "item_id", "user_id", "checked_by",
		"note", "checked_at"}, "task", "task_checks", checks)
}

// taskItems builds the PROBLEM/COUNT/MANUAL triple for one task.
func taskItems(taskIdx int, taskID uuid.UUID, fx *fixture) [][]any {
	spec := fx.platforms[taskIdx%len(fx.platforms)]
	key := spec.key((taskIdx * 7) % KeysPerPlatform)
	problemItem := fixtureID("item", taskIdx*3)
	countItem := fixtureID("item", taskIdx*3+1)
	manualItem := fixtureID("item", taskIdx*3+2)
	return [][]any{
		{problemItem, taskID, "PROBLEM", 0, spec.name, key, "perf " + key, nil, nil, nil},
		{countItem, taskID, "COUNT", 1, nil, nil, nil, 3 + taskIdx%8, nil, nil},
		{manualItem, taskID, "MANUAL", 2, nil, nil, nil, nil, "perf 人工项", "perf 人工项"},
	}
}

// taskTarget cycles CLASS/TEAM/USER so all three target kinds are covered.
func taskTarget(taskIdx int, taskID uuid.UUID, fx *fixture) []any {
	targetID := fixtureID("target", taskIdx)
	switch taskIdx % 3 {
	case 0:
		return []any{targetID, taskID, "CLASS", fx.classIDs[taskIdx%len(fx.classIDs)]}
	case 1:
		return []any{targetID, taskID, "TEAM", fx.teamIDs[taskIdx%len(fx.teamIDs)]}
	default:
		return []any{targetID, taskID, "USER", fx.userIDs[taskIdx%len(fx.userIDs)]}
	}
}

// taskChecks manually checks the MANUAL item of every third task for 20 students.
func taskChecks(taskIdx int, taskID uuid.UUID, fx *fixture) [][]any {
	if taskIdx%3 != 0 {
		return nil
	}
	manualItem := fixtureID("item", taskIdx*3+2)
	rows := make([][]any, 0, checksPerTask)
	for i := 0; i < checksPerTask && i < len(fx.userIDs); i++ {
		rows = append(rows, []any{taskID, manualItem, fx.userIDs[i], fx.teacherID, "perf check", fx.startedAt})
	}
	return rows
}

func copyRows(ctx context.Context, pool *pgxpool.Pool, columns []string, schema, table string, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	src := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) { return rows[i], nil })
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{schema, table}, columns, src); err != nil {
		return fmt.Errorf("perfseed: copy %s.%s: %w", schema, table, err)
	}
	return nil
}
