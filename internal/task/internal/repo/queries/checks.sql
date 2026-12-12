-- TASK 人工确认（task.task_checks）：只存人工确认/覆盖；撤销=删行（08 §2.11 #2）。
-- 复合 FK (task_id,item_id) 由 07 §3.7 保证 item 属于该 task。

-- name: InsertTaskCheck :execrows
INSERT INTO task.task_checks (task_id, item_id, user_id, checked_by, note, checked_at)
VALUES (
    sqlc.arg(task_id)::uuid,
    sqlc.arg(item_id)::uuid,
    sqlc.arg(user_id)::uuid,
    sqlc.arg(checked_by)::uuid,
    sqlc.narg(note),
    sqlc.arg(checked_at)
)
ON CONFLICT (item_id, user_id) DO NOTHING;

-- name: DeleteTaskCheck :execrows
DELETE FROM task.task_checks
WHERE task_id = sqlc.arg(task_id)::uuid
  AND item_id = sqlc.arg(item_id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid;

-- name: CountChecksByTask :one
-- 删除前摘要用：只 COUNT，不拉行（成员 × 题项上限 500×50）。
SELECT count(*) FROM task.task_checks WHERE task_id = sqlc.arg(task_id)::uuid;

-- name: ListChecksByTask :many
-- 判定批量读取：一次取整任务的人工确认（成员 × 项 ≤ 500×50，仍远小于分页阈值）。
SELECT * FROM task.task_checks
WHERE task_id = sqlc.arg(task_id)::uuid
ORDER BY item_id, user_id;

-- name: ListChecksByTaskUsers :many
SELECT * FROM task.task_checks
WHERE task_id = sqlc.arg(task_id)::uuid
  AND user_id = ANY(sqlc.arg(user_ids)::uuid[])
ORDER BY item_id, user_id;

-- name: DeleteTaskChecksByUser :execrows
-- 删号闭环（08 §2.18 / 07 §4）：TASK 域只清该用户的人工确认行；
-- tasks/task_items/task_targets 归创建者所有，成员是实时解析的，不随人删除。
DELETE FROM task.task_checks WHERE user_id = sqlc.arg(user_id)::uuid;
