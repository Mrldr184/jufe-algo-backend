-- 插件同步会话（oj.plugin_sync_sessions / plugin_sync_runs / plugin_sync_pages，W3d 切片 B）。
--
-- 语义来源：《数据从哪里来》（start/status/page、30min TTL、2 分钟无进展替换、limits、restart≤3、
-- 重复页回执幂等、只写 submissions/solved_problems）。
-- 约束来源：《数据长什么样》；表列以 db/schema/oj.sql 为准。
--
-- 约定：
--   · 所有时间戳由数据库 now() 生成；expires_at 由调用方按 30min TTL 计算后传入。
--   · 状态写回一律带 status 守卫（CAS），重复推进返回 0 行。
--   · token_hash / request_id_hash 只存 SHA-256 hex（明文只在 start 响应出现一次）。
--   · generation 是绑定代次（创建会话时取 platform_accounts.binding_version），不是 restart。
--     sessions 没有 restart 列：restart 回执在 plugin_sync_pages.restart，当前值用
--     MaxPluginSyncPageRestart 查询（0=首次，1..3=重扫；下一次重扫会超过 3 时由用例终止会话）。
--   · expected_page 是 1-based（OpenAPI minimum: 1）；DB 默认 0 只表示“未开始”，
--     插入会话时必须显式写 1。

-- name: InsertPluginSyncSession :one
-- 幂等创建：唯一 (authorization_id, request_id_hash)。重放/并发冲突时 DO NOTHING 返回 0 行，
-- 调用方再用 GetPluginSyncSessionByAuthorizationAndRequestIDHash 回读同一行；
-- 不覆盖已有 token_hash、进度与 expires_at。expected_page 显式从 1 开始。
-- generation = 当前绑定代次（binding_version）；checkpoint 可来自 sync_states 的断点。
INSERT INTO oj.plugin_sync_sessions (
    id, authorization_id, user_id, platform, token_hash, request_id_hash, generation,
    status, expected_page, per_page, remote_count, checkpoint, expires_at, last_progress_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'ACTIVE', 1, $8, $9, $10, $11, now())
ON CONFLICT (authorization_id, request_id_hash) DO NOTHING
RETURNING *;

-- name: GetPluginSyncSessionByID :one
SELECT * FROM oj.plugin_sync_sessions WHERE id = $1;

-- name: GetPluginSyncSessionByTokenHash :one
-- 分页/状态请求的会话鉴权：只按 token_hash 查，是否 ACTIVE/过期由调用方判定。
SELECT * FROM oj.plugin_sync_sessions WHERE token_hash = $1;

-- name: GetPluginSyncSessionByAuthorizationAndRequestIDHash :one
-- start 重放：Insert 的 ON CONFLICT DO NOTHING 返回 0 行后，按唯一键回读同一会话。
SELECT * FROM oj.plugin_sync_sessions
WHERE authorization_id = $1 AND request_id_hash = $2;

-- name: GetActivePluginSyncSessionByAuthorizationAndPlatform :one
-- 同授权 + 平台的 ACTIVE 且未过期会话；供 start 做“忙 / 2 分钟无进展可替换”判定，
-- 是否替换由调用方比较 COALESCE(last_progress_at, created_at) 与 now()。
SELECT * FROM oj.plugin_sync_sessions
WHERE authorization_id = $1
  AND platform = $2
  AND status = 'ACTIVE'
  AND expires_at > now()
ORDER BY created_at DESC
LIMIT 1;

-- name: InsertPluginSyncRun :one
-- 运行审计行：id = session id（《数据长什么样》）。重放/并发已存在时返回 0 行（同 InsertSyncJob 口径）。
INSERT INTO oj.plugin_sync_runs (
    id, authorization_id, user_id, platform, status, client_version, remote_count
)
VALUES ($1, $2, $3, $4, 'RUNNING', $5, $6)
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- name: GetPluginSyncRunByID :one
SELECT * FROM oj.plugin_sync_runs WHERE id = $1;

