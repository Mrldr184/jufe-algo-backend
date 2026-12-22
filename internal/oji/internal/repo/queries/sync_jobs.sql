-- OJI 同步作业（oj.sync_jobs）读写（W3-A2 / task-62）。
--
-- 关键约束（《数据从哪里来》 / 《数据长什么样》）：
--   · 活跃唯一：部分唯一索引 uq_sync_jobs_active (user_id, COALESCE(platform,''), kind)
--     WHERE status IN ('QUEUED','RUNNING') —— 并发创建只有一行能成功。
--   · 所有状态写回都是 CAS（WHERE status IN (...))，重复推进/回退返回 0 行。
--   · 过期清理把 QUEUED/RUNNING → EXPIRED，从而释放活跃唯一键。
--   · 时间一律用数据库 now()（Go 侧禁止 time.Now，见《测试怎么做》 复杂度与测试规范）。

-- name: InsertSyncJob :one
INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status, requested_by)
VALUES ($1, $2, $3, $4, 'QUEUED', $5)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: GetSyncJobByID :one
SELECT * FROM oj.sync_jobs WHERE id = $1;

-- name: GetActiveSyncJob :one
-- platform 为 NULL 表示「全平台」活跃作业。
SELECT * FROM oj.sync_jobs
WHERE user_id = $1
  AND kind = $2
  AND COALESCE(platform, '') = COALESCE(sqlc.narg('platform'), '')
  AND status IN ('QUEUED', 'RUNNING')
ORDER BY created_at DESC
LIMIT 1;

-- name: ListSyncJobs :many
-- keyset 分页：created_at DESC, id DESC；cursor 两个参数要么都给要么都不给。
-- 调用方传 limit+1 判断是否还有下一页（用例层截断并给出 has_more）。
-- user_id 是精确过滤；user_ids 是姓名/用户名解析出的候选集合，两者同时给出时取交集。
SELECT * FROM oj.sync_jobs
WHERE (sqlc.narg('user_id')::uuid IS NULL OR user_id = sqlc.narg('user_id'))
  AND (sqlc.narg('user_ids')::uuid[] IS NULL OR user_id = ANY(sqlc.narg('user_ids')::uuid[]))
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status'))
  AND (sqlc.narg('kind')::text IS NULL OR kind = sqlc.narg('kind'))
  AND (
    sqlc.narg('cursor_created_at')::timestamptz IS NULL
    OR (created_at, id) < (sqlc.narg('cursor_created_at')::timestamptz, sqlc.narg('cursor_id')::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT $1;

-- name: MarkSyncJobRunning :one
UPDATE oj.sync_jobs
SET status = 'RUNNING', started_at = now(), updated_at = now()
WHERE id = $1 AND status = 'QUEUED'
RETURNING *;

-- name: MarkSyncJobSucceeded :one
UPDATE oj.sync_jobs
SET status = 'SUCCEEDED', finished_at = now(), updated_at = now(),
    error_code = NULL, error_message = NULL
WHERE id = $1 AND status = 'RUNNING'
RETURNING *;

-- name: MarkSyncJobFailed :one
UPDATE oj.sync_jobs
SET status = 'FAILED', finished_at = now(), updated_at = now(),
    error_code = $2, error_message = $3
WHERE id = $1 AND status = 'RUNNING'
RETURNING *;

-- name: SetSyncJobRiverJobID :exec
UPDATE oj.sync_jobs SET river_job_id = $2, updated_at = now() WHERE id = $1;

-- name: ExpireStaleSyncJobs :many
-- 超过 threshold 秒仍未推进的 QUEUED/RUNNING → EXPIRED（释放活跃唯一键）。
UPDATE oj.sync_jobs
SET status = 'EXPIRED', finished_at = now(), updated_at = now(),
    error_code = 'SYNC_JOB_EXPIRED'
WHERE status IN ('QUEUED', 'RUNNING')
  AND created_at < now() - make_interval(secs => $1)
RETURNING *;

-- name: CountActiveSyncJobs :one
SELECT count(*) FROM oj.sync_jobs WHERE user_id = $1 AND status IN ('QUEUED', 'RUNNING');
