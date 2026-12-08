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
UPDATE oj.sync_states SET pending_full_sync = TRUE, checkpoint = '', updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;
