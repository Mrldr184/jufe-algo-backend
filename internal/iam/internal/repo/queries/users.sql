-- IAM 用户查询/写入（W2-02/04/05/06/07）。
-- schema 列表只有 db/schema/iam.sql（G1 门禁）；跨域读一律走 app Reader。
-- 软删过滤：除管理列表外，所有读都带 deleted_at IS NULL。

-- name: GetUserByUsername :one
SELECT id, username, name, role, status, student_id, avatar_url, password_hash,
       password_changed_at, password_change_count, session_version, is_test, created_at
FROM iam.users
WHERE lower(username) = lower(sqlc.arg(username)::text)
  AND deleted_at IS NULL
LIMIT 1;

-- name: GetUserByStudentID :one
SELECT id, username, name, role, status, student_id, avatar_url, password_hash,
       password_changed_at, password_change_count, session_version, is_test, created_at
FROM iam.users
WHERE student_id = sqlc.arg(student_id)::text
  AND deleted_at IS NULL
LIMIT 1;

-- name: InsertUser :one
INSERT INTO iam.users (
    id, username, name, role, status, student_id, avatar_url,
    password_hash, password_changed_at, is_test
) VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(username)::text,
    sqlc.arg(name)::text,
    sqlc.arg(role)::text,
    sqlc.arg(status)::text,
    sqlc.narg(student_id)::text,
    sqlc.arg(avatar_url)::text,
    sqlc.arg(password_hash)::text,
    sqlc.narg(password_changed_at)::timestamptz,
    sqlc.arg(is_test)::boolean
)
RETURNING id, username, name, role, status, student_id, avatar_url, password_hash,
          password_changed_at, password_change_count, session_version, is_test, created_at;

-- name: UpdateUserPassword :exec
UPDATE iam.users
SET password_hash = sqlc.arg(password_hash)::text,
    password_changed_at = sqlc.narg(password_changed_at)::timestamptz,
    password_change_count = password_change_count + sqlc.arg(bump_change_count)::int,
    session_version = session_version + sqlc.arg(bump_session_version)::int,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL;

-- name: UpdateUserRoleStatus :exec
UPDATE iam.users
SET role = sqlc.arg(role)::text,
    status = sqlc.arg(status)::text,
    session_version = session_version + sqlc.arg(bump_session_version)::int,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL;

-- name: UpdateUserUsername :one
-- 本人自助修改用户名；唯一索引 lower(username) WHERE deleted_at IS NULL 兜底冲突（409）。
UPDATE iam.users
SET username = sqlc.arg(username)::text,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL
RETURNING id, username, name, role, status, student_id, avatar_url, password_hash,
          password_changed_at, password_change_count, session_version, is_test, created_at;

-- name: UpdateUserNames :execrows
-- ADMIN 名单导入同步姓名：批量更新已认领账号，姓名未变的行不写。
UPDATE iam.users AS u
SET name = v.name,
    updated_at = now()
FROM (
  SELECT unnest(sqlc.arg(user_ids)::uuid[]) AS id,
         unnest(sqlc.arg(names)::text[]) AS name
) AS v
WHERE u.id = v.id
  AND u.deleted_at IS NULL
  AND u.name <> v.name;

-- name: SoftDeleteUser :exec
UPDATE iam.users
SET deleted_at = sqlc.arg(deleted_at)::timestamptz,
    session_version = session_version + 1,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
  AND deleted_at IS NULL;

-- name: UserExistsIncludingDeleted :one
-- 删号幂等的存在性检查（W7-R23）：软删后 GetUserByID 查不到，但 id 仍占用；
-- 重复 DELETE 必须 204 且不再执行 Purger，只有真正不存在的 id 才 404。
SELECT EXISTS(SELECT 1 FROM iam.users WHERE id = sqlc.arg(id)::uuid);

-- name: ListUsers :many
-- keyword 由调用方先转义（\ % _ 按字面），这里用 ESCAPE '\' 把转义字符写死，
-- 与 ORG 名单 / TEAM 列表同一口径（否则 ADMIN 搜 "2202_1" 会匹配到 "22020" 一类）。
-- 匹配 username / name / student_id 三列（《用户与登录》：管理员按学号找人）。
-- student_id 可空：NULL 行的这一支求值为 NULL，不影响 OR 的其它分支（命中即返回、
-- 全不命中即过滤掉），不需要 COALESCE；前导通配符用不上 uq_users_student_id 索引，
-- 列表本身有 keyset + limit，规模可接受。
SELECT id, username, name, role, status, student_id, avatar_url, password_hash,
       password_changed_at, password_change_count, session_version, is_test, created_at
FROM iam.users
WHERE deleted_at IS NULL
  AND (sqlc.narg(role)::text IS NULL OR role = sqlc.narg(role)::text)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(keyword)::text IS NULL
       OR username ILIKE '%' || sqlc.narg(keyword)::text || '%' ESCAPE '\'
       OR name ILIKE '%' || sqlc.narg(keyword)::text || '%' ESCAPE '\'
       OR student_id ILIKE '%' || sqlc.narg(keyword)::text || '%' ESCAPE '\')
  AND (sqlc.narg(after_created_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('limit')::int;

-- name: CountUsersByRole :one
SELECT count(*) FROM iam.users WHERE role = sqlc.arg(role)::text AND deleted_at IS NULL;

-- name: GetUsersByStudentIDs :many
-- ORG 名单导入需要把学号批量映射到已有用户（跨域只读走 app.Reader）。
SELECT id, student_id FROM iam.users
WHERE student_id = ANY(sqlc.arg(student_ids)::text[])
  AND deleted_at IS NULL;

-- name: GetUsersByIDs :many
-- ORG 班级成员展示需要按 user_id 批量取公开字段（《权限与可见性》：成员列表不返回学号/邮箱）。
SELECT id, username, name, role, status, avatar_url FROM iam.users
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND deleted_at IS NULL
ORDER BY username, id;

-- name: SearchUsersByNameOrUsername :many
-- 跨域只读：按姓名或用户名解析候选用户（如 OJI 同步作业筛选）。
-- keyword 由调用方先转义（\ % _ 按字面）；匹配 username / name 两列，不区分大小写。
SELECT id, username, name, role, status, avatar_url FROM iam.users
WHERE deleted_at IS NULL
  AND (username ILIKE '%' || sqlc.arg(keyword)::text || '%' ESCAPE '\'
       OR name ILIKE '%' || sqlc.arg(keyword)::text || '%' ESCAPE '\')
ORDER BY username, id
LIMIT sqlc.arg('limit')::int;

-- name: GetUsersStudentIDs :many
-- TASK 成员进度页给 staff 批量补学号：学号不进公开 UserSummary，只走这条独立按 user_id 的批量读。
-- 软删视为账号已不存在（缺行 → null）；未绑定学号（student_id IS NULL）原样返回 NULL。
SELECT id, student_id FROM iam.users
WHERE id = ANY(sqlc.arg(ids)::uuid[])
  AND deleted_at IS NULL;

-- name: GetSessionVersion :one
-- 私有请求比对 session_version 用（改密/停用/删号后旧会话必须失效）。
SELECT session_version FROM iam.users WHERE id = sqlc.arg(id)::uuid AND deleted_at IS NULL;

-- name: GetActiveUserIDs :many
-- CNT 群发 fan-out：作业执行时取 ACTIVE 且未删除的用户 ID（《文化与公告》 #3；执行时取，不是创建时快照）。
SELECT id FROM iam.users
WHERE status = 'ACTIVE'
  AND deleted_at IS NULL
ORDER BY id;
