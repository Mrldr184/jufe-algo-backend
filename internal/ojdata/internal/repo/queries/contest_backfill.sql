-- 比赛反推与赛历投影（08 §2.16「参赛记录来源」）。
--
-- 调用方按固定顺序执行，写入优先级即为「赛历优先」：
--   1) 赛历投影：contest_calendar 中有、contests 中还没有的比赛，按赛历的
--      title/url/start_at/end_at 补一行（总题数未知记 0）；
--   2) 提交反推：submissions.contest_id 非空且 contests 中还没有对应行时，
--      用提交聚合出的起止时间与题数补一行；名称/时间优先取赛历；
--   3) 参赛记录：对已落到 contests 的比赛，按 (contest_id, user_id) 聚合
--      submissions 写 contest_participations（AC 题数=distinct AC，
--      总题数=本人提交过的题数近似）。
-- 三步只增/只补不删；第 1/2 步用 ON CONFLICT DO NOTHING，绝不覆盖已有行
-- （赛历真实名、官方名次等）；rank 用 CASE 保护，反推行 rank=0 不覆盖已知名次。

-- name: ListCalendarContestCandidates :many
SELECT cal.platform, cal.external_contest_id, cal.title, cal.url, cal.start_at, cal.end_at
FROM ojdata.contest_calendar cal
WHERE NOT EXISTS (
    SELECT 1 FROM ojdata.contests c
    WHERE c.platform = cal.platform AND c.external_contest_id = cal.external_contest_id
)
ORDER BY cal.start_at ASC, cal.platform ASC, cal.external_contest_id ASC;

-- name: ListSubmissionContestCandidates :many
SELECT s.platform,
       s.contest_id,
       COALESCE(cal.title, '')::text AS calendar_title,
       COALESCE(cal.url, '')::text AS calendar_url,
       cal.start_at AS calendar_start_at,
       cal.end_at AS calendar_end_at,
       min(s.submitted_at)::timestamptz AS first_submit_at,
       max(s.submitted_at)::timestamptz AS last_submit_at,
       count(DISTINCT s.problem_key) AS problem_count
FROM ojdata.submissions s
LEFT JOIN ojdata.contest_calendar cal
       ON cal.platform = s.platform AND cal.external_contest_id = s.contest_id
WHERE s.contest_id <> ''
  AND NOT EXISTS (
      SELECT 1 FROM ojdata.contests c
      WHERE c.platform = s.platform AND c.external_contest_id = s.contest_id
  )
GROUP BY s.platform, s.contest_id, cal.title, cal.url, cal.start_at, cal.end_at
ORDER BY s.platform ASC, s.contest_id ASC;

-- name: InsertContestIfAbsent :execrows
INSERT INTO ojdata.contests (
    id, platform, external_contest_id, name, url, start_at, end_at, total_count,
    created_at, updated_at
) VALUES (
    sqlc.arg(id)::uuid, sqlc.arg(platform)::text, sqlc.arg(external_contest_id)::text,
    sqlc.arg(name)::text, sqlc.arg(url)::text, sqlc.arg(start_at)::timestamptz,
    sqlc.narg(end_at)::timestamptz, sqlc.arg(total_count)::int,
    sqlc.arg(now_at)::timestamptz, sqlc.arg(now_at)::timestamptz
) ON CONFLICT (platform, external_contest_id) DO NOTHING;

-- name: BackfillContestParticipations :execrows
INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
SELECT c.id, s.user_id, 0,
       count(DISTINCT s.problem_key) FILTER (WHERE s.verdict = 'AC')::int,
       count(DISTINCT s.problem_key)::int
FROM ojdata.submissions s
JOIN ojdata.contests c
  ON c.platform = s.platform AND c.external_contest_id = s.contest_id
WHERE s.contest_id <> ''
GROUP BY c.id, s.user_id
ON CONFLICT (contest_id, user_id) DO UPDATE SET
    ac_count = EXCLUDED.ac_count,
    total_count = EXCLUDED.total_count,
    rank = CASE WHEN EXCLUDED.rank > 0 THEN EXCLUDED.rank ELSE contest_participations.rank END;
