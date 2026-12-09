-- EXP 导出作业（export.export_jobs）。
-- 语义来源：07 §3.10、08 §2.15 / §3（export_job 状态机 QUEUED→RUNNING→SUCCEEDED/FAILED）。
-- 约定：
--   · 状态推进一律 CAS（WHERE status=...），重复推进返回 0 行。
--   · 幂等键不在本表：唯一来源是共享内核的幂等中间件表（08 §2.15 #1）。
--   · 过期时间在终态时由库内 now() + 24h 生成；QUEUED/RUNNING 不参与过期清理，
--     它们由 FailStaleExportJobs 的超时回收（卡死 2h → FAILED/TIMEOUT）兜底。
--   · 行数/人数/字节/文件路径只在 SUCCEEDED 时写入。

-- name: CreateExportJob :one
INSERT INTO export.export_jobs (
    id, requester_id, target_type, target_id, format, package_format, options, status
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(requester_id)::uuid,
    sqlc.arg(target_type)::text,
    sqlc.narg(target_id)::uuid,
    sqlc.arg(format)::text,
    sqlc.arg(package_format)::text,
    COALESCE(sqlc.arg(options)::jsonb, '{}'::jsonb),
    'QUEUED'
)
RETURNING *;

-- name: GetExportJobByID :one
-- 下载/详情用；是否属于本人由 service 比较 requester_id（非本人统一 404）。
SELECT * FROM export.export_jobs WHERE id = sqlc.arg(id)::uuid;

-- name: ListExportJobsByRequester :many
-- 我的导出列表，游标 created_at DESC, id DESC。
SELECT * FROM export.export_jobs
WHERE requester_id = sqlc.arg(requester_id)::uuid
  AND (sqlc.narg(before_id)::uuid IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;

-- name: MarkJobRunning :execrows
-- CAS QUEUED → RUNNING；两者都不是（已被别的 worker 抢到）返回 0 行。
UPDATE export.export_jobs
SET status = 'RUNNING',
    started_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND status = 'QUEUED';

-- name: MarkJobSucceeded :execrows
-- CAS RUNNING → SUCCEEDED；24h 下载窗口从完成时刻起算。
UPDATE export.export_jobs
SET status = 'SUCCEEDED',
    rows = sqlc.arg(rows)::bigint,
    students = sqlc.arg(students)::int,
    bytes = sqlc.arg(bytes)::bigint,
    file_path = sqlc.arg(file_path)::text,
    error_code = NULL,
    error_message = NULL,
    finished_at = now(),
    expires_at = now() + interval '24 hours'
WHERE id = sqlc.arg(id)::uuid
  AND status = 'RUNNING';

-- name: MarkJobFailed :execrows
-- CAS RUNNING → FAILED；error_code 是稳定枚举（如 TOO_LARGE / INTERNAL），message 供排查。
UPDATE export.export_jobs
SET status = 'FAILED',
    error_code = sqlc.arg(error_code)::text,
    error_message = sqlc.arg(error_message)::text,
    finished_at = now(),
    expires_at = now() + interval '24 hours'
WHERE id = sqlc.arg(id)::uuid
  AND status = 'RUNNING';

-- name: SetJobRiverJobID :exec
-- 入队成功后回写 River 作业 id；不参与状态机。
UPDATE export.export_jobs
SET river_job_id = sqlc.arg(river_job_id)::bigint
WHERE id = sqlc.arg(id)::uuid;

-- name: ListExpiredJobs :many
-- 清理作业：终态且已过期（SUCCEEDED 删文件 + 删行；FAILED 只删行）。返回 file_path 供删盘。
SELECT * FROM export.export_jobs
WHERE status IN ('SUCCEEDED', 'FAILED')
  AND expires_at IS NOT NULL
  AND expires_at < now()
ORDER BY expires_at ASC, id ASC
LIMIT sqlc.arg(page_size)::int;

-- name: FailStaleExportJobs :many
-- 超时回收（W5-R10(c)）：QUEUED/RUNNING 卡死超过 2 小时的作业视为 worker 已失联
-- （进程崩溃 / 被 kill -9），置 FAILED + error_code=TIMEOUT。
-- 不做这一步，「每用户 1 个进行中」的门闩会让该用户永久 409。
-- 与 ListExpiredJobs 相反：这里只碰非终态行，终态行永不被改写（08 §3 CAS 口径）。
-- 阈值 2h 与 08 §3 sync_job 的 2h 过期口径一致；running 作业的合法执行上限远小于它。
UPDATE export.export_jobs
SET status = 'FAILED',
    error_code = 'TIMEOUT',
    error_message = '导出执行超时，请重新创建导出。',
    finished_at = now(),
    expires_at = now() + interval '24 hours'
WHERE status IN ('QUEUED', 'RUNNING')
  AND created_at < now() - interval '2 hours'
RETURNING id, requester_id;

-- name: DeleteJob :execrows
DELETE FROM export.export_jobs WHERE id = sqlc.arg(id)::uuid;

-- name: CountInFlightByRequester :one
-- 每用户最多 1 个进行中（QUEUED/RUNNING）作业（08 §2.15 #4）。
SELECT count(*) FROM export.export_jobs
WHERE requester_id = sqlc.arg(requester_id)::uuid
  AND status IN ('QUEUED', 'RUNNING');

-- name: CountJobsCreatedSince :one
-- 每用户 10 次/小时限流：统计 since 之后创建的作业数。
SELECT count(*) FROM export.export_jobs
WHERE requester_id = sqlc.arg(requester_id)::uuid
  AND created_at >= sqlc.arg(since)::timestamptz;

-- name: AcquireRequesterLock :exec
-- 创建导出时的事务级互斥：同一用户并发创建在 advisory lock 上串行，
-- 保证「1 个进行中 + 10 次/小时」在并发下也成立（08 §2.15 #4）。
-- hashtext(text) 是 32 位稳定哈希；只在事务内有效（pg_advisory_xact_lock）。
SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(requester_id)::text));

-- name: ClearJobFilePath :exec
-- 过期清理删盘成功后清空 file_path，避免清理作业在 30 天保留期内反复删同一个文件。
UPDATE export.export_jobs
SET file_path = NULL
WHERE id = sqlc.arg(id)::uuid;

-- name: DeleteJobsByRequester :execrows
-- 删号 EXP Purger：删除该用户全部作业行；磁盘文件由 service 在事务提交后清理（08 §2.18）。
DELETE FROM export.export_jobs WHERE requester_id = sqlc.arg(requester_id)::uuid;