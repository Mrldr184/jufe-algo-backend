-- OJD 第二部分查询：排行榜快照、比赛/站内榜、赛历（08 §2.10/§2.16/§2.20）。

-- ── 排行榜：全量榜（排序在全量结果上做，分页只切 keyset）──────────────
-- name: RankGlobal :many
WITH solved AS (
    SELECT user_id,
           count(*) FILTER (WHERE platform <> 'LEETCODE') AS non_ll,
           count(*) FILTER (WHERE platform = 'LEETCODE') AS ll_solved
    FROM ojdata.solved_problems GROUP BY user_id
), ll_stats AS (
    SELECT user_id, max(total_ac) FILTER (WHERE platform = 'LEETCODE') AS ll_total
    FROM ojdata.platform_stats GROUP BY user_id
), week AS (
    SELECT user_id, count(DISTINCT (platform, problem_key)) AS cnt
    FROM ojdata.submissions
    WHERE verdict = 'AC' AND platform <> 'LEETCODE'
      AND submitted_at >= sqlc.arg(week_start)::timestamptz
      AND submitted_at < sqlc.arg(now_at)::timestamptz
    GROUP BY user_id
), last AS (
    SELECT user_id, max(submitted_at) AS m FROM ojdata.submissions GROUP BY user_id
)
SELECT u.id, u.username, u.name, u.role,
       COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0)) AS score,
       COALESCE(week.cnt, 0) AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
LEFT JOIN solved ON solved.user_id = u.id
LEFT JOIN ll_stats ON ll_stats.user_id = u.id
LEFT JOIN week ON week.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN team.team_members tm ON tm.user_id = u.id
LEFT JOIN team.teams team ON team.id = tm.team_id AND team.status = 'ACTIVE'
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(week.cnt, 0)
              ELSE COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0))
         END DESC, u.id ASC;

-- name: RankClass :many
WITH solved AS (
    SELECT user_id,
           count(*) FILTER (WHERE platform <> 'LEETCODE') AS non_ll,
           count(*) FILTER (WHERE platform = 'LEETCODE') AS ll_solved
    FROM ojdata.solved_problems GROUP BY user_id
), ll_stats AS (
    SELECT user_id, max(total_ac) FILTER (WHERE platform = 'LEETCODE') AS ll_total
    FROM ojdata.platform_stats GROUP BY user_id
), week AS (
    SELECT user_id, count(DISTINCT (platform, problem_key)) AS cnt
    FROM ojdata.submissions
    WHERE verdict = 'AC' AND platform <> 'LEETCODE'
      AND submitted_at >= sqlc.arg(week_start)::timestamptz
      AND submitted_at < sqlc.arg(now_at)::timestamptz
    GROUP BY user_id
), last AS (
    SELECT user_id, max(submitted_at) AS m FROM ojdata.submissions GROUP BY user_id
)
SELECT u.id, u.username, u.name, u.role,
       COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0)) AS score,
       COALESCE(week.cnt, 0) AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
-- 班级成员集合按 org.classes.type 选择 memberships 的正确列（ADMIN→admin_class_id，
-- ELECTIVE→elective_class_id）：必须与 365 天序列/成员表同源，否则选修班会 0 成员
-- 而序列非空（08 §1 class_detail）。
JOIN org.classes class_scope ON class_scope.id = sqlc.arg(scope_id)::uuid
JOIN org.memberships mem ON mem.user_id = u.id
  AND ((class_scope.type = 'ELECTIVE' AND mem.elective_class_id = class_scope.id)
    OR (class_scope.type = 'ADMIN' AND mem.admin_class_id = class_scope.id))
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN solved ON solved.user_id = u.id
LEFT JOIN ll_stats ON ll_stats.user_id = u.id
LEFT JOIN week ON week.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
LEFT JOIN team.team_members tm ON tm.user_id = u.id
LEFT JOIN team.teams team ON team.id = tm.team_id AND team.status = 'ACTIVE'
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(week.cnt, 0)
              ELSE COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0))
         END DESC, u.id ASC;

