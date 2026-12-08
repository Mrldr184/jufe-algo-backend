-- OJD 导出读（08 §2.15 #5/#8：导出只来自真实提交流水，零假行）。
-- 键集分页固定 (submitted_at, id) 升序；200000 行预算由 EXP 域在读取前做 count 预估。

-- name: ExportSubmissionsPage :many
-- 单个学生的一页流水；after 为空表示第一页。from_at 含、to_at 不含。
SELECT id, submitted_at, platform, problem_key, problem_name, verdict
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR submitted_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR submitted_at < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(platforms)::text[] IS NULL OR platform = ANY(sqlc.narg(platforms)::text[]))
  AND (sqlc.arg(only_ac)::bool = false OR verdict = 'AC')
  AND (sqlc.narg(after_at)::timestamptz IS NULL
       OR (submitted_at, id) > (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY submitted_at ASC, id ASC
LIMIT sqlc.arg(page_size)::int;

-- name: CountExportSubmissions :one
-- 行数预估（EXP 创建/worker 双预检）；一次查询覆盖全部成员，不逐人 N+1。
SELECT count(*)::bigint
FROM ojdata.submissions
WHERE user_id = ANY(sqlc.arg(user_ids)::uuid[])
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR submitted_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR submitted_at < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(platforms)::text[] IS NULL OR platform = ANY(sqlc.narg(platforms)::text[]))
  AND (sqlc.arg(only_ac)::bool = false OR verdict = 'AC');
