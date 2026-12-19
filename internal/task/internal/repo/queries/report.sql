-- 周期报告：TASK 只读本域计数与到期任务列表。
-- name: ReportTaskCounts :one
SELECT
    (SELECT count(*) FROM task.tasks t WHERE t.created_at >= sqlc.arg(from_at)::timestamptz AND t.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS tasks_created,
    (SELECT count(*) FROM task.tasks t WHERE t.due_at >= sqlc.arg(from_at)::timestamptz AND t.due_at < sqlc.arg(to_at)::timestamptz)::bigint AS tasks_due,
    (SELECT count(*) FROM task.tasks t WHERE t.status = 'ARCHIVED' AND t.archived_at >= sqlc.arg(from_at)::timestamptz AND t.archived_at < sqlc.arg(to_at)::timestamptz)::bigint AS tasks_archived,
    (SELECT count(*) FROM task.task_checks c WHERE c.checked_at >= sqlc.arg(from_at)::timestamptz AND c.checked_at < sqlc.arg(to_at)::timestamptz)::bigint AS manual_checks;

-- name: ReportDueTasks :many
SELECT t.id, t.title, t.status, t.due_at
FROM task.tasks t
WHERE t.due_at >= sqlc.arg(from_at)::timestamptz AND t.due_at < sqlc.arg(to_at)::timestamptz
ORDER BY t.due_at ASC, t.id ASC;
