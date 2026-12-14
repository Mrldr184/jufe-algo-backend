-- ORG 导入日志（org.roster_imports）：一次上传一条，只记摘要（《数据长什么样》）。
-- 解析/行校验失败也留一条 FAILED（error_message 带文件名+行号，仅后台可见）。

-- name: AcquireRosterImportLock :exec
-- 导入之间串行：同一时刻只允许一个导入事务写 students/classes/memberships。
SELECT pg_advisory_xact_lock(hashtext('org.roster_import'));

-- name: CreateRosterImport :one
INSERT INTO org.roster_imports
  (id, kind, file_name, total_rows, inserted_rows, updated_rows, unchanged_rows, status, error_message, uploaded_by)
VALUES
  (sqlc.arg(id)::uuid, sqlc.arg(kind), sqlc.arg(file_name),
   sqlc.arg(total_rows)::int, sqlc.arg(inserted_rows)::int, sqlc.arg(updated_rows)::int,
   sqlc.arg(unchanged_rows)::int, sqlc.arg(status), sqlc.narg(error_message), sqlc.arg(uploaded_by)::uuid)
RETURNING *;

-- name: ListRosterImports :many
-- 后台列表（keyset：created_at DESC, id DESC），可按 kind/status 过滤。
SELECT * FROM org.roster_imports
WHERE (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(before_created_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;
