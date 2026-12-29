-- OJD 第二部分查询：排行榜快照、比赛/站内榜、赛历（《统计怎么算》）。

-- ── 排行榜：全量榜（排序在全量结果上做，分页只切 keyset）──────────────
-- name: RankGlobal :many
WITH totals AS (
    SELECT user_id, sum(solved)::bigint AS solved
    FROM ojdata.v_platform_totals GROUP BY user_id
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
       COALESCE(totals.solved, 0) AS score,
       COALESCE(week.cnt, 0) AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
LEFT JOIN totals ON totals.user_id = u.id
LEFT JOIN week ON week.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN team.team_members tm ON tm.user_id = u.id
LEFT JOIN team.teams team ON team.id = tm.team_id AND team.status = 'ACTIVE'
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(week.cnt, 0)
              ELSE COALESCE(totals.solved, 0)
         END DESC, u.id ASC;

-- name: RankClass :many
-- 班级榜：成员集合先下推（scope_users），只聚合本班成员的提交。旧版的
-- totals CTE 先对全库 v_platform_totals 聚合再按班级过滤，200k 提交时把
-- class-statistics p95 放大到 1.4s；本版的扫描量只与班级人数成正比。
--
-- 与视图逐值等价（《统计怎么算》）：
--   · 提交侧：v_platform_totals 的 solved 逐 (user, platform) =
--     count(DISTINCT problem_key) FILTER (WHERE verdict = 'AC')；按 user 求和后
--     等于 count(DISTINCT (platform, problem_key)) FILTER (WHERE verdict = 'AC')
--     （视图按平台分组，故这里按元组去重；只按 problem_key 去重在跨平台同 key 时会少算）。
--   · 快照侧：视图逐 (user, platform) 的 solved = max(total_ac)（greatest 只夹取
--     ac_submits / submits，solved 本身不夹取），按 user 求和即 sum(max(total_ac))。
--   · ingest 保证力扣只写快照、不写 submissions，故 solved = 提交侧 distinct 元组数
--     + 力扣 max(total_ac)，与视图求和结果逐值相等。
-- week_score / last_submit_at 维持原口径（submissions 直算）。
-- 索引：solved 走 idx_submissions_user_platform_ac（部分索引，只读 AC），
-- week 走 idx_submissions_user_submitted_ac（部分索引 + submitted_at 范围），
-- last 走 idx_submissions_user_submitted（(user_id, submitted_at DESC) 取 max）。
WITH scope_users AS (
    SELECT u.id AS user_id
    FROM iam.users u
    -- 班级成员集合按 org.classes.type 选择 memberships 的正确列（ADMIN→admin_class_id，
    -- ELECTIVE→elective_class_id）：必须与 365 天序列/成员表同源，否则选修班会 0 成员
    -- 而序列非空（《统计怎么算》 class_detail）。
    JOIN org.classes class_scope ON class_scope.id = sqlc.arg(scope_id)::uuid
    JOIN org.memberships mem ON mem.user_id = u.id
      AND ((class_scope.type = 'ELECTIVE' AND mem.elective_class_id = class_scope.id)
        OR (class_scope.type = 'ADMIN' AND mem.admin_class_id = class_scope.id))
    WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
), stats AS (
    SELECT s.user_id,
           (COALESCE(a.solved, 0) + COALESCE(snap.total_ac, 0))::bigint AS solved,
           COALESCE(w.week, 0)::bigint AS week
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS solved
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
    ) a ON true
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS week
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
          AND b.platform <> 'LEETCODE'
          AND b.submitted_at >= sqlc.arg(week_start)::timestamptz
          AND b.submitted_at < sqlc.arg(now_at)::timestamptz
    ) w ON true
    LEFT JOIN LATERAL (
        SELECT COALESCE(sum(x.total_ac), 0)::bigint AS total_ac
        FROM (
            SELECT max(ps.total_ac)::bigint AS total_ac
            FROM ojdata.platform_snapshots ps
            WHERE ps.user_id = s.user_id
            GROUP BY ps.platform
        ) x
    ) snap ON true
), last AS (
    SELECT s.user_id, l.m
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT max(b.submitted_at) AS m
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id
    ) l ON true
)
SELECT u.id, u.username, u.name, u.role,
       COALESCE(stats.solved, 0)::bigint AS score,
       COALESCE(stats.week, 0)::bigint AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
