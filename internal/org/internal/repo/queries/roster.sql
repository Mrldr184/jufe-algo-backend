-- ORG 名单批次与条目（W2-10/W2-11/W2-12）。
-- 批次状态机：PREVIEWED -> COMMITTED（FAILED 为解析失败留档）。

-- name: CreateRosterBatch :one
INSERT INTO org.roster_batches
  (id, kind, file_name, file_size_bytes, file_sha256, status, total_rows, added_rows, updated_rows, unchanged_rows, diff, uploaded_by)
VALUES
  (sqlc.arg(id)::uuid, sqlc.arg(kind), sqlc.arg(file_name), sqlc.arg(file_size_bytes)::bigint,
   sqlc.arg(file_sha256), 'PREVIEWED', sqlc.arg(total_rows)::int, sqlc.arg(added_rows)::int,
   sqlc.arg(updated_rows)::int, sqlc.arg(unchanged_rows)::int, sqlc.arg(diff)::jsonb, sqlc.arg(uploaded_by)::uuid)
RETURNING *;

-- name: GetRosterBatch :one
SELECT * FROM org.roster_batches WHERE id = sqlc.arg(id)::uuid;

-- name: GetRosterBatchForUpdate :one
-- commit CAS 前置锁：事务内锁定批次行，避免并发双提交（08 §2.4 #2）。
SELECT * FROM org.roster_batches WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: GetRosterBatchBySHA :one
-- 重复文件检测：同 kind+sha256 的 PREVIEWED/COMMITTED 批次存在则拒绝（08 §2.4 #4）。
SELECT * FROM org.roster_batches
WHERE kind = sqlc.arg(kind)
  AND file_sha256 = sqlc.arg(file_sha256)
  AND status IN ('PREVIEWED','COMMITTED')
LIMIT 1;

-- name: UpdateRosterBatchPreview :exec
UPDATE org.roster_batches
SET total_rows = sqlc.arg(total_rows)::int,
    added_rows = sqlc.arg(added_rows)::int,
    updated_rows = sqlc.arg(updated_rows)::int,
    unchanged_rows = sqlc.arg(unchanged_rows)::int,
    diff = sqlc.arg(diff)::jsonb
WHERE id = sqlc.arg(id)::uuid AND status = 'PREVIEWED';

-- name: CommitRosterBatch :one
-- CAS PREVIEWED -> COMMITTED；并发下只有一个 UPDATE 命中（返回 0 行 → 409）。
UPDATE org.roster_batches
SET status = 'COMMITTED',
    committed_at = now(),
    total_rows = sqlc.arg(total_rows)::int,
    added_rows = sqlc.arg(added_rows)::int,
    updated_rows = sqlc.arg(updated_rows)::int,
    unchanged_rows = sqlc.arg(unchanged_rows)::int,
    diff = sqlc.arg(diff)::jsonb
WHERE id = sqlc.arg(id)::uuid AND status = 'PREVIEWED'
RETURNING *;

-- name: MarkRosterBatchFailed :exec
UPDATE org.roster_batches SET status = 'FAILED' WHERE id = sqlc.arg(id)::uuid AND status = 'PREVIEWED';

-- name: CreateRosterEntry :exec
INSERT INTO org.roster_entries
  (id, batch_id, row_no, student_id, name, college, major, class_name, source_row)
VALUES
  (sqlc.arg(id)::uuid, sqlc.arg(batch_id)::uuid, sqlc.arg(row_no)::int, sqlc.arg(student_id),
   sqlc.arg(name), sqlc.arg(college), sqlc.arg(major), sqlc.arg(class_name), sqlc.arg(source_row)::jsonb);

-- name: MarkRosterEntriesCommitted :execrows
UPDATE org.roster_entries SET committed_at = now()
WHERE batch_id = sqlc.arg(batch_id)::uuid AND committed_at IS NULL;

-- name: ListRosterEntries :many
SELECT * FROM org.roster_entries WHERE batch_id = sqlc.arg(batch_id)::uuid ORDER BY row_no;

-- name: ListLatestCommittedEntries :many
-- 逐人「最近一条 committed 记录」（08 §2.4 #1）：每个 (student_id, kind) 取最新。
SELECT DISTINCT ON (e.student_id, b.kind)
    e.student_id, e.name, e.college, e.major, e.class_name, b.kind, e.batch_id
FROM org.roster_entries e
JOIN org.roster_batches b ON b.id = e.batch_id
WHERE e.student_id = ANY(sqlc.arg(student_ids)::varchar[])
  AND e.committed_at IS NOT NULL
ORDER BY e.student_id, b.kind, e.committed_at DESC;

-- name: ListLatestCommittedEntriesForStudent :many
-- 认领用：单个学号在 ADMIN/ELECTIVE 各自最近一条 committed 记录。
SELECT DISTINCT ON (b.kind)
    e.student_id, e.name, e.class_name, b.kind, e.batch_id
FROM org.roster_entries e
JOIN org.roster_batches b ON b.id = e.batch_id
WHERE e.student_id = sqlc.arg(student_id)::varchar
  AND e.committed_at IS NOT NULL
ORDER BY b.kind, e.committed_at DESC;
-- name: ListRosterBatches :many
-- 管理端批次列表（keyset：created_at DESC, id DESC），支持 kind/status 过滤。
SELECT * FROM org.roster_batches
WHERE (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(before_created_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(page_size)::int;
