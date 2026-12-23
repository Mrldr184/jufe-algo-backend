-- OJI 统一同步总览（《数据从哪里来》/《用户与登录》）。只读 oj schema，按用户批量取数，
-- 每条语句返回整个用户的全部平台行，由领域层按平台归并；禁止逐平台查询。

-- name: ListSyncStatesByUser :many
SELECT * FROM oj.sync_states WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: ListLatestSyncJobsByPlatform :many
-- 每个平台最近一条平台级作业（platform IS NOT NULL；合并手动作业没有逐平台 error_code）。
SELECT DISTINCT ON (platform) *
FROM oj.sync_jobs
WHERE user_id = sqlc.arg(user_id)::uuid AND platform IS NOT NULL
ORDER BY platform, created_at DESC, id DESC;

-- name: ListLatestPluginSyncRunsByPlatform :many
-- 每个平台最近一次插件同步运行，左连同 id 的会话取 status/expires_at 供领域层判定是否真实进行中。
SELECT DISTINCT ON (r.platform)
    r.id, r.authorization_id, r.user_id, r.platform, r.status, r.client_version,
    r.remote_count, r.fetched_count, r.completion_reason, r.started_at, r.finished_at,
    s.status AS session_status, s.expires_at AS session_expires_at
FROM oj.plugin_sync_runs r
LEFT JOIN oj.plugin_sync_sessions s ON s.id = r.id
WHERE r.user_id = sqlc.arg(user_id)::uuid
ORDER BY r.platform, r.started_at DESC, r.id DESC;

-- name: ListPluginSuccessAtByPlatform :many
-- 每个平台最近一次 SUCCEEDED 插件运行的结束时间（与任务页水位同一表达式）。
SELECT platform, max(finished_at) AS last_success_at
FROM oj.plugin_sync_runs
WHERE user_id = sqlc.arg(user_id)::uuid AND status = 'SUCCEEDED'
GROUP BY platform;
