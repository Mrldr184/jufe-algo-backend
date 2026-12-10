-- ORG 名单学生（org.students）：按 10 位学号逐行新增/更新（07 §3.3 / 08 §2.4）。
-- 行政班与选课班各最多一个；至少一个非空。列写入只发生在 app.PlacementService。

-- name: GetStudentForShare :one
-- 认领：锁住学生行，保证并发认领串行（08 §2.2）。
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
