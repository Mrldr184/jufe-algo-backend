-- 删号清理（08 §2.18 / 06 W2-07）：只按 user_id 删除 OJD 自有数据。
-- 调用方（IAM DeleteService）负责事务；DELETE 0 行即成功，重复调用幂等。

-- name: DeleteSubmissionsByUser :exec
DELETE FROM ojdata.submissions WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeletePlatformSnapshotsByUser :exec
DELETE FROM ojdata.platform_snapshots WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteContestParticipationsByUser :exec
DELETE FROM ojdata.contest_participations WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteAchievementUnlocksByUser :exec
DELETE FROM ojdata.achievement_unlocks WHERE user_id = sqlc.arg(user_id)::uuid;
