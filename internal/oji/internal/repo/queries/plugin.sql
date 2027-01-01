-- 插件授权（oj.plugin_authorizations，W3d / 《数据从哪里来》）。
-- 凭据只存哈希：code_hash / claim_code_hash / token_hash 均为 sha256 hex。

-- name: InsertPluginAuthorization :one
INSERT INTO oj.plugin_authorizations (id, user_id, platform, status, scope, code_hash, claim_code_hash,
    challenge, challenge_method, client_kind, client_version, risk_version, code_expires_at)
VALUES ($1, $2, $3, 'PENDING', 'oj.sync', $4, $5, $6, 'S256', $7, $8, $9, $10)
RETURNING *;

-- name: ActivePluginAuthorizationExists :one
-- 同一 (user, platform) 是否已有生效中的授权（ACTIVE 且未撤销未过期，与 EffectiveAuthorizationStatus 同口径）。
-- private.yaml#postPluginAuthorization：同平台已有生效中的授权时再次发起授权返回 409（需先撤销）；
-- 已过期未撤销的 ACTIVE 行不阻挡重新授权/激活。
SELECT EXISTS (
  SELECT 1 FROM oj.plugin_authorizations
  WHERE user_id = sqlc.arg(user_id)::uuid
    AND platform = sqlc.arg(platform)::text
    AND status = 'ACTIVE'
    AND revoked_at IS NULL
    AND expires_at IS NOT NULL
    AND expires_at > sqlc.arg(now)::timestamptz
);

-- name: ActivePluginAuthorizationExistsExcept :one
-- 同 (user, platform) 是否已有其它生效中的授权（排除正在交换的这一条）。
-- token 交换的守卫 UPDATE 返回 0 行时，用它区分「被生效中的 ACTIVE 挡住(409)」与
-- 「code 失效/已消费(422)」；不能把自身 ACTIVE 误判成冲突，过期旧行也不算阻挡。
SELECT EXISTS (
  SELECT 1 FROM oj.plugin_authorizations
  WHERE user_id = sqlc.arg(user_id)::uuid
    AND platform = sqlc.arg(platform)::text
    AND status = 'ACTIVE'
    AND revoked_at IS NULL
    AND expires_at IS NOT NULL
    AND expires_at > sqlc.arg(now)::timestamptz
    AND id <> sqlc.arg(id)::uuid
);

-- name: ListPluginAuthorizationsByUser :many
SELECT * FROM oj.plugin_authorizations WHERE user_id = $1 ORDER BY created_at DESC;

-- name: GetPluginAuthorizationByID :one
SELECT * FROM oj.plugin_authorizations WHERE id = $1;

-- name: RevokePluginAuthorization :one
-- 撤销是幂等的（private.yaml#deletePluginAuthorization：已撤销仍返回 204）：
-- 已 REVOKED 的行照样命中并返回，revoked_at 保留首次撤销时间（COALESCE）。
-- 0 行 = 不存在或不属于该用户（404，隐藏存在性）；调用方不再区分“已撤销”。
UPDATE oj.plugin_authorizations
SET status = 'REVOKED', revoked_at = COALESCE(revoked_at, now())
WHERE id = $1 AND user_id = $2
RETURNING *;

-- name: ClaimPluginCode :one
-- 一次性消费领取码：claimed_at 为空且未过期才成功（重复领取 0 行）。
UPDATE oj.plugin_authorizations
SET claimed_at = now()
WHERE claim_code_hash = $1 AND claimed_at IS NULL AND status = 'PENDING'
  AND (code_expires_at IS NULL OR code_expires_at > now())
RETURNING *;

