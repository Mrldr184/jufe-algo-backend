-- 插件授权（oj.plugin_authorizations，W3d / 08 §2.8）。
-- 凭据只存哈希：code_hash / claim_code_hash / token_hash 均为 sha256 hex。

-- name: InsertPluginAuthorization :one
INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, code_hash, claim_code_hash,
    challenge, challenge_method, client_kind, client_version, risk_version, code_expires_at)
VALUES ($1, $2, $3, 'PENDING', 'oj.sync', $4, $5, $6, 'S256', $7, $8, $9, $10)
RETURNING *;

-- name: ListPluginAuthorizationsByUser :many
SELECT * FROM oj.plugin_authorizations WHERE user_id = $1 ORDER BY created_at DESC;

-- name: GetPluginAuthorizationByID :one
SELECT * FROM oj.plugin_authorizations WHERE id = $1;

-- name: RevokePluginAuthorization :one
UPDATE oj.plugin_authorizations
SET status = 'REVOKED', revoked_at = now()
WHERE id = $1 AND user_id = $2 AND status <> 'REVOKED'
RETURNING *;

-- name: ClaimPluginCode :one
-- 一次性消费领取码：claimed_at 为空且未过期才成功（重复领取 0 行）。
UPDATE oj.plugin_authorizations
SET claimed_at = now()
WHERE claim_code_hash = $1 AND claimed_at IS NULL AND status = 'PENDING'
  AND (code_expires_at IS NULL OR code_expires_at > now())
RETURNING *;

-- name: ActivatePluginAuthorization :one
-- code + PKCE 交换：一次性（consumed_at 为空）且未过期才成功。
UPDATE oj.plugin_authorizations
SET status = 'ACTIVE', token_hash = $2, consumed_at = now(),
    expires_at = $3, last_used_at = now(), client_kind = COALESCE($4, client_kind),
    client_version = COALESCE($5, client_version)
WHERE code_hash = $1 AND consumed_at IS NULL AND status = 'PENDING'
  AND (code_expires_at IS NULL OR code_expires_at > now())
RETURNING *;

-- name: GetPluginAuthorizationByTokenHash :one
SELECT * FROM oj.plugin_authorizations WHERE token_hash = $1;

-- name: TouchPluginAuthorization :exec
UPDATE oj.plugin_authorizations SET last_used_at = now() WHERE id = $1;
-- name: SetPluginCode :exec
-- 领取成功后写入新的一次性 code（code_hash 轮换 + 2 分钟过期）。
UPDATE oj.plugin_authorizations SET code_hash = $2, code_expires_at = $3 WHERE id = $1;

-- name: GetPluginAuthorizationByCodeHash :one
SELECT * FROM oj.plugin_authorizations WHERE code_hash = $1;

-- name: DeletePluginAuthorizationsByUserPlatform :exec
-- 解绑清理（08 §2.6-3）：同事务删该 (user, platform) 的插件授权。
-- sessions 有 FK ON DELETE CASCADE 指向本表，显式删会话留给 DeletePluginSyncSessions。
DELETE FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2;
