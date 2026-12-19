-- 周期报告：CONTENT 只读本域公告创建计数。
-- name: ReportBulletinsCreated :one
SELECT count(*)::bigint AS bulletins_created
FROM content.bulletins b
WHERE b.created_at >= sqlc.arg(from_at)::timestamptz AND b.created_at < sqlc.arg(to_at)::timestamptz;
