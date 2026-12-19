-- 周期报告：ORG 只读本域组织计数（认领由 IAM Reader 批量补全）。
-- name: ReportOrganizationCounts :one
SELECT
    (SELECT count(*) FROM org.classes c WHERE c.status = 'ACTIVE')::bigint AS classes_active,
    (SELECT count(*) FROM org.classes c WHERE c.created_at >= sqlc.arg(from_at)::timestamptz AND c.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS classes_created,
    (SELECT count(*) FROM org.memberships m WHERE m.admin_class_id IS NULL AND m.elective_class_id IS NULL)::bigint AS members_without_class,
    (SELECT count(*) FROM org.students s)::bigint AS roster_students,
    (SELECT count(*) FROM org.roster_imports i WHERE i.created_at >= sqlc.arg(from_at)::timestamptz AND i.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS roster_imports,
    (SELECT count(*) FROM org.roster_imports i WHERE i.created_at >= sqlc.arg(from_at)::timestamptz AND i.created_at < sqlc.arg(to_at)::timestamptz AND i.status = 'FAILED')::bigint AS roster_import_failures;

-- name: ReportStudentIDs :many
SELECT s.student_id FROM org.students s ORDER BY s.student_id;
