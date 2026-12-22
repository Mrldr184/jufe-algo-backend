-- ORG 班级查询（W2-09）：只读写 org.classes（ADR-007 分域）。
-- 唯一性口径：ACTIVE 且 (type, lower(name)) 唯一（《数据长什么样》 uq_classes_type_name_active）。

-- name: CreateClass :one
INSERT INTO org.classes (id, type, name, college, major, status)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(type), sqlc.arg(name), sqlc.arg(college), sqlc.arg(major), 'ACTIVE')
RETURNING *;

-- name: GetClassByID :one
-- member_count 按契约口径统计 org.students 的对应班级列（含未认领/离校/毕业的名单学生）：
-- ADMIN 班看 admin_class_id、ELECTIVE 班看 elective_class_id（contract: Class.member_count）。
SELECT c.*,
       CASE c.type
         WHEN 'ADMIN' THEN (SELECT count(*) FROM org.students s WHERE s.admin_class_id = c.id)
         ELSE (SELECT count(*) FROM org.students s WHERE s.elective_class_id = c.id)
       END::bigint AS member_count
FROM org.classes c
WHERE c.id = sqlc.arg(id)::uuid;

-- name: GetClassByTypeAndName :one
-- 任何状态都返回（用于「同名归档 → 恢复 ACTIVE」）；若同时存在 ACTIVE 与 ARCHIVED 行，
-- ACTIVE 优先（唯一索引保证 ACTIVE 至多一条）。
SELECT * FROM org.classes
WHERE type = sqlc.arg(type)
  AND lower(name) = lower(sqlc.arg(name)::text)
ORDER BY (status = 'ACTIVE') DESC, created_at ASC
LIMIT 1;

-- name: ListClasses :many
-- 班级目录 keyset 分页：type/status 为空表示全部；按 name ASC, id ASC 稳定排序。
-- after_name/after_id 是上一页最后一行的 (name,id)，续页取严格大于该元组的行。
-- 调用方传 limit+1 判断是否还有下一页（用例层截断并给出 HasMore）。
-- member_count 与 GetClassByID 同口径，一次查询带出，避免列表 N+1。
SELECT c.*,
       CASE c.type
         WHEN 'ADMIN' THEN (SELECT count(*) FROM org.students s WHERE s.admin_class_id = c.id)
         ELSE (SELECT count(*) FROM org.students s WHERE s.elective_class_id = c.id)
       END::bigint AS member_count
FROM org.classes c
WHERE (sqlc.narg(type)::text IS NULL OR c.type = sqlc.narg(type)::text)
  AND (sqlc.narg(status)::text IS NULL OR c.status = sqlc.narg(status)::text)
  AND (
    sqlc.narg(after_name)::text IS NULL
    OR (c.name, c.id) > (sqlc.narg(after_name)::text, sqlc.narg(after_id)::uuid)
  )
ORDER BY c.name ASC, c.id ASC
LIMIT COALESCE(sqlc.narg('limit')::int, 2147483647);

-- name: UpdateClass :one
-- 改名/学院/专业（类型不可改，《班级与名单》 #1）。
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
