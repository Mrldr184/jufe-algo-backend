-- OJD 只读计数（《用户与登录》）：按平台统计用户当前提交行数；解绑确认文案复用同一口径。
-- name: CountSubmissionsByPlatform :many
SELECT platform, count(*)::bigint AS total
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
GROUP BY platform;
