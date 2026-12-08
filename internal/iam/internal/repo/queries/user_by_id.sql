-- IAM 当前会话查询（W2-03）：GET /api/auth/session 用 user_id 读回展示字段。
-- session_version 由 middleware 校验；此处取登录/资料渲染所需字段。
-- name: GetUserByID :one
SELECT
    id, username, name, email, role, status, student_id, avatar_url,
    password_hash, password_changed_at, password_change_count,
    session_version, is_test, created_at
FROM iam.users
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL;
