-- OJD 写入/读取查询（《统计怎么算》；ADR-018 canonical key 由 ingest 边界负责归一，SQL 不再二次归一）。
-- 只写事实：submissions（完整流水平台）+ platform_snapshots（无流水平台官方快照）。
-- 三数一律读视图 v_platform_totals / v_solved_problems（派生全用视图，库里不存汇总副本）。

-- ── ingest：提交事实（幂等 upsert；力扣不写本表）─────────────────────────
-- 服务端抓取的提交：首写优先，唯一例外是「抓到时还在评测、以 UNKNOWN 落库」的行——
-- 平台判完后下一轮增量会再抓到它，此时允许把 UNKNOWN 改正成终态（《数据从哪里来》）。
-- 已是终态的行永不被覆盖：上游抖动、重放、降级 payload 都不能把判过的结果改回去。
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
) ON CONFLICT (user_id, platform, external_submit_id) DO UPDATE SET
    verdict = EXCLUDED.verdict
WHERE ojdata.submissions.verdict = 'UNKNOWN'
  AND EXCLUDED.verdict <> 'UNKNOWN';

-- 插件分页专用（《数据从哪里来》）：只写事实表并报告是否真正新增；DO NOTHING 命中时无行返回。
-- 插件页按 digest 去重、重放整页不再 ingest，所以这里保持「首写优先」而不是更正语义：
-- accepted 回执必须只数真正新增的行。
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

-- 插件重同步的限时历史语言回填（《数据从哪里来》）：只更正既有行的 language 一列，
-- 不改 verdict/problem_name/contest_id/submitted_at 等其它事实，也不计入 accepted。
-- 只允许从旧值（'' / Others / C++）纠正：旧版插件仍把 34 上报为 C++，不能让它把已回填
-- 的 C++23 等新标签降级覆盖回去；值相同不写（重放/重复同步幂等）。是否允许更新由调用方
-- 按平台与时限窗口决定。
-- name: UpdatePluginSubmissionLanguage :exec
UPDATE ojdata.submissions
SET language = sqlc.arg(language)::text
WHERE user_id = sqlc.arg(user_id)::uuid
  AND platform = sqlc.arg(platform)::text
  AND external_submit_id = sqlc.arg(external_submit_id)::text
  AND language IN ('', 'Others', 'C++')
  AND language IS DISTINCT FROM sqlc.arg(language)::text;

-- 插件重同步的 UNKNOWN→终态改正（《数据从哪里来》）：插件页首写遇到评测中/未识别状态会落
-- UNKNOWN；之后重同步读到终态时，只允许把仍为 UNKNOWN 的既有行改成终态，并在既有
-- problem_name/language 为空时补空。已是终态的行永不被覆盖（守卫 verdict='UNKNOWN'），
-- 重放/值相同为 no-op；是否计入 accepted 仍只由 InsertSubmissionReturning 决定。
-- name: CorrectPluginSubmission :exec
UPDATE ojdata.submissions
SET verdict = sqlc.arg(verdict)::text,
    problem_name = CASE
        WHEN problem_name = '' AND sqlc.arg(problem_name)::text <> '' THEN sqlc.arg(problem_name)::text
        ELSE problem_name
    END,
    language = CASE
        WHEN language = '' AND sqlc.arg(language)::text <> '' THEN sqlc.arg(language)::text
        ELSE language
    END
WHERE user_id = sqlc.arg(user_id)::uuid
  AND platform = sqlc.arg(platform)::text
  AND external_submit_id = sqlc.arg(external_submit_id)::text
  AND verdict = 'UNKNOWN'
  AND sqlc.arg(verdict)::text <> 'UNKNOWN';

