-- 比赛 / 参赛记录的写入路径（《数据长什么样》、《数据从哪里来》）：只 upsert 不删除。
--
-- 契约：
--   · contests 唯一键 (platform, external_contest_id)：冲突时更新展示字段，
--     created_at 保持首次写入值（ON CONFLICT 不触碰 created_at）；
--   · contest_participations 主键 (contest_id, user_id)：冲突时覆盖 rank/ac_count/total_count。
-- 两个 upsert 都由 OJD 用例放在同一个 platform/tx 事务里调用（《数据从哪里来》 的原子性要求）。

-- name: UpsertContest :one
INSERT INTO ojdata.contests (
    id, platform, external_contest_id, name, url, start_at, end_at, total_count,
    created_at, updated_at
) VALUES (
    sqlc.arg(id)::uuid, sqlc.arg(platform)::text, sqlc.arg(external_contest_id)::text,
    sqlc.arg(name)::text, sqlc.arg(url)::text, sqlc.arg(start_at)::timestamptz,
    sqlc.narg(end_at)::timestamptz, sqlc.arg(total_count)::int,
    sqlc.arg(now_at)::timestamptz, sqlc.arg(now_at)::timestamptz
) ON CONFLICT (platform, external_contest_id) DO UPDATE SET
    name = EXCLUDED.name,
    url = EXCLUDED.url,
    start_at = EXCLUDED.start_at,
    end_at = EXCLUDED.end_at,
    total_count = EXCLUDED.total_count,
    updated_at = EXCLUDED.updated_at
RETURNING id;

-- name: UpsertContestParticipation :exec
INSERT INTO ojdata.contest_participations (contest_id, user_id, rank, ac_count, total_count)
VALUES (
    sqlc.arg(contest_id)::uuid, sqlc.arg(user_id)::uuid, sqlc.arg(rank)::int,
    sqlc.arg(ac_count)::int, sqlc.arg(total_count)::int
) ON CONFLICT (contest_id, user_id) DO UPDATE SET
    rank = EXCLUDED.rank,
    ac_count = EXCLUDED.ac_count,
    total_count = EXCLUDED.total_count;

-- name: GetContestRefByID :one
SELECT id, platform, external_contest_id
FROM ojdata.contests
WHERE id = sqlc.arg(id)::uuid;

-- name: GetContestRefByExternal :one
SELECT id, platform, external_contest_id
FROM ojdata.contests
WHERE platform = sqlc.arg(platform)::text
  AND external_contest_id = sqlc.arg(external_contest_id)::text;