-- name: RankTeam :many
WITH solved AS (
    SELECT user_id,
           count(*) FILTER (WHERE platform <> 'LEETCODE') AS non_ll,
           count(*) FILTER (WHERE platform = 'LEETCODE') AS ll_solved
    FROM ojdata.solved_problems GROUP BY user_id
), ll_stats AS (
    SELECT user_id, max(total_ac) FILTER (WHERE platform = 'LEETCODE') AS ll_total
    FROM ojdata.platform_stats GROUP BY user_id
), week AS (
    SELECT user_id, count(DISTINCT (platform, problem_key)) AS cnt
    FROM ojdata.submissions
    WHERE verdict = 'AC' AND platform <> 'LEETCODE'
      AND submitted_at >= sqlc.arg(week_start)::timestamptz
      AND submitted_at < sqlc.arg(now_at)::timestamptz
    GROUP BY user_id
), last AS (
    SELECT user_id, max(submitted_at) AS m FROM ojdata.submissions GROUP BY user_id
)
SELECT u.id, u.username, u.name, u.role,
       COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0)) AS score,
       COALESCE(week.cnt, 0) AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
JOIN team.team_members tm ON tm.user_id = u.id AND tm.team_id = sqlc.arg(scope_id)::uuid
LEFT JOIN team.teams team ON team.id = tm.team_id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN solved ON solved.user_id = u.id
LEFT JOIN ll_stats ON ll_stats.user_id = u.id
LEFT JOIN week ON week.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(week.cnt, 0)
              ELSE COALESCE(solved.non_ll, 0) + GREATEST(COALESCE(ll_stats.ll_total, 0), COALESCE(solved.ll_solved, 0))
         END DESC, u.id ASC;

-- name: ListActiveClassIDs :many
SELECT id FROM org.classes WHERE status = 'ACTIVE' ORDER BY id;

-- name: ListActiveTeamIDs :many
SELECT id FROM team.teams WHERE status = 'ACTIVE' ORDER BY id;

-- name: DeleteSnapshotsForScope :exec
DELETE FROM ojdata.ranking_snapshots
WHERE scope_type = sqlc.arg(scope_type)::text
  AND scope_id IS NOT DISTINCT FROM sqlc.narg(scope_id)::uuid
  AND period = sqlc.arg(period)::text;

-- name: InsertRankingSnapshot :exec
INSERT INTO ojdata.ranking_snapshots (id, scope_type, scope_id, period, generated_at, expires_at)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(scope_type)::text, sqlc.narg(scope_id)::uuid,
        sqlc.arg(period)::text, sqlc.arg(generated_at)::timestamptz, sqlc.arg(expires_at)::timestamptz);

-- name: InsertRankingEntry :exec
INSERT INTO ojdata.ranking_entries
    (snapshot_id, rank, user_id, score, week_score, last_submit_at, meta)
VALUES (sqlc.arg(snapshot_id)::uuid, sqlc.arg(rank)::int, sqlc.arg(user_id)::uuid,
        sqlc.arg(score)::bigint, sqlc.arg(week_score)::bigint,
        sqlc.narg(last_submit_at)::timestamptz, sqlc.narg(meta)::jsonb);

-- name: GetLatestSnapshot :one
SELECT id, scope_type, scope_id, period, generated_at, expires_at
FROM ojdata.ranking_snapshots
WHERE scope_type = sqlc.arg(scope_type)::text
  AND scope_id IS NOT DISTINCT FROM sqlc.narg(scope_id)::uuid
  AND period = sqlc.arg(period)::text
  AND expires_at > sqlc.arg(now_at)::timestamptz
ORDER BY generated_at DESC
LIMIT 1;

-- name: ListRankingEntries :many
SELECT snapshot_id, rank, user_id, score, week_score, last_submit_at, meta
FROM ojdata.ranking_entries
WHERE snapshot_id = sqlc.arg(snapshot_id)::uuid
  AND rank > sqlc.arg(after_rank)::int
ORDER BY rank ASC
LIMIT sqlc.arg(row_limit);

-- name: DeleteExpiredSnapshots :exec
DELETE FROM ojdata.ranking_snapshots WHERE expires_at <= sqlc.arg(now_at)::timestamptz;

-- ── 比赛列表 / 站内榜 ─────────────────────────────────────────────────
-- name: ListContests :many
SELECT c.id, c.platform, c.external_contest_id, c.name, c.url, c.start_at, c.end_at,
       c.total_count, p.rank, p.ac_count
