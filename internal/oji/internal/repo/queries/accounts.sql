-- OJI 绑定与同步态查询（W3 绑定切片；oj schema 是 OJI 的写域，OJD 只读白名单）。

-- name: CreatePlatformAccount :one
INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
        sqlc.arg(username)::text, 1, sqlc.arg(bound_at)::timestamptz)
RETURNING *;

-- name: GetPlatformAccountByID :one
SELECT * FROM oj.platform_accounts WHERE id = sqlc.arg(id)::uuid;

-- name: ListPlatformAccountsByUser :many
SELECT * FROM oj.platform_accounts WHERE user_id = sqlc.arg(user_id)::uuid ORDER BY platform;

-- ListPlatformHandlesByUser 返回用户主页公开投影里的服务端绑定行（只读；无绑定返回空集）。
-- 插件平台不读 platform_accounts 的历史行：公开 handle 来自生效授权上的 account，
-- 由调用方按 ojcatalog 的渠道过滤。
-- name: ListPlatformHandlesByUser :many
SELECT platform, username FROM oj.platform_accounts
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY platform;

-- name: GetPlatformAccountByUserPlatform :one
SELECT * FROM oj.platform_accounts
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: PlatformUsernameTaken :one
SELECT id FROM oj.platform_accounts
WHERE platform = sqlc.arg(platform)::text
  AND lower(username) = lower(sqlc.arg(username)::text)
  AND user_id <> sqlc.arg(user_id)::uuid
LIMIT 1;

-- name: UpdatePlatformAccountUsername :one
UPDATE oj.platform_accounts
SET username = sqlc.arg(username)::text,
    binding_version = binding_version + 1,
    bound_at = sqlc.arg(bound_at)::timestamptz,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: EnsureSyncState :exec
INSERT INTO oj.sync_states (user_id, platform, mode, status)
VALUES (sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text, sqlc.arg(mode)::text, 'IDLE')
ON CONFLICT (user_id, platform) DO NOTHING;

-- name: GetSyncState :one
SELECT * FROM oj.sync_states
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: MarkPendingFullSync :exec
-- 换绑/首次绑定：标志一次全量重抓，同时解除失败退避与「需重绑」（用户已经改了绑定）。
UPDATE oj.sync_states
SET pending_full_sync = TRUE,
    checkpoint = '',
    next_retry_at = NULL,
    needs_rebind = false,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;
-- HandlesByUserIDs 返回一批用户在指定平台的绑定 handle（比赛站内榜官方名次用）。
-- name: HandlesByUserIDs :many
SELECT user_id, username FROM oj.platform_accounts
WHERE platform = sqlc.arg(platform)::text
  AND user_id = ANY(sqlc.arg(user_ids)::uuid[]);

-- name: DeletePlatformAccount :exec
-- 解绑：删除一条 platform_accounts（同事务内会先清 sync_states 与 OJD 数据）。
DELETE FROM oj.platform_accounts WHERE id = sqlc.arg(id)::uuid;

-- name: DeleteSyncState :exec
-- 解绑：删除该绑定的同步状态（oj.sync_states 是 OJI 写域）。
DELETE FROM oj.sync_states
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: DeletePlatformAccountByUserPlatform :exec
-- 按平台解绑（《用户与登录》）：同事务内先删 sync_states 与本行；纯插件无账号行时是 no-op。
DELETE FROM oj.platform_accounts
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;
