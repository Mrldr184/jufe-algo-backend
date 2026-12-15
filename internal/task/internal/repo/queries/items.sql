-- TASK 任务项（task.task_items）：三层类型由 《数据长什么样》 的 CHECK 兜底，应用层先校验。
-- 单任务 ≤50 项，按行插入（sqlc 无 DBTX 级 CopyFrom，50 行在同一个事务里成本可忽略）。

-- name: InsertTaskItem :exec
INSERT INTO task.task_items (
    id, task_id, type, sort, platform, problem_key, problem_name, problem_url,
    target_count, manual_title, manual_desc
)
VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(task_id)::uuid,
    sqlc.arg(type),
    sqlc.arg(sort)::int,
    sqlc.narg(platform),
    sqlc.narg(problem_key),
    sqlc.narg(problem_name),
    sqlc.narg(problem_url),
    sqlc.narg(target_count)::int,
    sqlc.narg(manual_title),
    sqlc.narg(manual_desc)
);

-- name: ListItemsByTask :many
SELECT * FROM task.task_items
WHERE task_id = sqlc.arg(task_id)::uuid
ORDER BY sort, id;

-- name: ListItemsByTaskIDs :many
-- 列表/对象汇总批量取项（避免逐任务 N+1）。
SELECT * FROM task.task_items
WHERE task_id = ANY(sqlc.arg(task_ids)::uuid[])
ORDER BY task_id, sort, id;
