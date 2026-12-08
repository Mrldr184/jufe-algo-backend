-- ORG 班级查询（W2-09）：只读写 org.classes（ADR-007 分域）。
-- 唯一性口径：ACTIVE 且 (type, lower(name)) 唯一（07 §3.3 uq_classes_type_name_active）。

-- name: CreateClass :one
INSERT INTO org.classes (id, type, name, college, major, status)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(type), sqlc.arg(name), sqlc.arg(college), sqlc.arg(major), 'ACTIVE')
RETURNING *;

-- name: GetClassByID :one
SELECT * FROM org.classes WHERE id = sqlc.arg(id)::uuid;

-- name: GetClassByTypeAndName :one
-- 任何状态都返回（用于「同名归档 → 恢复 ACTIVE」）；若同时存在 ACTIVE 与 ARCHIVED 行，
-- ACTIVE 优先（唯一索引保证 ACTIVE 至多一条）。
SELECT * FROM org.classes
WHERE type = sqlc.arg(type)
  AND lower(name) = lower(sqlc.arg(name)::text)
ORDER BY (status = 'ACTIVE') DESC, created_at ASC
LIMIT 1;

-- name: ListClasses :many
-- 管理端列表：type 为空表示全部；status 为空表示全部；按名称排序。
SELECT * FROM org.classes
WHERE (sqlc.narg(type)::text IS NULL OR type = sqlc.narg(type)::text)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
ORDER BY name ASC, id ASC;

-- name: UpdateClass :one
-- 改名/学院/专业（类型不可改，08 §2.5 #1）。
UPDATE org.classes
SET name = sqlc.arg(name),
    college = sqlc.arg(college),
    major = sqlc.arg(major),
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: UpdateClassStatus :one
UPDATE org.classes
SET status = sqlc.arg(status),
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid
RETURNING *;

-- name: CountAdminMembers :one
SELECT count(*) FROM org.memberships WHERE admin_class_id = sqlc.arg(class_id)::uuid;

-- name: CountElectiveMembers :one
SELECT count(*) FROM org.memberships WHERE elective_class_id = sqlc.arg(class_id)::uuid;
