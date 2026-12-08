-- TEAM 成员查询（W4-07）：只读写 team.team_members。
-- 一人一队由 uq_team_members_user 唯一索引兜底。

-- name: CreateTeamMember :exec
INSERT INTO team.team_members (team_id, user_id, role)
VALUES (sqlc.arg(team_id)::uuid, sqlc.arg(user_id)::uuid, sqlc.arg(role));

-- name: DeleteTeamMember :execrows
DELETE FROM team.team_members
WHERE team_id = sqlc.arg(team_id)::uuid AND user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteTeamMembersByTeam :execrows
DELETE FROM team.team_members WHERE team_id = sqlc.arg(team_id)::uuid;

-- name: ListTeamMembers :many
SELECT * FROM team.team_members
WHERE team_id = sqlc.arg(team_id)::uuid
ORDER BY (role = 'LEADER') DESC, joined_at ASC, user_id ASC;

-- name: CountTeamMembers :one
SELECT count(*) FROM team.team_members WHERE team_id = sqlc.arg(team_id)::uuid;

-- name: GetTeamMember :one
SELECT * FROM team.team_members
WHERE team_id = sqlc.arg(team_id)::uuid AND user_id = sqlc.arg(user_id)::uuid;

-- name: GetTeamMembershipByUser :one
SELECT * FROM team.team_members WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: UpdateTeamMemberRole :exec
UPDATE team.team_members
SET role = sqlc.arg(role)
WHERE team_id = sqlc.arg(team_id)::uuid AND user_id = sqlc.arg(user_id)::uuid;
-- name: DeleteTeamMembersByUser :execrows
-- 删号 Purge：移除该用户剩余成员行（队长团队已在 Purge 中解散）。
DELETE FROM team.team_members WHERE user_id = sqlc.arg(user_id)::uuid;
-- name: CountTeamMembersByTeamIDs :many
-- 团队列表投影的成员数（一次批量查询，避免 N+1）。
SELECT team_id, count(*) AS member_count
FROM team.team_members
WHERE team_id = ANY(sqlc.arg(team_ids)::uuid[])
GROUP BY team_id;
