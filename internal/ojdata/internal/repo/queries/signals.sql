-- 成就 Signals 读模型查询（SIGNALS-SPEC §1/§2；完整流水平台 = 5 平台，力扣仅汇总）。

-- name: ListEligibleSignalUsers :many
SELECT id FROM iam.users
WHERE deleted_at IS NULL AND status = 'ACTIVE' AND role <> 'TEACHER' AND is_test = false
ORDER BY id;

-- name: ListSignalEvents :many
SELECT b.user_id, b.platform, b.problem_key, b.verdict, b.submitted_at
FROM ojdata.submissions b
JOIN iam.users u ON u.id = b.user_id
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
  AND b.platform <> 'LEETCODE'
ORDER BY b.user_id, b.submitted_at, b.id;

-- name: ListSignalPlatformTotals :many
WITH solved AS (
    SELECT user_id, platform, count(*)::bigint AS solved
    FROM ojdata.solved_problems GROUP BY user_id, platform
), stats AS (
    SELECT user_id, platform, total_ac, total_submits, ac_submits
    FROM ojdata.platform_stats
)
SELECT u.id AS user_id, p.platform,
       COALESCE(s.solved, 0)::bigint AS solved,
       COALESCE(st.total_ac, 0)::bigint AS total_ac,
       COALESCE(st.total_submits, 0)::bigint AS total_submits,
       COALESCE(st.ac_submits, 0)::bigint AS ac_submits
FROM iam.users u
JOIN (SELECT DISTINCT platform FROM ojdata.platform_stats UNION SELECT DISTINCT platform FROM ojdata.solved_problems) p ON true
LEFT JOIN solved s ON s.user_id = u.id AND s.platform = p.platform
LEFT JOIN stats st ON st.user_id = u.id AND st.platform = p.platform
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY u.id, p.platform;

-- name: ListSignalPasswordCounts :many
SELECT id, password_change_count FROM iam.users
WHERE deleted_at IS NULL AND status = 'ACTIVE' AND role <> 'TEACHER' AND is_test = false;

-- name: ListSignalTeamAggregates :many
WITH member_stats AS (
    SELECT tm.team_id, b.user_id,
           count(*) FILTER (WHERE b.verdict = 'AC')::bigint AS ac,
           count(*) FILTER (WHERE b.verdict = 'WA')::bigint AS wa
    FROM team.team_members tm
    JOIN ojdata.submissions b ON b.user_id = tm.user_id AND b.platform <> 'LEETCODE'
    GROUP BY tm.team_id, b.user_id
), team_totals AS (
    SELECT team_id, sum(ac)::bigint AS ac, sum(wa)::bigint AS wa
    FROM member_stats GROUP BY team_id
)
SELECT tm.user_id, COALESCE(t.ac, 0)::bigint AS team_ac, COALESCE(t.wa, 0)::bigint AS team_wa
FROM team.team_members tm
JOIN team.teams teams ON teams.id = tm.team_id AND teams.status = 'ACTIVE'
LEFT JOIN team_totals t ON t.team_id = tm.team_id;
