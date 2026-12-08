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

-- 团队成就（G#45-#47）拿「成员」和「团队合计」作比，两边必须同源，口径按 08 §1
-- team_stats：团队 AC = 成员 career_ac 之和（非力扣 solved 行 + 力扣
-- GREATEST(total_ac, solved 行)）；团队 WA = 成员 WRONG_ANSWER 提交数之和
-- （完整流水平台，力扣无流水）。只统计榜单资格成员（08 §1 统一资格）。
-- name: ListSignalTeamAggregates :many
WITH eligible_members AS (
    SELECT tm.team_id, u.id AS user_id
    FROM team.team_members tm
    JOIN iam.users u ON u.id = tm.user_id
    WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE'
      AND u.role <> 'TEACHER' AND u.is_test = false
), solved AS (
    SELECT user_id,
           count(*) FILTER (WHERE platform <> 'LEETCODE') AS non_ll,
           count(*) FILTER (WHERE platform = 'LEETCODE') AS ll_solved
    FROM ojdata.solved_problems
    GROUP BY user_id
), ll_stats AS (
    SELECT user_id, max(total_ac) FILTER (WHERE platform = 'LEETCODE') AS ll_total
    FROM ojdata.platform_stats
    GROUP BY user_id
), member_ac AS (
    SELECT m.team_id, m.user_id,
           COALESCE(s.non_ll, 0)
             + GREATEST(COALESCE(l.ll_total, 0), COALESCE(s.ll_solved, 0)) AS career_ac
    FROM eligible_members m
    LEFT JOIN solved s ON s.user_id = m.user_id
    LEFT JOIN ll_stats l ON l.user_id = m.user_id
), member_wa AS (
    SELECT m.team_id, m.user_id, count(b.*)::bigint AS wa
    FROM eligible_members m
    LEFT JOIN ojdata.submissions b ON b.user_id = m.user_id
      AND b.verdict = 'WRONG_ANSWER' AND b.platform <> 'LEETCODE'
    GROUP BY m.team_id, m.user_id
), team_totals AS (
    SELECT a.team_id, sum(a.career_ac)::bigint AS ac, sum(w.wa)::bigint AS wa
    FROM member_ac a
    JOIN member_wa w ON w.team_id = a.team_id AND w.user_id = a.user_id
    GROUP BY a.team_id
)
SELECT a.user_id, COALESCE(t.ac, 0)::bigint AS team_ac, COALESCE(t.wa, 0)::bigint AS team_wa
FROM member_ac a
JOIN team.teams teams ON teams.id = a.team_id AND teams.status = 'ACTIVE'
LEFT JOIN team_totals t ON t.team_id = a.team_id
ORDER BY a.user_id;
