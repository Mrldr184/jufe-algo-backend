-- 周期报告：OJI 本域报告的当前态（绑定/来源健康）与时间窗计数。
-- name: ReportOJIStateBindings :many
SELECT platform, count(*)::bigint AS bound_members
FROM (
    SELECT pa.user_id::text AS user_id, pa.platform
    FROM oj.platform_accounts pa
    WHERE pa.user_id::text = ANY(sqlc.arg(eligible_user_ids)::text[])
    UNION
    SELECT pa.user_id::text AS user_id, pa.platform
    FROM oj.plugin_authorizations pa
    WHERE pa.status = 'ACTIVE' AND pa.revoked_at IS NULL AND pa.expires_at > sqlc.arg(now_at)::timestamptz
      AND pa.user_id::text = ANY(sqlc.arg(eligible_user_ids)::text[])
) bounds
GROUP BY platform;

-- name: ReportOJISourceHealth :many
SELECT platform, status, last_upstream_at, consecutive_empty, consecutive_failed
FROM oj.source_health
ORDER BY platform ASC;

-- name: ReportOJIWindowCounts :one
SELECT
    (SELECT count(*) FROM oj.sync_jobs j WHERE j.created_at >= sqlc.arg(from_at)::timestamptz AND j.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS sync_jobs_created,
    (SELECT count(*) FROM oj.sync_jobs j WHERE j.created_at >= sqlc.arg(from_at)::timestamptz AND j.created_at < sqlc.arg(to_at)::timestamptz AND j.status = 'SUCCEEDED')::bigint AS sync_jobs_succeeded,
    (SELECT count(*) FROM oj.sync_jobs j WHERE j.created_at >= sqlc.arg(from_at)::timestamptz AND j.created_at < sqlc.arg(to_at)::timestamptz AND j.status = 'FAILED')::bigint AS sync_jobs_failed,
    (SELECT count(*) FROM oj.plugin_sync_runs r WHERE r.started_at >= sqlc.arg(from_at)::timestamptz AND r.started_at < sqlc.arg(to_at)::timestamptz)::bigint AS plugin_runs_started,
    (SELECT count(*) FROM oj.plugin_sync_runs r WHERE r.started_at >= sqlc.arg(from_at)::timestamptz AND r.started_at < sqlc.arg(to_at)::timestamptz AND r.status = 'FAILED')::bigint AS plugin_runs_failed,
    (SELECT count(*) FROM oj.platform_accounts pa WHERE pa.bound_at >= sqlc.arg(from_at)::timestamptz AND pa.bound_at < sqlc.arg(to_at)::timestamptz AND pa.user_id::text = ANY(sqlc.arg(eligible_user_ids)::text[]))::bigint AS bindings_touched;
