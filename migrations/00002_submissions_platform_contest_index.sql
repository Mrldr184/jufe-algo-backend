-- 00002_submissions_platform_contest_index：比赛反推与站内榜的 (platform, contest_id) 索引
--
-- 设计依据：08 §2.16「参赛记录来源」。contest backfill 作业与 GET
-- /api/contests/{id}/matrix 都按 (platform, contest_id) 过滤 ojdata.submissions；
-- 没有该索引时每轮反推都是全表聚合。
-- 只加索引，不改表结构；空库重建时在 00001 之后执行。

-- +goose Up
CREATE INDEX IF NOT EXISTS idx_submissions_platform_contest
    ON ojdata.submissions (platform, contest_id);
