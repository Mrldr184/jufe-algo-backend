-- 周期报告：IAM 只读本域用户结构投影。
-- name: ReportAccountStructure :one
SELECT
    count(*)::bigint AS accounts_total,
    count(*) FILTER (WHERE u.deleted_at IS NOT NULL)::bigint AS excluded_deleted,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND u.is_test)::bigint AS excluded_test,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND NOT u.is_test AND u.role = 'TEACHER')::bigint AS excluded_teacher,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND NOT u.is_test AND u.role <> 'TEACHER' AND u.status <> 'ACTIVE')::bigint AS excluded_non_active,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND NOT u.is_test AND u.role <> 'TEACHER' AND u.status = 'ACTIVE')::bigint AS eligible_members,
    count(*) FILTER (WHERE u.created_at >= sqlc.arg(from_at)::timestamptz AND u.created_at < sqlc.arg(to_at)::timestamptz AND u.deleted_at IS NULL AND NOT u.is_test AND u.role <> 'TEACHER' AND u.status = 'ACTIVE')::bigint AS new_members,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND u.role = 'STUDENT')::bigint AS role_student,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND u.role = 'ASSISTANT')::bigint AS role_assistant,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND u.role = 'ADMIN')::bigint AS role_admin,
    count(*) FILTER (WHERE u.deleted_at IS NULL AND u.role = 'TEACHER')::bigint AS role_teacher
FROM iam.users u;

-- name: ReportEligibleUserIDs :many
SELECT u.id::text AS id
FROM iam.users u
WHERE u.deleted_at IS NULL AND u.is_test = false AND u.role <> 'TEACHER' AND u.status = 'ACTIVE'
ORDER BY u.id;