JOIN org.classes class_scope ON class_scope.id = sqlc.arg(scope_id)::uuid
JOIN org.memberships mem ON mem.user_id = u.id
  AND ((class_scope.type = 'ELECTIVE' AND mem.elective_class_id = class_scope.id)
    OR (class_scope.type = 'ADMIN' AND mem.admin_class_id = class_scope.id))
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN stats ON stats.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
LEFT JOIN team.team_members tm ON tm.user_id = u.id
LEFT JOIN team.teams team ON team.id = tm.team_id AND team.status = 'ACTIVE'
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(stats.week, 0)
              ELSE COALESCE(stats.solved, 0)
         END DESC, u.id ASC;

-- name: RankTeam :many
-- 战队榜：与 RankClass 相同的「成员集合下推」改写，只聚合本队成员（scope_users =
-- team_members 的本队成员），不再先聚合全库 v_platform_totals。
-- 等价推导与索引选择见 RankClass 注释：提交侧 solved = count(DISTINCT (platform,
-- problem_key)) FILTER (WHERE verdict='AC')，快照侧 = sum(max(total_ac))；力扣只写
-- 快照不写 submissions，故两者之和与视图 v_platform_totals 的求和逐值相等。
WITH scope_users AS (
    SELECT DISTINCT tm.user_id
    FROM team.team_members tm
    JOIN iam.users u ON u.id = tm.user_id
    WHERE tm.team_id = sqlc.arg(scope_id)::uuid
      AND u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
), stats AS (
    SELECT s.user_id,
           (COALESCE(a.solved, 0) + COALESCE(snap.total_ac, 0))::bigint AS solved,
           COALESCE(w.week, 0)::bigint AS week
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS solved
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
    ) a ON true
    LEFT JOIN LATERAL (
        SELECT count(DISTINCT (b.platform, b.problem_key)) AS week
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id AND b.verdict = 'AC'
          AND b.platform <> 'LEETCODE'
          AND b.submitted_at >= sqlc.arg(week_start)::timestamptz
          AND b.submitted_at < sqlc.arg(now_at)::timestamptz
    ) w ON true
    LEFT JOIN LATERAL (
        SELECT COALESCE(sum(x.total_ac), 0)::bigint AS total_ac
        FROM (
            SELECT max(ps.total_ac)::bigint AS total_ac
            FROM ojdata.platform_snapshots ps
            WHERE ps.user_id = s.user_id
            GROUP BY ps.platform
        ) x
    ) snap ON true
), last AS (
    SELECT s.user_id, l.m
    FROM scope_users s
    LEFT JOIN LATERAL (
        SELECT max(b.submitted_at) AS m
        FROM ojdata.submissions b
        WHERE b.user_id = s.user_id
    ) l ON true
)
SELECT u.id, u.username, u.name, u.role,
       COALESCE(stats.solved, 0)::bigint AS score,
       COALESCE(stats.week, 0)::bigint AS week_score,
       last.m AS last_submit_at,
       mem.admin_class_id AS class_id, cls.name AS class_name,
       tm.team_id AS team_id, team.name AS team_name
FROM iam.users u
JOIN team.team_members tm ON tm.user_id = u.id AND tm.team_id = sqlc.arg(scope_id)::uuid
LEFT JOIN team.teams team ON team.id = tm.team_id
LEFT JOIN org.memberships mem ON mem.user_id = u.id
LEFT JOIN org.classes cls ON cls.id = mem.admin_class_id
LEFT JOIN stats ON stats.user_id = u.id
LEFT JOIN last ON last.user_id = u.id
WHERE u.deleted_at IS NULL AND u.status = 'ACTIVE' AND u.role <> 'TEACHER' AND u.is_test = false
ORDER BY CASE WHEN sqlc.arg(period)::text = 'WEEK'
              THEN COALESCE(stats.week, 0)
              ELSE COALESCE(stats.solved, 0)
         END DESC, u.id ASC;

-- name: ListActiveClassIDs :many
SELECT id FROM org.classes WHERE status = 'ACTIVE' ORDER BY id;