-- name: UpdatePluginSyncRunProgress :one
-- 页处理中的运行进度：fetched_count/remote_count/completion_reason；仅 RUNNING 可更新。
-- 终态（SUCCEEDED/FAILED/TERMINATED）由 FinishPluginSyncRun 写。
UPDATE oj.plugin_sync_runs
SET fetched_count = $2,
    remote_count = $3,
    completion_reason = COALESCE($4, completion_reason)
WHERE id = $1 AND status = 'RUNNING'
RETURNING *;

-- name: FinishPluginSyncRun :one
-- RUNNING -> SUCCEEDED/FAILED/TERMINATED（CAS；重复终态返回 0 行）。
-- remote_count/fetched_count 取终值；completion_reason 为终态原因（失败时可用错误码）。
UPDATE oj.plugin_sync_runs
SET status = $2,
    remote_count = $3,
    fetched_count = $4,
    completion_reason = $5,
    finished_at = now()
WHERE id = $1 AND status = 'RUNNING'
RETURNING *;

-- name: UpdatePluginSyncSessionToken :one
-- start 重放/恢复：只对仍 ACTIVE 且未过期的会话轮换 session token（只存 sha256 hex）并续期；
-- 不改变进度与终态。终态/已过期会话返回 0 行，调用方按终态重放处理（不续期、不轮换）。
UPDATE oj.plugin_sync_sessions
SET token_hash = $2,
    expires_at = $3,
    last_progress_at = now()
WHERE id = $1 AND status = 'ACTIVE' AND expires_at > now()
RETURNING *;

-- name: TouchPluginSyncSessionProgress :one
-- 推进会话进度：expected_page + checkpoint + last_progress_at + status（ACTIVE/DONE/TERMINATED）。
-- restart 不在 sessions 表：由 plugin_sync_pages.restart 承载，见 MaxPluginSyncPageRestart。
-- 只有 ACTIVE 且未过期的会话可推进；终态/过期返回 0 行，由调用方转终态或交给过期清理。
UPDATE oj.plugin_sync_sessions
SET expected_page = $2,
    checkpoint = $3,
    last_progress_at = now(),
    status = $4
WHERE id = $1 AND status = 'ACTIVE' AND expires_at > now()
RETURNING *;

-- name: FinishPluginSyncSession :one
-- ACTIVE -> DONE/TERMINATED（CAS）。sessions 没有原因列：终态原因写同一个 run 的
-- completion_reason（FinishPluginSyncRun / UpdatePluginSyncRunProgress，reason 可空），
-- status API 的 last_error 由最近一次 run 的 completion_reason 派生。
UPDATE oj.plugin_sync_sessions
SET status = $2,
    last_progress_at = now()
WHERE id = $1 AND status = 'ACTIVE'
RETURNING *;

-- name: InsertPluginSyncPageReceipt :execrows
-- 分页幂等回执：同 (run_id, restart, page) 已存在则 0 行（重复页不再计数）。
-- restart=0 是首次扫描，1..3 是重扫；调用方应同时用 GetPluginSyncPageReceipt 比对 digest，
-- 区分“同页重放”与“同页内容变化”。
INSERT INTO oj.plugin_sync_pages (run_id, restart, page, digest, records_count)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (run_id, restart, page) DO NOTHING;

-- name: GetPluginSyncPageReceipt :one
SELECT * FROM oj.plugin_sync_pages
WHERE run_id = $1 AND restart = $2 AND page = $3;

-- name: MaxPluginSyncPageRestart :one
-- 当前 run 已用的最大 restart（无回执时 0）。允许值 0..3：0=首次，1..3=重扫；
-- 下一次重扫会让该值超过 3 时，由用例终止会话（《数据从哪里来》 restart≤3）。
SELECT COALESCE(MAX(restart), 0)::int AS max_restart
FROM oj.plugin_sync_pages
WHERE run_id = $1;

