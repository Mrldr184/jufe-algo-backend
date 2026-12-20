-- 周期报告：TEAM 只读本域团队动态计数（仅当前 ACTIVE 团队；解散队的成员行已删、不回溯）。
-- name: ReportTeamActivity :one
SELECT
    (SELECT count(*) FROM team.teams t WHERE t.status = 'ACTIVE')::bigint AS teams_active,
    (SELECT count(*) FROM team.teams t
      WHERE t.status = 'ACTIVE'
        AND t.created_at >= sqlc.arg(from_at)::timestamptz AND t.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS teams_created,
    (SELECT count(*) FROM team.team_members m
      JOIN team.teams t ON t.id = m.team_id AND t.status = 'ACTIVE'
      WHERE m.joined_at >= sqlc.arg(from_at)::timestamptz AND m.joined_at < sqlc.arg(to_at)::timestamptz)::bigint AS members_joined,
    (SELECT count(*) FROM team.team_applications a
      JOIN team.teams t ON t.id = a.team_id AND t.status = 'ACTIVE'
      WHERE a.created_at >= sqlc.arg(from_at)::timestamptz AND a.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS applications_created,
    (SELECT count(*) FROM team.team_applications a
      JOIN team.teams t ON t.id = a.team_id AND t.status = 'ACTIVE'
      WHERE a.status = 'APPROVED'
        AND a.reviewed_at >= sqlc.arg(from_at)::timestamptz AND a.reviewed_at < sqlc.arg(to_at)::timestamptz)::bigint AS applications_approved;
