-- OJD 写入/读取查询（08 §1/§2.5；ADR-018 canonical key 由 ingest 边界负责归一，SQL 不再二次归一）。

-- ── ingest：提交事实（幂等 ON CONFLICT；力扣不写本表）─────────────────────
-- name: InsertSubmission :exec
INSERT INTO ojdata.submissions (
    id, user_id, platform, external_submit_id, problem_key, problem_name,
    verdict, language, submitted_at, contest_id
) VALUES (
    sqlc.arg(id)::uuid, sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(external_submit_id)::text, sqlc.arg(problem_key)::text,
    sqlc.arg(problem_name)::text, sqlc.arg(verdict)::text,
    sqlc.arg(language)::text, sqlc.arg(submitted_at)::timestamptz,
    sqlc.arg(contest_id)::text
) ON CONFLICT (user_id, platform, external_submit_id) DO NOTHING;

-- name: InsertSolvedProblem :exec
INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
VALUES (
    sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(problem_key)::text, sqlc.arg(problem_name)::text,
    sqlc.arg(first_ac_at)::timestamptz
) ON CONFLICT (user_id, platform, problem_key) DO NOTHING;

-- 插件分页专用（08 §2.9-5）：只写事实表并报告是否真正新增；DO NOTHING 命中时无行返回。
-- name: InsertSubmissionReturning :one
INSERT INTO ojdata.submissions (
    id, user_id, platform, external_submit_id, problem_key, problem_name,
    verdict, language, submitted_at, contest_id
) VALUES (
    sqlc.arg(id)::uuid, sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(external_submit_id)::text, sqlc.arg(problem_key)::text,
    sqlc.arg(problem_name)::text, sqlc.arg(verdict)::text,
    sqlc.arg(language)::text, sqlc.arg(submitted_at)::timestamptz,
    sqlc.arg(contest_id)::text
) ON CONFLICT (user_id, platform, external_submit_id) DO NOTHING
RETURNING id;

-- name: InsertSolvedProblemReturning :one
INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, problem_name, first_ac_at)
VALUES (
    sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(problem_key)::text, sqlc.arg(problem_name)::text,
    sqlc.arg(first_ac_at)::timestamptz
) ON CONFLICT (user_id, platform, problem_key) DO NOTHING
RETURNING user_id;

-- name: RecomputeHistoryStats :exec
INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits, ac_submits, updated_at)
SELECT
    sqlc.arg(user_id)::uuid,
    sqlc.arg(platform)::text,
    (SELECT count(*) FROM ojdata.solved_problems s
      WHERE s.user_id = sqlc.arg(user_id)::uuid AND s.platform = sqlc.arg(platform)::text),
    (SELECT count(*) FROM ojdata.submissions b
      WHERE b.user_id = sqlc.arg(user_id)::uuid AND b.platform = sqlc.arg(platform)::text),
    (SELECT count(*) FROM ojdata.submissions b
      WHERE b.user_id = sqlc.arg(user_id)::uuid AND b.platform = sqlc.arg(platform)::text
        AND b.verdict = 'AC'),
    now()
ON CONFLICT (user_id, platform) DO UPDATE SET
    total_ac = GREATEST(ojdata.platform_stats.total_ac, EXCLUDED.total_ac),
    total_submits = EXCLUDED.total_submits,
    ac_submits = EXCLUDED.ac_submits,
    updated_at = now();

-- name: UpsertAggregateStats :exec
INSERT INTO ojdata.platform_stats (
    user_id, platform, total_ac, total_submits, ac_submits, recent_logs_source, updated_at
) VALUES (
    sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(total_ac)::bigint, sqlc.arg(total_submits)::bigint,
    sqlc.arg(ac_submits)::bigint, sqlc.narg(recent_logs_source)::text, now()
) ON CONFLICT (user_id, platform) DO UPDATE SET
    total_ac = GREATEST(ojdata.platform_stats.total_ac, EXCLUDED.total_ac),
    total_submits = GREATEST(ojdata.platform_stats.total_submits, EXCLUDED.total_submits),
    ac_submits = GREATEST(ojdata.platform_stats.ac_submits, EXCLUDED.ac_submits),
    recent_logs_source = COALESCE(EXCLUDED.recent_logs_source, ojdata.platform_stats.recent_logs_source),
    updated_at = now();

