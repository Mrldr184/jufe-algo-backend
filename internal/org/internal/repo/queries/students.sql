-- ORG 名单学生（org.students）：按 10 位学号逐行新增/更新（《数据长什么样》 / 《班级与名单》）。
-- 行政班与选课班各最多一个；至少一个非空。列写入只发生在 app.PlacementService。

-- name: GetStudentForShare :one
-- 认领：锁住学生行，保证并发认领串行（《用户与登录》）。
SELECT * FROM org.students WHERE student_id = sqlc.arg(student_id)::varchar FOR SHARE;

-- name: GetStudentForUpdate :one
-- 导入：先读当前行再决定新增/更新/未变，计数与“空值不覆盖”都依赖这次读取。
SELECT * FROM org.students WHERE student_id = sqlc.arg(student_id)::varchar FOR UPDATE;

-- name: InsertStudent :exec
INSERT INTO org.students (student_id, name, college, major, admin_class_id, elective_class_id)
VALUES (
  sqlc.arg(student_id)::varchar,
  sqlc.arg(name),
  sqlc.arg(college),
  sqlc.arg(major),
  sqlc.narg(admin_class_id)::uuid,
  sqlc.narg(elective_class_id)::uuid
);

-- name: UpdateStudentAdmin :exec
-- ADMIN 名单：姓名/学院/专业/行政班由名单决定（学院/专业空值由调用方保留旧值）。
UPDATE org.students
SET name = sqlc.arg(name),
    college = sqlc.arg(college),
    major = sqlc.arg(major),
    admin_class_id = sqlc.arg(admin_class_id)::uuid,
    updated_at = now()
WHERE student_id = sqlc.arg(student_id)::varchar;

-- name: UpdateStudentElective :exec
-- ELECTIVE 名单：只改选课班，姓名/学院/专业/行政班保持原样。
UPDATE org.students
SET elective_class_id = sqlc.arg(elective_class_id)::uuid,
    updated_at = now()
WHERE student_id = sqlc.arg(student_id)::varchar;

-- name: MoveAdminStudents :execrows
-- 合并班级：把学生的行政班从源班迁到目标班。
UPDATE org.students
SET admin_class_id = sqlc.arg(target_class_id)::uuid,
    updated_at = now()
WHERE admin_class_id = sqlc.arg(source_class_id)::uuid;

-- name: MoveElectiveStudents :execrows
UPDATE org.students
SET elective_class_id = sqlc.arg(target_class_id)::uuid,
    updated_at = now()
WHERE elective_class_id = sqlc.arg(source_class_id)::uuid;

-- name: CountAdminStudents :one
SELECT count(*) FROM org.students WHERE admin_class_id = sqlc.arg(class_id)::uuid;

-- name: CountElectiveStudents :one
SELECT count(*) FROM org.students WHERE elective_class_id = sqlc.arg(class_id)::uuid;

-- name: ListStudentsByIDs :many
SELECT * FROM org.students WHERE student_id = ANY(sqlc.arg(student_ids)::varchar[]);

-- name: ListStudentsInScope :many
-- 名单浏览 / 清空预演：kind（按当前归属列）+ class_id + keyword 收窄，按 student_id keyset。
-- page_size 为 NULL 表示不限制：清空要一次取全量命中行（表规模 ≤ 数千行，《班级与名单》）。
-- keyword 由调用方先转义（\ % _ 按字面），这里用 ESCAPE '\' 把转义字符写死，
-- 否则 keyword 里的 % / _ 会变成通配符 —— 而 postRosterClear 是破坏性接口。
SELECT * FROM org.students
WHERE (sqlc.narg(kind)::text IS NULL
       OR (sqlc.narg(kind)::text = 'ADMIN' AND admin_class_id IS NOT NULL)
       OR (sqlc.narg(kind)::text = 'ELECTIVE' AND elective_class_id IS NOT NULL))
  AND (sqlc.narg(class_id)::uuid IS NULL
       OR admin_class_id = sqlc.narg(class_id)::uuid
       OR elective_class_id = sqlc.narg(class_id)::uuid)
  AND (sqlc.narg(keyword)::text IS NULL
       OR student_id LIKE sqlc.narg(keyword)::text || '%' ESCAPE '\'
       OR name ILIKE '%' || sqlc.narg(keyword)::text || '%' ESCAPE '\')
  AND (sqlc.narg(before_student_id)::varchar IS NULL
       OR student_id > sqlc.narg(before_student_id)::varchar)
ORDER BY student_id ASC
LIMIT sqlc.narg(page_size)::int;

-- name: UpdateStudentManual :exec
-- 管理员手动纠错：整行替换姓名/学院/专业/两个班级列（学号不可改）。
UPDATE org.students
SET name = sqlc.arg(name),
    college = sqlc.arg(college),
    major = sqlc.arg(major),
    admin_class_id = sqlc.narg(admin_class_id)::uuid,
    elective_class_id = sqlc.narg(elective_class_id)::uuid,
    updated_at = now()
WHERE student_id = sqlc.arg(student_id)::varchar;

-- name: DeleteStudentsByIDs :execrows
-- 名单行物理删除（无软删列）；调用方在同一事务里清空这些学生账号的 memberships 列。
DELETE FROM org.students WHERE student_id = ANY(sqlc.arg(student_ids)::varchar[]);

-- name: DetachAdminClassesByIDs :execrows
-- 清空行政班归属；两列都为 NULL 的行必须先删掉，否则触发 ck_students_has_class。
UPDATE org.students SET admin_class_id = NULL, updated_at = now()
WHERE student_id = ANY(sqlc.arg(student_ids)::varchar[]);

-- name: DetachElectiveClassesByIDs :execrows
UPDATE org.students SET elective_class_id = NULL, updated_at = now()
WHERE student_id = ANY(sqlc.arg(student_ids)::varchar[]);
