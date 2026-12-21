-- name: ReportActivityHead :one
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT count(s.id)::bigint AS submits, count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT s.user_id)::bigint AS active_members, count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_members,
    count(DISTINCT (s.user_id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs,
    count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS distinct_ac_problems
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz;

-- name: ReportFirstACPairs :one
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT count(*)::bigint AS first_ac_pairs
FROM ojdata.v_solved_problems v JOIN eligible u ON u.id = v.user_id
WHERE v.first_ac_at >= sqlc.arg(from_at)::timestamptz AND v.first_ac_at < sqlc.arg(to_at)::timestamptz;

-- name: ReportActiveDayCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) , d AS (
  SELECT s.user_id, count(DISTINCT (s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date)::int AS days
  FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
  WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY s.user_id)
SELECT COALESCE(d.days, 0)::int AS days, count(*)::bigint AS users
FROM eligible u LEFT JOIN d ON d.user_id = u.id GROUP BY 1;

-- name: ReportDailyActivity :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT to_char((s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD') AS day,
    count(*)::bigint AS submits, count(*) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT s.user_id)::bigint AS active_users,
    count(DISTINCT (s.user_id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY 1 ORDER BY 1;

-- name: ReportHourBuckets :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT floor(EXTRACT(HOUR FROM s.submitted_at AT TIME ZONE 'Asia/Shanghai') / 6)::int AS bucket,
    count(*)::bigint AS value
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY 1;

-- name: ReportWeekdayCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT EXTRACT(ISODOW FROM s.submitted_at AT TIME ZONE 'Asia/Shanghai')::int - 1 AS weekday,
    count(*)::bigint AS value
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY 1;

-- name: ReportVerdictCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT s.verdict, count(*)::bigint AS value
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY s.verdict;

-- name: ReportLanguageCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT COALESCE(NULLIF(btrim(s.language), ''), '__none__')::text AS label, count(*)::bigint AS value
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY 1;

-- name: ReportPlatformCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT s.platform, count(DISTINCT s.user_id)::bigint AS active_users, count(*)::bigint AS submits,
    count(*) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT (s.user_id, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY s.platform;

-- name: ReportHotProblems :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT s.platform, s.problem_key,
    COALESCE(NULLIF(max(btrim(s.problem_name)), ''), s.problem_key) AS problem_name,
    count(DISTINCT s.user_id)::bigint AS submitters,
    count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_members,
    count(*)::bigint AS submits
FROM eligible u JOIN ojdata.submissions s ON s.user_id = u.id
WHERE s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz GROUP BY s.platform, s.problem_key
ORDER BY count(DISTINCT s.user_id) FILTER (WHERE s.verdict = 'AC') DESC,
    count(DISTINCT s.user_id) DESC, count(*) DESC, s.platform ASC, s.problem_key ASC
LIMIT 10;

-- name: ReportLeetcodeSnapshots :one
WITH eligible AS (SELECT u.id FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false),
snap AS (
  SELECT u.id,
    max(ps.total_ac) FILTER (WHERE ps.observed_at < sqlc.arg(to_at)::timestamptz) AS end_solved,
    max(ps.total_ac) FILTER (WHERE ps.observed_at < sqlc.arg(from_at)::timestamptz) AS start_solved
  FROM eligible u LEFT JOIN ojdata.platform_snapshots ps ON ps.user_id = u.id AND ps.platform = 'LEETCODE'
  GROUP BY u.id)
SELECT count(*) FILTER (WHERE end_solved IS NOT NULL)::bigint AS snapshot_users,
    count(*) FILTER (WHERE start_solved IS NOT NULL)::bigint AS baseline_users,
    COALESCE(sum(end_solved) FILTER (WHERE end_solved IS NOT NULL), 0)::bigint AS solved_total,
    COALESCE(sum(end_solved - start_solved) FILTER (WHERE start_solved IS NOT NULL AND end_solved IS NOT NULL), 0)::bigint AS solved_increase,
    count(*) FILTER (WHERE start_solved IS NOT NULL AND end_solved IS NOT NULL AND end_solved > start_solved)::bigint AS increased_users
FROM snap;

-- name: ReportRanking :many
WITH eligible AS (SELECT u.id, u.name, u.student_id FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false),
hist AS (SELECT s.user_id, max(s.submitted_at) AS last_submit FROM ojdata.submissions s GROUP BY s.user_id)
SELECT u.id::text AS user_id, u.name, COALESCE(u.student_id::text, '')::text AS student_id, COALESCE(c.name, '')::text AS admin_class,
    count(s.id)::bigint AS submits, count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT (s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs,
    count(DISTINCT (s.submitted_at AT TIME ZONE 'Asia/Shanghai')::date)::bigint AS active_days,
    COALESCE(h.last_submit, '0001-01-01T00:00:00Z'::timestamptz)::timestamptz AS last_submit
FROM eligible u LEFT JOIN org.memberships m ON m.user_id = u.id
LEFT JOIN org.classes c ON c.id = m.admin_class_id
LEFT JOIN hist h ON h.user_id = u.id
LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz
GROUP BY u.id, u.name, u.student_id, c.name, h.last_submit ORDER BY u.id;

-- name: ReportClassActivity :many
SELECT c.name, c.type, count(DISTINCT u.id)::bigint AS members,
    count(DISTINCT u.id) FILTER (WHERE s.id IS NOT NULL)::bigint AS active_members,
    count(s.id)::bigint AS submits, count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs
FROM org.classes c
LEFT JOIN org.memberships m ON (c.type = 'ADMIN' AND m.admin_class_id = c.id) OR (c.type = 'ELECTIVE' AND m.elective_class_id = c.id)
LEFT JOIN iam.users u ON u.id = m.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz
WHERE c.status = 'ACTIVE' GROUP BY c.id, c.name, c.type
ORDER BY count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') DESC,
    count(s.id) FILTER (WHERE s.verdict = 'AC') DESC, count(s.id) DESC, c.name ASC, c.id ASC;

-- name: ReportTeamRows :many
SELECT t.name, count(DISTINCT u.id)::bigint AS members,
    count(DISTINCT u.id) FILTER (WHERE s.id IS NOT NULL)::bigint AS active_members,
    count(s.id)::bigint AS submits, count(s.id) FILTER (WHERE s.verdict = 'AC')::bigint AS ac_submits,
    count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC')::bigint AS solved_pairs
FROM team.teams t LEFT JOIN team.team_members tm ON tm.team_id = t.id
LEFT JOIN iam.users u ON u.id = tm.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
LEFT JOIN ojdata.submissions s ON s.user_id = u.id AND s.submitted_at >= sqlc.arg(from_at)::timestamptz AND s.submitted_at < sqlc.arg(to_at)::timestamptz
WHERE t.status = 'ACTIVE' GROUP BY t.id, t.name
ORDER BY count(DISTINCT (u.id, s.platform, s.problem_key)) FILTER (WHERE s.verdict = 'AC') DESC,
    count(s.id) FILTER (WHERE s.verdict = 'AC') DESC, count(s.id) DESC, t.name ASC, t.id ASC;

-- name: ReportContestRows :many
SELECT c.name, c.platform, c.start_at, count(*)::bigint AS participants,
    COALESCE(sum(p.ac_count), 0)::bigint AS ac_total, COALESCE(max(p.ac_count), 0)::bigint AS ac_max
FROM ojdata.contests c JOIN ojdata.contest_participations p ON p.contest_id = c.id
JOIN iam.users u ON u.id = p.user_id AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
WHERE c.start_at >= sqlc.arg(from_at)::timestamptz AND c.start_at < sqlc.arg(to_at)::timestamptz
GROUP BY c.id, c.name, c.platform, c.start_at
ORDER BY c.start_at ASC, c.platform ASC, c.name ASC, c.id ASC;

-- name: ReportAchievementTotals :one
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT count(*)::bigint AS unlocks, count(DISTINCT a.user_id)::bigint AS unlocked_members
FROM eligible u JOIN ojdata.achievement_unlocks a ON a.user_id = u.id
WHERE a.unlocked_at >= sqlc.arg(from_at)::timestamptz AND a.unlocked_at < sqlc.arg(to_at)::timestamptz;

-- name: ReportAchievementBadgeCounts :many
WITH eligible AS (SELECT u.id, u.name, u.created_at FROM iam.users u WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false) SELECT a.achievement_key, count(*)::bigint AS value
FROM eligible u JOIN ojdata.achievement_unlocks a ON a.user_id = u.id
WHERE a.unlocked_at >= sqlc.arg(from_at)::timestamptz AND a.unlocked_at < sqlc.arg(to_at)::timestamptz
GROUP BY a.achievement_key;