-- name: UpsertPlatformDailyStat :exec
INSERT INTO ojdata.platform_daily_stats (user_id, platform, stat_date, submits, updated_at)
VALUES (sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
        sqlc.arg(stat_date)::date, sqlc.arg(submits)::int, now())
ON CONFLICT (user_id, platform, stat_date) DO UPDATE SET
    submits = GREATEST(ojdata.platform_daily_stats.submits, EXCLUDED.submits),
    updated_at = now();

-- ── 读：submissions ───────────────────────────────────────────────────
-- name: ListSubmissions :many
SELECT id, user_id, platform, external_submit_id, problem_key, problem_name,
       verdict, language, submitted_at, contest_id, created_at
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND (sqlc.narg(platform)::text IS NULL OR platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(verdict)::text IS NULL OR verdict = sqlc.narg(verdict)::text)
  AND (sqlc.narg(contest_id)::text IS NULL OR contest_id = sqlc.narg(contest_id)::text)
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR submitted_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR submitted_at <= sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (submitted_at, id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY submitted_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetSubmission :one
SELECT id, user_id, platform, external_submit_id, problem_key, problem_name,
       verdict, language, submitted_at, contest_id, created_at
FROM ojdata.submissions
WHERE id = sqlc.arg(id)::uuid;

-- ── 读：statistics / heatmap / platforms ──────────────────────────────
-- name: CountSolvedProblems :one
SELECT count(*)::bigint FROM ojdata.solved_problems WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: CountSolvedProblemsByPlatform :one
SELECT count(*)::bigint FROM ojdata.solved_problems
WHERE user_id = sqlc.arg(user_id)::uuid AND platform = sqlc.arg(platform)::text;

-- name: GetPlatformStats :many
SELECT user_id, platform, total_ac, total_submits, ac_submits, recent_logs_source, updated_at
FROM ojdata.platform_stats
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY platform;

-- name: CountPeriodSubmissions :one
SELECT count(*)::bigint FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz;

-- name: CountPeriodAC :one
SELECT count(*)::bigint FROM (
    SELECT DISTINCT platform, problem_key
    FROM ojdata.submissions
    WHERE user_id = sqlc.arg(user_id)::uuid
      AND verdict = 'AC'
      AND submitted_at >= sqlc.arg(from_at)::timestamptz
      AND submitted_at < sqlc.arg(to_at)::timestamptz
      AND platform <> 'LEETCODE'
) x;

-- CountPeriodACSubmits 是 period_ac_rate 的分子（08 §1）：与 CountPeriodAC 同一
-- user/窗口/verdict/platform 过滤，但数 AC 提交行而不是 distinct 题目。
-- name: CountPeriodACSubmits :one
SELECT count(*)::bigint FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND verdict = 'AC'
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
  AND platform <> 'LEETCODE';

-- CountPeriodSubmissionsNonLeetCode 是 period_ac_rate 的分母（08 §1）：与
-- CountPeriodACSubmits 同一 submissions 源与窗口过滤，只是不限 verdict；排除力扣。
-- 刻意不复用 period_submits——后者含力扣平台日汇总，会把率算低。
-- name: CountPeriodSubmissionsNonLeetCode :one
SELECT count(*)::bigint FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
  AND platform <> 'LEETCODE';

-- name: CountActiveDays :one
SELECT count(DISTINCT (submitted_at AT TIME ZONE 'Asia/Shanghai')::date)::bigint
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz;

-- name: LastSubmitAt :one
SELECT submitted_at FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY submitted_at DESC
LIMIT 1;

-- name: ListDailyStats :many
SELECT user_id, platform, stat_date, submits, updated_at
FROM ojdata.platform_daily_stats
WHERE user_id = sqlc.arg(user_id)::uuid
  AND stat_date >= sqlc.arg(from_date)::date
  AND stat_date <= sqlc.arg(to_date)::date;

-- name: AggregateSubmitDays :many
SELECT (submitted_at AT TIME ZONE 'Asia/Shanghai')::date AS stat_date, count(*)::bigint AS cnt
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
GROUP BY 1 ORDER BY 1;

-- name: AggregateACDays :many
SELECT (submitted_at AT TIME ZONE 'Asia/Shanghai')::date AS stat_date,
       count(DISTINCT (platform, problem_key))::bigint AS cnt
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND verdict = 'AC'
  AND platform <> 'LEETCODE'
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
GROUP BY 1 ORDER BY 1;
