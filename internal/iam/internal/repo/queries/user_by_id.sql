-- IAM 当前会话查询（W2-03）：GET /api/auth/session 用 user_id 读回展示字段。
-- session_version 由 middleware 校验；此处只取展示所需最小字段。
-- name: GetUserByID :one
SELECT
    id,
    username,
    name,
    role,
    status,
    password_hash,
    session_version,
    avatar_url,
    student_id
FROM iam.users
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL;
