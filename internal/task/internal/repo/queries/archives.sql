-- TASK 归档快照（task.task_archives）：归档事务内构建，ARCHIVED 的统计/进度/汇总只读它（R-W4-4）。

-- name: InsertTaskArchive :exec
INSERT INTO task.task_archives (task_id, snapshot, archived_by, archived_at)
VALUES (
    sqlc.arg(task_id)::uuid,
    sqlc.arg(snapshot)::jsonb,
    sqlc.arg(archived_by)::uuid,
    sqlc.arg(archived_at)
);

-- name: GetTaskArchive :one
SELECT * FROM task.task_archives WHERE task_id = sqlc.arg(task_id)::uuid;