-- 无流水平台的官方快照（力扣）：同一 (user, platform, observed_at) 的重复写入按
-- GREATEST 合并，而不是 DO NOTHING——同一时刻的两次观测必须有一致的、无丢失的语义
-- （固定时钟 / 时钟回拨 / 并发重放时，更大的观测不能被先写入的那条吞掉）。
-- 单调不减：每个数值列只升不降；recent_logs_source 取非空的新值。
-- 降级 / 抖动 / 返回 0 仍然无害：GREATEST 与视图的逐列 max 都不回退
-- （《统计怎么算》 夹取；视图按 (user, platform) 取 max）。
-- name: InsertPlatformSnapshot :exec
INSERT INTO ojdata.platform_snapshots (
    user_id, platform, observed_at, total_ac, ac_submits, total_submits, recent_logs_source
) VALUES (
    sqlc.arg(user_id)::uuid, sqlc.arg(platform)::text,
    sqlc.arg(observed_at)::timestamptz, sqlc.arg(total_ac)::bigint,
    sqlc.arg(ac_submits)::bigint, sqlc.arg(total_submits)::bigint,
    sqlc.narg(recent_logs_source)::text
) ON CONFLICT (user_id, platform, observed_at) DO UPDATE SET
    total_ac = GREATEST(platform_snapshots.total_ac, EXCLUDED.total_ac),
    ac_submits = GREATEST(platform_snapshots.ac_submits, EXCLUDED.ac_submits),
    total_submits = GREATEST(platform_snapshots.total_submits, EXCLUDED.total_submits),
    recent_logs_source = COALESCE(EXCLUDED.recent_logs_source, platform_snapshots.recent_logs_source);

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

-- ── 读：statistics / heatmap / platforms（派生全用视图，见 《统计怎么算》）──────
-- CareerTotals：一条 SUM 取生涯三数（力扣已在视图里按 《统计怎么算》 夹取，含在内）。
-- name: CareerTotals :one
SELECT COALESCE(sum(solved), 0)::bigint    AS solved,
       COALESCE(sum(ac_submits), 0)::bigint AS ac_submits,
       COALESCE(sum(submits), 0)::bigint    AS submits
FROM ojdata.v_platform_totals
WHERE user_id = sqlc.arg(user_id)::uuid;

-- PeriodTotals：窗口三数直接数流水（力扣无流水、不参与，《统计怎么算》）。
-- name: PeriodTotals :one
SELECT (count(DISTINCT problem_key) FILTER (WHERE verdict = 'AC'))::bigint AS solved,
       (count(*) FILTER (WHERE verdict = 'AC'))::bigint                    AS ac_submits,
       count(*)::bigint                                                    AS submits
FROM ojdata.submissions
WHERE user_id = sqlc.arg(user_id)::uuid
  AND submitted_at >= sqlc.arg(from_at)::timestamptz
  AND submitted_at < sqlc.arg(to_at)::timestamptz
  AND platform <> 'LEETCODE';

-- name: GetPlatformStats :many
SELECT user_id, platform, solved, ac_submits, submits
FROM ojdata.v_platform_totals
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY platform;

-- ListPlatformSnapshotTimes：每个快照平台（力扣）最近一次观测时间；无快照的平台不出现。
-- name: ListPlatformSnapshotTimes :many
SELECT platform, max(observed_at)::timestamptz AS observed_at
FROM ojdata.platform_snapshots
WHERE user_id = sqlc.arg(user_id)::uuid
GROUP BY platform;

-- ListPlatformSnapshotBaselines：每个快照平台在「基线时刻及之前」的最后一次观测，以及该观测的生涯 AC。
-- 两列都取 max，与视图 v_platform_totals 的夹取口径一致：同一 (user, platform) 的
-- total_ac 只升不降，因此基线 solved 永远不高于当前 solved（delta_24h 不会为负）。
-- name: ListPlatformSnapshotBaselines :many
SELECT platform,
       max(observed_at)::timestamptz AS observed_at,
       max(total_ac)::bigint         AS solved
FROM ojdata.platform_snapshots
WHERE user_id = sqlc.arg(user_id)::uuid
  AND observed_at <= sqlc.arg(at_or_before)::timestamptz
GROUP BY platform;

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
