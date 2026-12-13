-- 数据源新鲜度（08 §2.7-8）：oj.source_health 每个接线了探测的平台一行。
-- 写口：OJI 服务端抓取管线（探测结果 → 状态落库）；读口：后台健康快照。
-- 约束：只读写本域 schema oj（ADR-019）；status 词表 ok/stale/unknown 与 health 接口一致。

-- name: GetSourceHealth :one
SELECT platform, status, last_upstream_at, checked_at, consecutive_empty, consecutive_failed, last_error
FROM oj.source_health
WHERE platform = $1;

-- name: UpsertSourceHealth :exec
INSERT INTO oj.source_health (
    platform, status, last_upstream_at, checked_at, consecutive_empty, consecutive_failed, last_error
) VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (platform) DO UPDATE SET
    status             = EXCLUDED.status,
    last_upstream_at   = EXCLUDED.last_upstream_at,
    checked_at         = EXCLUDED.checked_at,
    consecutive_empty  = EXCLUDED.consecutive_empty,
    consecutive_failed = EXCLUDED.consecutive_failed,
    last_error         = EXCLUDED.last_error;

-- name: ListSourceHealth :many
SELECT platform, status, last_upstream_at, checked_at, consecutive_empty, consecutive_failed, last_error
FROM oj.source_health
ORDER BY platform;
