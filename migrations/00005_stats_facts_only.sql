-- 00005_stats_facts_only：删除派生表，统计只存事实、派生全用视图
--
-- 设计依据：《统计怎么算》（指标目录：只存事实、派生全用视图）/ 《数据长什么样》（ojdata 表）。
-- 口径：库里只存「抓到了什么」，不存「算出来是什么」。
--   · 事实表：ojdata.submissions（完整流水平台）+ 新增 ojdata.platform_snapshots
--     （无流水平台的官方快照，追加不覆盖；视图取 max）。
--   · 视图：v_platform_totals（三数）/ v_solved_problems（已解决题明细）。
--   · 删除 ojdata.platform_stats、ojdata.solved_problems、ojdata.platform_daily_stats：
--     同一个事实不再存两份，也就没有「对不上账」这个状态。力扣不参与窗口三数 /
--     热力图 / 最近提交 / 榜单 WEEK（《统计怎么算》 力扣缺席范围），日历日汇总已无读者。
--
-- 力扣汇总按需求搬迁：platform_stats 只有 LEETCODE 行需要保留（其它平台的汇总本可
-- 从 submissions 重算，派生表整表删除）；observed_at 用原 updated_at。
--
-- 迁移不写 Down 段；上线前备份 + 预演（ADR-021）。空库重建时在 00004 之后执行。

-- +goose Up
CREATE SCHEMA IF NOT EXISTS ojdata;

-- 1. 无流水平台的官方快照（追加型：降级 / 抖动 / 返回 0 都无害，视图取 max）
CREATE TABLE IF NOT EXISTS ojdata.platform_snapshots (
  user_id            uuid        NOT NULL,
  platform           text        NOT NULL CONSTRAINT ck_platform_snapshots_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  observed_at        timestamptz NOT NULL,
  total_ac           bigint      NOT NULL DEFAULT 0,
  ac_submits         bigint      NOT NULL DEFAULT 0,
  total_submits      bigint      NOT NULL DEFAULT 0,
  recent_logs_source text,
  PRIMARY KEY (user_id, platform, observed_at)
);

-- 2. 搬迁力扣汇总（只搬 LEETCODE 行；observed_at 用原 updated_at）
INSERT INTO ojdata.platform_snapshots (
    user_id, platform, observed_at, total_ac, ac_submits, total_submits, recent_logs_source
)
SELECT user_id, platform, COALESCE(updated_at, now()), total_ac, ac_submits, total_submits,
       recent_logs_source
FROM ojdata.platform_stats
WHERE platform = 'LEETCODE'
ON CONFLICT (user_id, platform, observed_at) DO NOTHING;

-- 3. 删除派生表（整表，可从事实重建）；力扣日历日汇总无读者，一并删除
DROP TABLE IF EXISTS ojdata.platform_stats;
DROP TABLE IF EXISTS ojdata.solved_problems;
DROP TABLE IF EXISTS ojdata.platform_daily_stats;

-- 4. 任务判定 / 成就 / 导出的点查索引（窗口与热力图沿用 idx_submissions_user_submitted）
CREATE INDEX IF NOT EXISTS idx_submissions_user_platform_ac
    ON ojdata.submissions (user_id, platform, problem_key) WHERE verdict = 'AC';

-- 5. 视图：唯一只读口径（《统计怎么算》 三数；力扣按  保序约束夹取，加法保序）
CREATE OR REPLACE VIEW ojdata.v_platform_totals AS
SELECT user_id, platform,
       count(DISTINCT problem_key) FILTER (WHERE verdict = 'AC') AS solved,
       count(*) FILTER (WHERE verdict = 'AC')                    AS ac_submits,
       count(*)                                                  AS submits
FROM ojdata.submissions
GROUP BY user_id, platform
UNION ALL
SELECT user_id, platform, s AS solved, greatest(a, s) AS ac_submits,
       greatest(t, greatest(a, s)) AS submits
FROM (
  SELECT user_id, platform,
         max(total_ac) AS s, max(ac_submits) AS a, max(total_submits) AS t
  FROM ojdata.platform_snapshots
  GROUP BY user_id, platform
) x;

CREATE OR REPLACE VIEW ojdata.v_solved_problems AS
SELECT user_id, platform, problem_key,
       min(submitted_at) AS first_ac_at,
       min(problem_name) AS problem_name
FROM ojdata.submissions
WHERE verdict = 'AC'
GROUP BY user_id, platform, problem_key;
