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
-- 三数来自视图 v_platform_totals（力扣已按 08 §3.3 夹取）：力扣行 Solved 即
-- greatest(ac_submits, total_ac)，所以 total_ac 与 solved 同源，不再有汇总副本。
SELECT u.id AS user_id, p.platform,
       COALESCE(t.solved, 0)::bigint AS solved,
       COALESCE(t.solved, 0)::bigint AS total_ac,
       COALESCE(t.submits, 0)::bigint AS total_submits,
       COALESCE(t.ac_submits, 0)::bigint AS ac_submits
FROM iam.users u
JOIN (SELECT DISTINCT platform FROM ojdata.v_platform_totals) p ON true
LEFT JOIN ojdata.v_platform_totals t ON t.user_id = u.id AND t.platform = p.platform
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY u.id, p.platform;

-- name: ListSignalPasswordCounts :many
SELECT id, password_change_count FROM iam.users
WHERE deleted_at IS NULL AND status = 'ACTIVE' AND role <> 'TEACHER' AND is_test = false;

-- 团队成就（G#45-#47）拿「成员」和「团队合计」作比，两边必须同源，口径按 08 §1
-- team_stats：团队 AC = 成员已解决题数之和（视图 v_platform_totals 的 solved，
-- 力扣已夹取）；团队 WA = 成员 WRONG_ANSWER 提交数之和（完整流水平台，力扣无流水）。
-- 只统计榜单资格成员（08 §1 统一资格）。
-- name: ListSignalTeamAggregates :many
WITH eligible_members AS (
    SELECT tm.team_id, u.id AS user_id
    FROM team.team_members tm
    JOIN iam.users u ON u.id = tm.user_id
    WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE'
      AND u.role <> 'TEACHER' AND u.is_test = false
), totals AS (
    SELECT user_id, sum(solved)::bigint AS solved
    FROM ojdata.v_platform_totals
    GROUP BY user_id
), member_ac AS (
    SELECT m.team_id, m.user_id, COALESCE(t.solved, 0) AS member_solved
    FROM eligible_members m
    LEFT JOIN totals t ON t.user_id = m.user_id
), member_wa AS (
    SELECT m.team_id, m.user_id, count(b.*)::bigint AS wa
    FROM eligible_members m
    LEFT JOIN ojdata.submissions b ON b.user_id = m.user_id
      AND b.verdict = 'WRONG_ANSWER' AND b.platform <> 'LEETCODE'
    GROUP BY m.team_id, m.user_id
), team_totals AS (
    SELECT a.team_id, sum(a.member_solved)::bigint AS ac, sum(w.wa)::bigint AS wa
    FROM member_ac a
    JOIN member_wa w ON w.team_id = a.team_id AND w.user_id = a.user_id
    GROUP BY a.team_id
)
SELECT a.user_id, COALESCE(t.ac, 0)::bigint AS team_ac, COALESCE(t.wa, 0)::bigint AS team_wa
FROM member_ac a
JOIN team.teams teams ON teams.id = a.team_id AND teams.status = 'ACTIVE'
LEFT JOIN team_totals t ON t.team_id = a.team_id
ORDER BY a.user_id;
