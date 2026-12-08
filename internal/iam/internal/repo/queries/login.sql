-- IAM 登录查询（W2-03）。
-- 按 lower(username) 匹配（07 §3.2 唯一索引是 lower(username) WHERE deleted_at IS NULL），
-- 软删除行不返回；status 交由 domain 判定（非 ACTIVE → 统一 401，不泄露原因）。
-- name: GetUserForLogin :one
SELECT
    id, username, name, email, role, status, student_id, avatar_url,
    password_hash, password_changed_at, password_change_count,
    session_version, is_test, created_at
FROM iam.users
WHERE lower(username) = lower(sqlc.arg(username)::text)
  AND deleted_at IS NULL
LIMIT 1;