-- name: ListActiveTeamIDs :many
SELECT id FROM team.teams WHERE status = 'ACTIVE' ORDER BY id;

-- name: DeleteExpiredSnapshotsForScope :exec
-- 只清过期快照：上一轮快照要活到 TTL 结束，否则游标翻页每 60s 就断一次（ADR-012
-- 「保留最近两个快照与 TTL，旧快照清理」）。
DELETE FROM ojdata.ranking_snapshots
WHERE scope_type = sqlc.arg(scope_type)::text
  AND scope_id IS NOT DISTINCT FROM sqlc.narg(scope_id)::uuid
  AND period = sqlc.arg(period)::text
  AND expires_at <= sqlc.arg(now_at)::timestamptz;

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

-- name: GetSnapshotByID :one
-- 游标指向的快照。刻意不过滤 expires_at：过期但还没被清理的快照仍要能翻完，
-- 清理由 DeleteExpiredSnapshots(ForScope) 负责。
SELECT id, scope_type, scope_id, period, generated_at, expires_at
FROM ojdata.ranking_snapshots
WHERE id = sqlc.arg(id)::uuid;

-- name: ListRankingEntries :many
SELECT snapshot_id, rank, user_id, score, week_score, last_submit_at, meta
FROM ojdata.ranking_entries
WHERE snapshot_id = sqlc.arg(snapshot_id)::uuid
  AND rank > sqlc.arg(after_rank)::int
ORDER BY rank ASC
LIMIT sqlc.arg(row_limit);

-- name: GetRankingEntry :one
-- 某个用户在同一快照里的行；主键 (snapshot_id, user_id) 点查，无行由调用方转 nil。
SELECT snapshot_id, rank, user_id, score, week_score, last_submit_at, meta
FROM ojdata.ranking_entries
WHERE snapshot_id = sqlc.arg(snapshot_id)::uuid AND user_id = sqlc.arg(user_id)::uuid;

-- name: CountRankingEntries :one
SELECT count(*) FROM ojdata.ranking_entries WHERE snapshot_id = sqlc.arg(snapshot_id)::uuid;

-- name: DeleteExpiredSnapshots :exec
DELETE FROM ojdata.ranking_snapshots WHERE expires_at <= sqlc.arg(now_at)::timestamptz;

