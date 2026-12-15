-- 成就 Signals 读模型查询（SIGNALS-SPEC §1；完整流水平台 = 5 平台，力扣仅汇总）。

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
-- 三数来自视图 v_platform_totals（力扣已按 《统计怎么算》 夹取）：力扣行 Solved 即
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

-- 团队成就（G#45-#47）拿「成员」和「团队合计」作比，两边必须同源，口径按 《统计怎么算》
-- team_stats：团队 AC = 成员已解决题数之和（视图 v_platform_totals 的 solved，
-- 力扣已夹取）；团队 WA = 成员 WRONG_ANSWER 提交数之和（完整流水平台，力扣无流水）。
-- 只统计榜单资格成员（《统计怎么算》 统一资格）。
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

-- ── 单用户 Signals（GET /api/achievements 的读时进度）─────────────────────────
-- 下面四条是上面批量查询的单用户版本，逐字段同口径：读时进度与每小时作业
-- 若算出两个答案，同一个徽章在「解锁前」和「解锁后」就会跳变。
-- name: GetSignalUserForProgress :one
SELECT password_change_count FROM iam.users
WHERE id = $1 AND deleted_at IS NULL AND status = 'ACTIVE'
  AND role <> 'TEACHER' AND is_test = false;

-- name: ListSignalEventsForUser :many
SELECT problem_key, verdict, submitted_at
FROM ojdata.submissions
WHERE user_id = $1 AND platform <> 'LEETCODE'
ORDER BY submitted_at, id;

-- name: ListSignalPlatformTotalsForUser :many
SELECT platform,
       solved::bigint AS solved,
       solved::bigint AS total_ac,
       submits::bigint AS total_submits,
       ac_submits::bigint AS ac_submits
FROM ojdata.v_platform_totals
WHERE user_id = $1
ORDER BY platform;

-- name: GetSignalTeamAggregateForUser :one
-- 与 ListSignalTeamAggregates 同口径，但只算当前用户所在的一个团队：成员三数用
-- 关联子查询按 user_id 取，避免为了一个团队把全站 submission 聚合一遍
-- （批量版本一小时跑一次可以全量，读路径按请求跑不行）。
WITH my_team AS (
    SELECT tm.team_id
    FROM team.team_members tm
    JOIN team.teams teams ON teams.id = tm.team_id AND teams.status = 'ACTIVE'
    WHERE tm.user_id = $1
    -- 一人一队由唯一索引保证；异常数据下也只认最早加入的那一队，
    -- 否则会把两个队的成员一起求和（而接口只能表达一个队的进度）。
    ORDER BY tm.joined_at, tm.team_id
    LIMIT 1
), eligible_members AS (
    SELECT tm.team_id, u.id AS user_id
    FROM team.team_members tm
    JOIN iam.users u ON u.id = tm.user_id
    WHERE tm.team_id IN (SELECT team_id FROM my_team)
      AND u.deleted_at IS NULL AND u.status = 'ACTIVE'
      AND u.role <> 'TEACHER' AND u.is_test = false
), member_totals AS (
    SELECT m.team_id, m.user_id,
           COALESCE((SELECT sum(t.solved) FROM ojdata.v_platform_totals t
                     WHERE t.user_id = m.user_id), 0)::bigint AS member_solved,
           (SELECT count(*) FROM ojdata.submissions b
            WHERE b.user_id = m.user_id AND b.verdict = 'WRONG_ANSWER'
              AND b.platform <> 'LEETCODE')::bigint AS member_wa
    FROM eligible_members m
)
SELECT COALESCE(sum(member_solved), 0)::bigint AS team_ac,
       COALESCE(sum(member_wa), 0)::bigint AS team_wa
FROM member_totals;