-- name: LockPluginAuthorizationSlot :exec
-- 单 ACTIVE 不变式的事务级串行化点（《数据从哪里来》）：同一 (user_id, platform) 的
-- 「发起授权」与「token 交换」共用同一把 advisory xact 锁，且必须在任何授权行
-- 读写之前取得（先锁后读，否则 READ COMMITTED 下两条不同 PENDING 行的
-- NOT EXISTS 守卫各自成立，仍会留下两条 ACTIVE）。
-- key = user_id || ':' || platform；hashtextextended 返回 int8，与
-- pg_advisory_xact_lock(bigint) 精确匹配（哈希碰撞只会多串行化一对无关用户）。
-- 事务级锁：COMMIT/ROLLBACK 释放，不绑定会话（PgBouncer 事务池安全）。
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- name: ActivatePluginAuthorization :one
-- code + PKCE 交换：一次性（consumed_at 为空）且未过期才成功；所有时间都用调用方传入的
-- now（与应用注入时钟一致，避免 DB now() 与应用判定跨过期边界不一致）。
-- 原子守卫（《数据从哪里来》）：同一 (user_id, platform) 已有其它生效中（ACTIVE 且未过期
-- 未撤销）的授权时本次交换失败（0 行 → 上层按 ALREADY_EXISTS 409 回答）；被拒行保持 PENDING，
-- 撤销旧 token 或等待其过期后可重试。
UPDATE oj.plugin_authorizations AS a
SET status = 'ACTIVE', token_hash = sqlc.arg(token_hash)::text,
    consumed_at = sqlc.arg(now)::timestamptz,
    expires_at = sqlc.arg(expires_at)::timestamptz,
    last_used_at = sqlc.arg(now)::timestamptz,
    client_kind = COALESCE(sqlc.narg(client_kind)::text, client_kind),
    client_version = COALESCE(sqlc.narg(client_version)::text, client_version)
WHERE a.code_hash = sqlc.arg(code_hash)::text AND a.consumed_at IS NULL AND a.status = 'PENDING'
  AND (a.code_expires_at IS NULL OR a.code_expires_at > sqlc.arg(now)::timestamptz)
  AND NOT EXISTS (
    SELECT 1 FROM oj.plugin_authorizations p
    WHERE p.user_id = sqlc.arg(user_id)::uuid AND p.platform = sqlc.arg(platform)::text
      AND p.status = 'ACTIVE' AND p.revoked_at IS NULL
      AND p.expires_at IS NOT NULL AND p.expires_at > sqlc.arg(now)::timestamptz
      AND p.id <> a.id
  )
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

-- name: RecordPluginAccount :execrows
-- 同步开始上报的 OJ 账号标识：只在授权行还未记录时写入；已存不同账号不覆盖
-- （0 行 → 上层按 422 回答），大小写不同但等价的同一账号仍视为幂等。
UPDATE oj.plugin_authorizations
SET account = CASE WHEN account = '' THEN sqlc.arg(account)::text ELSE account END
WHERE id = sqlc.arg(id)::uuid
  AND (account = '' OR lower(account) = lower(sqlc.arg(account)::text));

-- name: DeletePluginAuthorizationsByUserPlatform :exec
-- 解绑清理（《用户与登录》）：同事务删该 (user, platform) 的插件授权。
-- sessions 有 FK ON DELETE CASCADE 指向本表，显式删会话留给 DeletePluginSyncSessions。
DELETE FROM oj.plugin_authorizations WHERE user_id = $1 AND platform = $2;

-- name: TerminatePluginSyncSessionsByAuthorization :exec
-- 撤销授权（《数据从哪里来》）：同一事务把该授权的 ACTIVE 会话置 TERMINATED（TTL 清理无需再等 30 分钟）。
UPDATE oj.plugin_sync_sessions
SET status = 'TERMINATED', last_progress_at = sqlc.arg(now_at)::timestamptz
WHERE authorization_id = sqlc.arg(authorization_id)::uuid AND status = 'ACTIVE';

-- name: TerminatePluginSyncRunsByAuthorization :exec
-- 撤销授权（《数据从哪里来》）：同一事务把该授权仍在 RUNNING 的运行审计行收尾为 TERMINATED/revoked，
-- 避免概览/状态接口留下悬挂的进行中同步。
UPDATE oj.plugin_sync_runs
SET status = 'TERMINATED', completion_reason = 'revoked', finished_at = sqlc.arg(now_at)::timestamptz
WHERE authorization_id = sqlc.arg(authorization_id)::uuid AND status = 'RUNNING';
