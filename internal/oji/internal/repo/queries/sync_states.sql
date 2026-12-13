-- OJI 服务端抓取管线的同步态查询（W3c-08/09 / 08 §2.7-2、§2.16）。
--
-- 口径：
--   · sync_states 是 OJI 的写域；checkpoint 的单位由平台决定（I-168，见 domain/checkpoint.go）；
--   · 状态写回一律 CAS/幂等：成功写 IDLE + last_success_at + checkpoint + pending_full_sync=false，
--     失败只写 last_error + consecutive_failure+1 并保留旧断点（08 §2.7-5、§3「终态后回 IDLE」）；
--   · 到期扫描只看 mode='SERVER'（洛谷/QOJ 只能插件同步，08 §2.6-4；教师没有绑定，08 §2.6-1）。

-- name: GetPlatformAccountForUpdate :one
-- 抓取提交前复核 binding_version：换绑会 +1，锁定该行后比对可保证「抓的是旧用户名」不落库。
SELECT * FROM oj.platform_accounts
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text
FOR UPDATE;

-- name: GetSyncStateForUpdate :one
SELECT * FROM oj.sync_states
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text
FOR UPDATE;

-- name: ListServerSyncAccounts :many
-- 全平台作业（platform IS NULL）要逐平台抓取：只列服务端可抓的绑定。
SELECT a.user_id, a.platform, a.username, a.binding_version
FROM oj.platform_accounts a
JOIN oj.sync_states s ON s.user_id = a.user_id AND s.platform = a.platform
WHERE a.user_id = sqlc.arg(user_id)::uuid AND s.mode = 'SERVER'
ORDER BY a.platform;

-- name: ListDueSyncAccounts :many
-- 周期扫描（08 §2.7-1 的 CRON 来源）：SERVER 模式、上次成功早于 due_before 或从未成功，
-- 且退避窗口已到（next_retry_at 为 NULL 或已过期）——失败后的重试节奏由
-- domain.RetryDelay 决定，扫描只按它筛，不另外算。
-- 需要重绑（needs_rebind=true，永久错误）的绑定不再自动重试，等用户换绑。
-- 排序把「从未成功」放最前面，保证新绑定的账号优先补一轮。
SELECT a.user_id, a.platform, a.username, a.binding_version, s.pending_full_sync, s.last_success_at
FROM oj.platform_accounts a
JOIN oj.sync_states s ON s.user_id = a.user_id AND s.platform = a.platform
WHERE s.mode = 'SERVER'
  AND NOT s.needs_rebind
  AND (s.next_retry_at IS NULL OR s.next_retry_at <= sqlc.arg(retry_before)::timestamptz)
  AND (s.last_success_at IS NULL OR s.last_success_at < sqlc.arg(due_before)::timestamptz)
ORDER BY s.last_success_at ASC NULLS FIRST, a.user_id, a.platform
LIMIT sqlc.arg(row_limit)::int;

-- name: MarkSyncStateRunning :execrows
UPDATE oj.sync_states
SET status = 'RUNNING',
    last_started_at = sqlc.arg(started_at)::timestamptz,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: MarkSyncStateSucceeded :execrows
-- 成功：checkpoint 前进、清 pending_full_sync、连续失败计数与退避归零、解除「需重绑」，
-- 状态回 IDLE（08 §3）。
UPDATE oj.sync_states
SET status = 'IDLE',
    checkpoint = sqlc.arg(checkpoint)::text,
    pending_full_sync = false,
    last_success_at = sqlc.arg(finished_at)::timestamptz,
    last_finished_at = sqlc.arg(finished_at)::timestamptz,
    last_error = NULL,
    last_fetched_count = sqlc.arg(fetched_count)::int,
    consecutive_failure = 0,
    next_retry_at = NULL,
    needs_rebind = false,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: MarkSyncStateFailed :execrows
-- 失败：保留旧 checkpoint/pending_full_sync，只记脱敏错误并累加连续失败（08 §2.7-5）。
-- next_retry_at 由 domain.RetryDelay 算好后写入（NULL = 不设退避）；needs_rebind 只置位
-- 不清除：永久错误必须由成功同步或换绑来解除。
UPDATE oj.sync_states
SET status = 'IDLE',
    last_finished_at = sqlc.arg(finished_at)::timestamptz,
    last_error = sqlc.arg(last_error)::text,
    consecutive_failure = consecutive_failure + 1,
    next_retry_at = sqlc.narg('next_retry_at')::timestamptz,
    needs_rebind = needs_rebind OR sqlc.arg(needs_rebind)::boolean,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: ListQueuedSyncJobsWithoutRiver :many
-- 补投扫描：QUEUED 但没有 river_job_id 的行（历史行/River 行被丢弃）。
-- FOR UPDATE SKIP LOCKED 让并发补投永不重复消费同一行。
SELECT * FROM oj.sync_jobs
WHERE status = 'QUEUED' AND river_job_id IS NULL
ORDER BY created_at ASC
LIMIT sqlc.arg(row_limit)::int
FOR UPDATE SKIP LOCKED;
