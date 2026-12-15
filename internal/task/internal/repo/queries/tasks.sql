-- TASK 任务主体（task.tasks）：ACTIVE→ARCHIVED 单向状态机（《接口怎么走》）。
-- 归档只改状态；删除是物理删除（级联 4 张子表），归档≠删除。CAS 语义由 WHERE status='ACTIVE' 保证（R-W4-5）。

-- name: CreateTask :one
INSERT INTO task.tasks (id, title, description, creator_id, creator_role, start_at, due_at, status)
VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(title),
    sqlc.arg(description),
    sqlc.arg(creator_id)::uuid,
    sqlc.arg(creator_role),
    sqlc.arg(start_at),
    sqlc.arg(due_at),
    'ACTIVE'
)
RETURNING *;

-- name: GetTaskByID :one
SELECT * FROM task.tasks WHERE id = sqlc.arg(id)::uuid;

-- name: LockTaskByID :one
-- 归档/修改/人工确认三入口的事务内行锁（R-W4-5）：锁内重读状态与明细。
SELECT * FROM task.tasks WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: ListTasks :many
-- staff 全量列表：只按 status 过滤；creator_id / (target_type,target_id) 为可选收窄条件。
SELECT * FROM task.tasks
WHERE status = ANY(sqlc.arg(statuses)::text[])
  AND (sqlc.narg(creator_id)::uuid IS NULL OR creator_id = sqlc.narg(creator_id)::uuid)
  AND (
      sqlc.narg(target_type)::text IS NULL
      OR EXISTS (
          SELECT 1 FROM task.task_targets tt
          WHERE tt.task_id = task.tasks.id
            AND tt.target_type = sqlc.narg(target_type)::text
            AND tt.target_id = sqlc.narg(target_id)::uuid
      )
  )
  AND (
      sqlc.narg(before_created_at)::timestamptz IS NULL
      OR created_at < sqlc.narg(before_created_at)::timestamptz
      OR (created_at = sqlc.narg(before_created_at)::timestamptz AND id < sqlc.narg(before_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(limit_count)::int;

-- name: ListMemberTasks :many
-- 学生/成员视角：「布置给我」= 命中本人 user，或本人当前班级/团队；再按可选对象收窄。
-- 空数组 = 该分支不命中（ANY('{}') 恒假），因此 class_ids/team_ids 允许为空。
SELECT DISTINCT t.* FROM task.tasks t
JOIN task.task_targets tt ON tt.task_id = t.id
WHERE t.status = ANY(sqlc.arg(statuses)::text[])
  AND (
      (tt.target_type = 'USER' AND tt.target_id = sqlc.arg(user_id)::uuid)
      OR (tt.target_type = 'CLASS' AND tt.target_id = ANY(sqlc.arg(class_ids)::uuid[]))
      OR (tt.target_type = 'TEAM' AND tt.target_id = ANY(sqlc.arg(team_ids)::uuid[]))
  )
  AND (
      sqlc.narg(target_type)::text IS NULL
      OR EXISTS (
          SELECT 1 FROM task.task_targets tt2
          WHERE tt2.task_id = t.id
            AND tt2.target_type = sqlc.narg(target_type)::text
            AND tt2.target_id = sqlc.narg(target_id)::uuid
      )
  )
  AND (
      sqlc.narg(before_created_at)::timestamptz IS NULL
      OR t.created_at < sqlc.narg(before_created_at)::timestamptz
      OR (t.created_at = sqlc.narg(before_created_at)::timestamptz AND t.id < sqlc.narg(before_id)::uuid)
  )
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit_count)::int;

-- name: ListTasksByTarget :many
-- 对象任务汇总：某班级/团队/用户被布置的任务（status 过滤 + keyset 分页）。
SELECT DISTINCT t.* FROM task.tasks t
JOIN task.task_targets tt ON tt.task_id = t.id
WHERE tt.target_type = sqlc.arg(target_type)
  AND tt.target_id = sqlc.arg(target_id)::uuid
  AND t.status = ANY(sqlc.arg(statuses)::text[])
  AND (
      sqlc.narg(before_created_at)::timestamptz IS NULL
      OR t.created_at < sqlc.narg(before_created_at)::timestamptz
      OR (t.created_at = sqlc.narg(before_created_at)::timestamptz AND t.id < sqlc.narg(before_id)::uuid)
  )
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg(limit_count)::int;

-- name: UpdateTaskStatusCAS :one
-- 归档 CAS：只有 ACTIVE 行会更新；0 行 = 已被并发归档（调用方返回 409）。
UPDATE task.tasks
SET status = sqlc.arg(status),
    archived_by = sqlc.arg(archived_by)::uuid,
    archived_at = sqlc.arg(archived_at),
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND status = 'ACTIVE'
RETURNING *;

-- name: DeleteTask :execrows
-- 硬删除（负责人拍板）：4 张子表外键全部 ON DELETE CASCADE
-- （task_items → task_checks 由复合 FK 传递），任务域外无外键引用 task.*。
DELETE FROM task.tasks WHERE id = sqlc.arg(id)::uuid;

-- name: ListActiveTargetIDsByType :many
-- 团队归属反查：TASK 不能读 team schema，只能拿到 ACTIVE 任务引用过的团队 id，
-- 再经 TeamDirectory.ListTeamMembers 判断「哪些团队包含本人」（R-W4-3 只提供这 2 个方法）。
SELECT DISTINCT tt.target_id FROM task.task_targets tt
JOIN task.tasks t ON t.id = tt.task_id
WHERE tt.target_type = sqlc.arg(target_type)
  AND t.status = 'ACTIVE';
