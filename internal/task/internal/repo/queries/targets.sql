-- TASK 布置对象（task.task_targets）：CLASS/TEAM/USER 混选，唯一 (task_id,target_type,target_id)。
-- 成员不落库，按当前班级/团队实时解析（08 §2.11 #3 / R-W4-3）。

-- name: InsertTaskTarget :exec
INSERT INTO task.task_targets (id, task_id, target_type, target_id)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(task_id)::uuid, sqlc.arg(target_type), sqlc.arg(target_id)::uuid);

-- name: ListTargetsByTask :many
SELECT * FROM task.task_targets
WHERE task_id = sqlc.arg(task_id)::uuid
ORDER BY target_type, target_id;

-- name: ListTargetsByTaskIDs :many
SELECT * FROM task.task_targets
WHERE task_id = ANY(sqlc.arg(task_ids)::uuid[])
ORDER BY task_id, target_type, target_id;

-- name: TaskTargetExists :one
-- 某人/某班/某队是否出现在任何任务的布置对象里（红点/汇总的快速前置判断）。
SELECT EXISTS (
    SELECT 1 FROM task.task_targets
    WHERE target_type = sqlc.arg(target_type)
      AND target_id = sqlc.arg(target_id)::uuid
);
