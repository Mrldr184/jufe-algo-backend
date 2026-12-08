-- IAM 导出身份批量读（08 §2.15 #8：学号/姓名只出现在文件名）。
-- 只给 EXP 的 worker 使用；含已软删用户：导出作业可能在删号竞态中收尾，
-- 身份仅用于文件名，缺行时调用方回落 user-<id>。

-- name: GetUsersExportIdentities :many
SELECT id, username, name, student_id
FROM iam.users
WHERE id = ANY(sqlc.arg(user_ids)::uuid[]);