FROM ojdata.contests c
LEFT JOIN ojdata.contest_participations p ON p.contest_id = c.id AND p.user_id = sqlc.arg(user_id)::uuid
WHERE (sqlc.narg(platform)::text IS NULL OR c.platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(phase)::text IS NULL
       OR (sqlc.narg(phase)::text = 'UPCOMING' AND c.start_at > sqlc.arg(now_at)::timestamptz)
       OR (sqlc.narg(phase)::text = 'RUNNING' AND c.start_at <= sqlc.arg(now_at)::timestamptz
           AND (c.end_at IS NULL OR c.end_at >= sqlc.arg(now_at)::timestamptz))
       OR (sqlc.narg(phase)::text = 'FINISHED' AND c.end_at IS NOT NULL AND c.end_at < sqlc.arg(now_at)::timestamptz))
  AND (sqlc.narg(cursor_start_at)::timestamptz IS NULL
       OR (c.start_at, c.id) < (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY c.start_at DESC, c.id DESC
LIMIT sqlc.arg(row_limit);

-- name: GetContest :one
SELECT id, platform, external_contest_id, name, url, start_at, end_at, total_count
FROM ojdata.contests WHERE id = sqlc.arg(id)::uuid;

-- name: ContestMatrixProblems :many
SELECT b.problem_key, COALESCE(max(b.problem_name), '')::text AS problem_name,
       count(DISTINCT b.user_id) FILTER (WHERE b.verdict = 'AC') AS ac_count
FROM ojdata.submissions b
WHERE b.platform = sqlc.arg(platform)::text
  AND b.contest_id = sqlc.arg(contest_id)::text
GROUP BY b.problem_key
ORDER BY b.problem_key;

-- name: ContestMatrixRows :many
SELECT b.user_id, max(u.username)::text AS username, max(u.name)::text AS name,
       count(DISTINCT b.problem_key) FILTER (WHERE b.verdict = 'AC') AS ac_count,
       COALESCE(max(cls.name), '')::text AS class_name
FROM ojdata.submissions b
JOIN iam.users u ON u.id = b.user_id
LEFT JOIN org.memberships mem ON mem.user_id = b.user_id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
WHERE b.platform = sqlc.arg(platform)::text
  AND b.contest_id = sqlc.arg(contest_id)::text
GROUP BY b.user_id
ORDER BY ac_count DESC, b.user_id ASC;

-- ── 赛历（只 upsert 不删）──────────────────────────────────────────────
-- name: UpsertCalendarEntry :exec
INSERT INTO ojdata.contest_calendar (
    id, platform, external_contest_id, title, url, start_at, duration_seconds, end_at,
    rule_type, kind, source, first_seen_at, last_seen_at
) VALUES (
    sqlc.arg(id)::uuid, sqlc.arg(platform)::text, sqlc.arg(external_contest_id)::text,
    sqlc.arg(title)::text, sqlc.arg(url)::text, sqlc.arg(start_at)::timestamptz,
    sqlc.arg(duration_seconds)::int, sqlc.arg(end_at)::timestamptz,
    sqlc.arg(rule_type)::text, sqlc.arg(kind)::text, sqlc.arg(source)::text,
    sqlc.arg(now_at)::timestamptz, sqlc.arg(now_at)::timestamptz
) ON CONFLICT (platform, external_contest_id) DO UPDATE SET
    title = EXCLUDED.title,
    url = EXCLUDED.url,
    start_at = EXCLUDED.start_at,
    duration_seconds = EXCLUDED.duration_seconds,
    end_at = EXCLUDED.end_at,
    rule_type = EXCLUDED.rule_type,
    kind = EXCLUDED.kind,
    source = EXCLUDED.source,
    last_seen_at = EXCLUDED.last_seen_at;

-- name: ListCalendar :many
SELECT id, platform, external_contest_id, title, url, start_at, duration_seconds, end_at,
       rule_type, kind, source, last_seen_at
FROM ojdata.contest_calendar
WHERE start_at >= sqlc.arg(from_at)::timestamptz
  AND start_at <= sqlc.arg(to_at)::timestamptz
  AND (sqlc.narg(platform)::text IS NULL OR platform = sqlc.narg(platform)::text)
  AND (sqlc.narg(phase)::text IS NULL
       OR (sqlc.narg(phase)::text = 'UPCOMING' AND start_at > sqlc.arg(now_at)::timestamptz)
       OR (sqlc.narg(phase)::text = 'RUNNING' AND start_at <= sqlc.arg(now_at)::timestamptz
           AND end_at >= sqlc.arg(now_at)::timestamptz)
       OR (sqlc.narg(phase)::text = 'FINISHED' AND end_at < sqlc.arg(now_at)::timestamptz))
  AND (sqlc.narg(cursor_start_at)::timestamptz IS NULL
       OR (start_at, platform, external_contest_id) >
          (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_platform)::text, sqlc.narg(cursor_external_id)::text))
ORDER BY start_at ASC, platform ASC, external_contest_id ASC
LIMIT sqlc.arg(row_limit);