-- name: CountPluginSyncPages :one
-- 单会话累计页数（跨 restart 计入，防止用 restart 绕过 limits）。
SELECT count(*)::bigint FROM oj.plugin_sync_pages WHERE run_id = $1;

-- name: CountPluginSyncRecords :one
-- 单会话累计 records（跨 restart 计入，同上）。
SELECT COALESCE(sum(records_count), 0)::bigint FROM oj.plugin_sync_pages WHERE run_id = $1;

-- name: CountPluginSyncPagesAndRecords :one
-- status/limits 一次取回：页数 + records 合计（跨 restart 计入）。
SELECT count(*)::bigint AS pages,
       COALESCE(sum(records_count), 0)::bigint AS records
FROM oj.plugin_sync_pages
WHERE run_id = $1;

-- name: DeletePluginSyncSessionsByUserPlatform :exec
-- 解绑清理（《用户与登录》）：删该 (user, platform) 的同步会话；授权表的级联之外再显式兜底。
DELETE FROM oj.plugin_sync_sessions WHERE user_id = $1 AND platform = $2;

-- name: DeletePluginSyncRunsByUserPlatform :exec
-- 解绑清理（《用户与登录》）：删该 (user, platform) 的运行审计行；
-- 分页回执 plugin_sync_pages 由 FK ON DELETE CASCADE 随之删除。
DELETE FROM oj.plugin_sync_runs WHERE user_id = $1 AND platform = $2;

-- name: ExpirePluginSyncSessions :many
-- 过期清理（《数据从哪里来》：会话 TTL 30 分钟）：ACTIVE 且 expires_at <= now_at -> TERMINATED；
-- 返回被终止的会话行供调用方收尾运行审计行。时间由调用方的时钟传入，便于确定性测试。
UPDATE oj.plugin_sync_sessions
SET status = 'TERMINATED'
WHERE status = 'ACTIVE' AND expires_at <= sqlc.arg(now_at)::timestamptz
RETURNING *;

-- name: ListExpiredSessionRuns :many
-- TTL 清理的收尾集合：会话已过期或已终止、但运行审计行仍是 RUNNING 的。
-- 按「状态」而不是「本轮刚终止的会话」选择：上一轮在两步之间失败时，下一轮可以自愈；
-- 重复扫描幂等（FinishPluginSyncRun 是 RUNNING -> 终态的 CAS）。
SELECT r.* FROM oj.plugin_sync_runs r
JOIN oj.plugin_sync_sessions s ON s.id = r.id
WHERE r.status = 'RUNNING'
  AND (s.status = 'TERMINATED' OR s.expires_at <= sqlc.arg(now_at)::timestamptz)
ORDER BY r.started_at, r.id
LIMIT sqlc.arg(row_limit)::int;

-- name: LastSucceededPluginSyncAt :one
-- 单个绑定的插件同步成功水位（《任务》 的绑定页 last_success_at）：
-- 该用户该平台最近一次状态为 SUCCEEDED 的运行结束时间；从未成功过返回 NULL。
-- 插件链路只写 plugin_sync_runs，不更新 sync_states；仓库层取
-- max(sync_states.last_success_at, 本值) 作为「这个账号最后一次数据更新」。
SELECT max(finished_at) AS finished_at FROM oj.plugin_sync_runs
WHERE user_id = sqlc.arg(user_id)::uuid
  AND platform = sqlc.arg(platform)::text
  AND status = 'SUCCEEDED';

-- name: GlobalPluginLastSuccessAt :one
-- 全站插件同步成功水位（任务页「数据同步至」）：所有 SUCCEEDED 运行的
-- MAX(finished_at)；从未成功过返回 NULL。
-- 说明：与 GlobalLastSuccessAt 相同，sqlc 无法推断 max() 聚合的类型，
-- 生成 interface{}，仓库层用 time.Time 类型断言归一。
SELECT max(finished_at) AS finished_at FROM oj.plugin_sync_runs
WHERE status = 'SUCCEEDED';
