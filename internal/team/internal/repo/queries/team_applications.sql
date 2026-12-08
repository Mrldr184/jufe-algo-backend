-- TEAM 申请查询（W4-07）：只读写 team.team_applications。
-- pending 唯一：uq_team_applications_pending (team_id, user_id) WHERE status='PENDING'。

-- name: CreateTeamApplication :one
INSERT INTO team.team_applications (id, team_id, user_id, status, reason)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(team_id)::uuid, sqlc.arg(user_id)::uuid, 'PENDING', NULLIF(sqlc.arg(reason)::text, ''))
RETURNING *;

-- name: GetTeamApplicationByID :one
SELECT * FROM team.team_applications WHERE id = sqlc.arg(id)::uuid;

-- name: ListTeamApplications :many
-- 管理员 REVIEW 范围：全部团队；keyset 按 created_at DESC, id DESC。
SELECT * FROM team.team_applications
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (
      sqlc.narg(cursor_created_at)::timestamptz IS NULL
      OR created_at < sqlc.narg(cursor_created_at)::timestamptz
      OR (created_at = sqlc.narg(cursor_created_at)::timestamptz AND id < sqlc.narg(cursor_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListTeamApplicationsByTeam :many
SELECT * FROM team.team_applications
WHERE team_id = sqlc.arg(team_id)::uuid
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (
      sqlc.narg(cursor_created_at)::timestamptz IS NULL
      OR created_at < sqlc.narg(cursor_created_at)::timestamptz
      OR (created_at = sqlc.narg(cursor_created_at)::timestamptz AND id < sqlc.narg(cursor_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListTeamApplicationsByUser :many
SELECT * FROM team.team_applications
WHERE user_id = sqlc.arg(user_id)::uuid
  AND (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (
      sqlc.narg(cursor_created_at)::timestamptz IS NULL
      OR created_at < sqlc.narg(cursor_created_at)::timestamptz
      OR (created_at = sqlc.narg(cursor_created_at)::timestamptz AND id < sqlc.narg(cursor_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: DecideTeamApplication :one
-- CAS: 只有仍为 PENDING 的申请能被审批（并发双审批第二个拿不到行）。
UPDATE team.team_applications
SET status = sqlc.arg(status),
    reason = COALESCE(NULLIF(sqlc.arg(reason)::text, ''), reason),
    reviewer_id = sqlc.arg(reviewer_id)::uuid,
    reviewed_at = sqlc.arg(reviewed_at)
WHERE id = sqlc.arg(id)::uuid AND status = 'PENDING'
RETURNING *;

-- name: CancelTeamApplication :one
UPDATE team.team_applications
SET status = 'CANCELLED',
    reviewed_at = sqlc.arg(reviewed_at)
WHERE id = sqlc.arg(id)::uuid
  AND user_id = sqlc.arg(user_id)::uuid
  AND status = 'PENDING'
RETURNING *;

-- name: CancelOtherPendingApplications :execrows
UPDATE team.team_applications
SET status = 'CANCELLED',
    reviewed_at = sqlc.arg(reviewed_at)
WHERE user_id = sqlc.arg(user_id)::uuid
  AND status = 'PENDING'
  AND team_id <> sqlc.arg(except_team_id)::uuid;

-- name: CancelPendingApplicationsByTeam :execrows
UPDATE team.team_applications
SET status = 'CANCELLED',
    reviewed_at = sqlc.arg(reviewed_at)
WHERE team_id = sqlc.arg(team_id)::uuid AND status = 'PENDING';

-- name: MarkTeamApplicationViewed :one
UPDATE team.team_applications
SET viewed_by_applicant = true
WHERE id = sqlc.arg(id)::uuid AND user_id = sqlc.arg(user_id)::uuid
RETURNING *;

-- name: CountPendingApplicationsByLeader :one
-- R-W4-11: 组长红点 = 本队 PENDING 申请数（只算 ACTIVE 团队）。
SELECT count(*)
FROM team.team_applications a
JOIN team.teams t ON t.id = a.team_id
WHERE t.leader_id = sqlc.arg(leader_id)::uuid
  AND t.status = 'ACTIVE'
  AND a.status = 'PENDING';

-- name: CountUnreadProcessedApplicationsByUser :one
-- R-W4-11: 非组长红点 = 我的申请中已处理且未读的数量。
SELECT count(*)
FROM team.team_applications
WHERE user_id = sqlc.arg(user_id)::uuid
  AND status <> 'PENDING'
  AND viewed_by_applicant = false;
-- name: DeleteTeamApplicationsByUser :execrows
-- 删号 Purge：删除该用户的全部申请（所有状态，08 §2.18）。
DELETE FROM team.team_applications WHERE user_id = sqlc.arg(user_id)::uuid;