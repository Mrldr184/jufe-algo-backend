-- 周期报告：TEAM 只读本域团队动态计数。
-- name: ReportTeamActivity :one
SELECT
    (SELECT count(*) FROM team.teams t WHERE t.status = 'ACTIVE')::bigint AS teams_active,
    (SELECT count(*) FROM team.teams t WHERE t.created_at >= sqlc.arg(from_at)::timestamptz AND t.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS teams_created,
    (SELECT count(*) FROM team.team_members m WHERE m.joined_at >= sqlc.arg(from_at)::timestamptz AND m.joined_at < sqlc.arg(to_at)::timestamptz)::bigint AS members_joined,
    (SELECT count(*) FROM team.team_applications a WHERE a.created_at >= sqlc.arg(from_at)::timestamptz AND a.created_at < sqlc.arg(to_at)::timestamptz)::bigint AS applications_created,
    (SELECT count(*) FROM team.team_applications a WHERE a.status = 'APPROVED' AND a.reviewed_at >= sqlc.arg(from_at)::timestamptz AND a.reviewed_at < sqlc.arg(to_at)::timestamptz)::bigint AS applications_approved;
