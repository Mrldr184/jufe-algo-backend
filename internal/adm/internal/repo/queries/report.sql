-- 周期报告：ADM 只读 ops.operation_logs 的窗口聚合。
-- name: ReportOperationTotals :one
SELECT count(*)::bigint AS total,
    count(DISTINCT COALESCE(actor_id::text, '__system__'))::bigint AS actors
FROM ops.operation_logs l
WHERE l.created_at >= sqlc.arg(from_at)::timestamptz AND l.created_at < sqlc.arg(to_at)::timestamptz;

-- name: ReportOperationActions :many
SELECT l.action, count(*)::bigint AS value
FROM ops.operation_logs l
WHERE l.created_at >= sqlc.arg(from_at)::timestamptz AND l.created_at < sqlc.arg(to_at)::timestamptz
GROUP BY l.action ORDER BY count(*) DESC, l.action ASC LIMIT 8;
