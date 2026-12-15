-- TEAM 团队查询（W4-07）：只读写 team.teams（ADR-007 分域）。
-- 队名唯一口径：status='ACTIVE' 时 lower(name) 唯一（《数据长什么样》 uq_teams_name_lower_active）。

-- name: CreateTeam :one
INSERT INTO team.teams (id, name, intro, announcement, leader_id, status)
VALUES (
    sqlc.arg(id)::uuid,
    sqlc.arg(name),
    NULLIF(sqlc.arg(intro)::text, ''),
    NULLIF(sqlc.arg(announcement)::text, ''),
    sqlc.arg(leader_id)::uuid,
    'ACTIVE'
)
RETURNING *;

-- name: GetTeamByID :one
SELECT * FROM team.teams WHERE id = sqlc.arg(id)::uuid;

-- name: LockTeamByID :one
SELECT * FROM team.teams WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: ListTeams :many
-- Keyset: created_at DESC, id DESC；keyword 对队名做大小写不敏感包含匹配。
SELECT * FROM team.teams
WHERE (sqlc.narg(status)::text IS NULL OR status = sqlc.narg(status)::text)
  AND (sqlc.narg(keyword)::text IS NULL OR name ILIKE '%' || sqlc.narg(keyword)::text || '%' ESCAPE '\')
  AND (
      sqlc.narg(cursor_created_at)::timestamptz IS NULL
      OR created_at < sqlc.narg(cursor_created_at)::timestamptz
      OR (created_at = sqlc.narg(cursor_created_at)::timestamptz AND id < sqlc.narg(cursor_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: UpdateTeam :one
-- 改名/简介/公告；仅 ACTIVE 团队可改（状态冲突交给调用方判断）。
UPDATE team.teams
SET name = sqlc.arg(name),
    intro = NULLIF(sqlc.arg(intro)::text, ''),
    announcement = NULLIF(sqlc.arg(announcement)::text, ''),
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid AND status = 'ACTIVE'
RETURNING *;

-- name: UpdateTeamLeader :one
UPDATE team.teams
SET leader_id = sqlc.arg(leader_id)::uuid,
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid AND status = 'ACTIVE'
RETURNING *;

-- name: DisbandTeam :one
-- 解散只改状态；成员行与 pending 申请由同一事务删除/取消。
UPDATE team.teams
SET status = 'DISBANDED',
    updated_at = now()
WHERE id = sqlc.arg(id)::uuid AND status = 'ACTIVE'
RETURNING *;
-- name: ListTeamsByLeader :many
-- 删号 Purge：该用户任队长的团队（任意状态）都要按解散语义清理残留。
SELECT * FROM team.teams
WHERE leader_id = sqlc.arg(leader_id)::uuid
ORDER BY id ASC;
-- name: ListTeamsByIDs :many
-- 批量取队名（申请列表投影用，避免 N+1）。
SELECT * FROM team.teams
WHERE id = ANY(sqlc.arg(ids)::uuid[])
ORDER BY id ASC;
