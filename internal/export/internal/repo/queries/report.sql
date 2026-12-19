-- 周期报告：EXPORT 只读本域作业计数，不读导出文件。
-- name: ReportExportActivity :one
SELECT count(*)::bigint AS jobs_created,
    count(*) FILTER (WHERE e.status = 'SUCCEEDED')::bigint AS jobs_succeeded,
    count(*) FILTER (WHERE e.status = 'FAILED')::bigint AS jobs_failed,
    COALESCE(sum(e.rows), 0)::bigint AS rows,
    COALESCE(sum(e.bytes), 0)::bigint AS bytes
FROM export.export_jobs e
WHERE e.created_at >= sqlc.arg(from_at)::timestamptz AND e.created_at < sqlc.arg(to_at)::timestamptz;