-- ── 比赛列表 / 站内榜 ─────────────────────────────────────────────────
-- name: ListContests :many
-- 未结束桶（含 RUNNING/UPCOMING）在前、start_at ASC；已结束桶在后、start_at DESC。
-- finished 与 phase 过滤都由调用方传入的首访快照 now_at 判定（不是数据库 clock）。
WITH bucket AS (
    SELECT c.id, c.platform, c.external_contest_id, c.name, c.url, c.start_at, c.end_at,
           c.total_count, p.rank, p.ac_count,
           (c.end_at IS NOT NULL AND c.end_at < sqlc.arg(now_at)::timestamptz) AS finished
    FROM ojdata.contests c
    LEFT JOIN ojdata.contest_participations p ON p.contest_id = c.id AND p.user_id = sqlc.arg(user_id)::uuid
    WHERE (sqlc.narg(platform)::text IS NULL OR c.platform = sqlc.narg(platform)::text)
      AND (sqlc.narg(phase)::text IS NULL
           OR (sqlc.narg(phase)::text = 'UPCOMING' AND c.start_at > sqlc.arg(now_at)::timestamptz)
           OR (sqlc.narg(phase)::text = 'RUNNING' AND c.start_at <= sqlc.arg(now_at)::timestamptz
               AND (c.end_at IS NULL OR c.end_at >= sqlc.arg(now_at)::timestamptz))
           OR (sqlc.narg(phase)::text = 'FINISHED' AND c.end_at IS NOT NULL AND c.end_at < sqlc.arg(now_at)::timestamptz))
      AND (sqlc.narg(name_pattern)::text IS NULL
           OR c.name ILIKE sqlc.narg(name_pattern)::text ESCAPE '\')
      AND (sqlc.narg(from_at)::timestamptz IS NULL OR c.start_at >= sqlc.narg(from_at)::timestamptz)
      AND (sqlc.narg(to_at)::timestamptz IS NULL OR c.start_at <= sqlc.narg(to_at)::timestamptz)
      AND (NOT sqlc.arg(joined_only)::boolean OR p.contest_id IS NOT NULL)
)
SELECT b.id, b.platform, b.external_contest_id, b.name, b.url, b.start_at, b.end_at,
       b.total_count, b.rank, b.ac_count
FROM bucket b
WHERE sqlc.narg(cursor_finished)::boolean IS NULL
   OR b.finished > sqlc.narg(cursor_finished)::boolean
   OR (b.finished = sqlc.narg(cursor_finished)::boolean
       AND ((NOT b.finished
             AND (b.start_at, b.id) > (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
            OR (b.finished
                AND (b.start_at, b.id) < (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_id)::uuid))))
ORDER BY b.finished ASC,
         CASE WHEN NOT b.finished THEN b.start_at END ASC NULLS LAST,
         CASE WHEN NOT b.finished THEN b.id END ASC NULLS LAST,
         CASE WHEN b.finished THEN b.start_at END DESC NULLS LAST,
         CASE WHEN b.finished THEN b.id END DESC NULLS LAST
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

-- ContestMatrixRows 只读 ojdata：展示字段（username/name/class_name）由 IAM/ORG
-- Reader 批量补齐，避免请求路径直读 iam.users / org.memberships（ADR-019）。
-- name: ContestMatrixRows :many
SELECT b.user_id,
       count(DISTINCT b.problem_key) FILTER (WHERE b.verdict = 'AC') AS ac_count
FROM ojdata.submissions b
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
-- 未结束桶（含 RUNNING/UPCOMING）在前、三元组 ASC；已结束桶在后、三元组 DESC。
-- 桶、phase 过滤与排序键方向都钉在首访快照 now_at 上。
WITH bucket AS (
    SELECT id, platform, external_contest_id, title, url, start_at, duration_seconds, end_at,
           rule_type, kind, source, last_seen_at,
           (end_at < sqlc.arg(now_at)::timestamptz) AS finished
    FROM ojdata.contest_calendar
    WHERE start_at >= sqlc.arg(from_at)::timestamptz
      AND start_at <= sqlc.arg(to_at)::timestamptz
      AND (sqlc.narg(platform)::text IS NULL OR platform = sqlc.narg(platform)::text)
      AND (sqlc.narg(phase)::text IS NULL
           OR (sqlc.narg(phase)::text = 'UPCOMING' AND start_at > sqlc.arg(now_at)::timestamptz)
           OR (sqlc.narg(phase)::text = 'RUNNING' AND start_at <= sqlc.arg(now_at)::timestamptz
               AND end_at >= sqlc.arg(now_at)::timestamptz)
           OR (sqlc.narg(phase)::text = 'FINISHED' AND end_at < sqlc.arg(now_at)::timestamptz))
)
SELECT b.id, b.platform, b.external_contest_id, b.title, b.url, b.start_at, b.duration_seconds,
       b.end_at, b.rule_type, b.kind, b.source, b.last_seen_at
FROM bucket b
WHERE sqlc.narg(cursor_finished)::boolean IS NULL
   OR b.finished > sqlc.narg(cursor_finished)::boolean
   OR (b.finished = sqlc.narg(cursor_finished)::boolean
       AND ((NOT b.finished
             AND (b.start_at, b.platform, b.external_contest_id) >
                 (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_platform)::text, sqlc.narg(cursor_external_id)::text))
            OR (b.finished
                AND (b.start_at, b.platform, b.external_contest_id) <
                    (sqlc.narg(cursor_start_at)::timestamptz, sqlc.narg(cursor_platform)::text, sqlc.narg(cursor_external_id)::text))))
ORDER BY b.finished ASC,
         CASE WHEN NOT b.finished THEN b.start_at END ASC NULLS LAST,
         CASE WHEN NOT b.finished THEN b.platform END ASC NULLS LAST,
         CASE WHEN NOT b.finished THEN b.external_contest_id END ASC NULLS LAST,
         CASE WHEN b.finished THEN b.start_at END DESC NULLS LAST,
         CASE WHEN b.finished THEN b.platform END DESC NULLS LAST,
         CASE WHEN b.finished THEN b.external_contest_id END DESC NULLS LAST
LIMIT sqlc.arg(row_limit);
