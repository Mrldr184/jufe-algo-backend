-- 0002_leetcode_and_platform_stats：接入 LeetCode 平台约束、零假行双汇总表与客户端同步断点列
--
-- 设计要点：
--   1. 在不改动 0001_v2_schema.sql 的前提下，通过增量迁移放宽 5 张表的 platform CHECK 约束，
--      正式纳入 'LeetCode'（仅支持力扣中国站 leetcode.cn）。
--   2. 为避免往 submit_logs 写入数千条合成假行导致表/索引膨胀与漏过滤风险，新增两张极轻的
--      外部平台汇总表：user_platform_stats（每用户每平台 1 行生涯总数，含 ac_submits 与明细来源标记）
--      与 user_platform_daily_stats（每活跃日 1 行，约 365~700 行，覆盖约两年活跃天）。
--      submit_logs 仅保留真实近期提交明细（最近 30 条全状态，降级兜底 15 条 AC）。
--   3. 为 platforms 增加 client_sync_head_submit_id 列，供阶段 2 洛谷/QOJ 浏览器插件断点续传复用。
--   4. 线上回滚红线：本迁移为只增不删的向后兼容结构，异常回滚仅回退二进制程序，严禁在生产库执行 Down 段。

-- +goose Up

-- 1. 放宽 5 张核心业务表的 platform CHECK 约束，加入 'LeetCode'
--    按 pg_constraint.conkey + pg_attribute 精确锁定单列 platform 约束，再以 NOT VALID + VALIDATE CONSTRAINT 校验。
-- +goose StatementBegin
DO $$
DECLARE
  tbl TEXT;
  con_name TEXT;
  target_tables TEXT[] := ARRAY[
    'platforms',
    'spider_sync_statuses',
    'submit_logs',
    'user_solved_problems',
    'contests'
  ];
BEGIN
  FOREACH tbl IN ARRAY target_tables LOOP
    FOR con_name IN
      SELECT c.conname
        FROM pg_constraint c
        JOIN pg_attribute a
          ON a.attrelid = c.conrelid
         AND a.attnum = c.conkey[1]
         AND NOT a.attisdropped
       WHERE c.conrelid = to_regclass('public.' || tbl)
         AND c.contype = 'c'
         AND array_length(c.conkey, 1) = 1
         AND a.attname = 'platform'
    LOOP
      EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT %I', tbl, con_name);
    END LOOP;

    EXECUTE format(
      'ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (platform IN (''CodeForces'',''AtCoder'',''NowCoder'',''LuoGu'',''QOJ'',''LeetCode'')) NOT VALID',
      tbl,
      'ck_' || tbl || '_platform'
    );
    EXECUTE format(
      'ALTER TABLE public.%I VALIDATE CONSTRAINT %I',
      tbl,
      'ck_' || tbl || '_platform'
    );
  END LOOP;
END $$;
-- +goose StatementEnd

-- 2. platforms 增加阶段 2 客户端同步断点列（增量同步头指针）
ALTER TABLE platforms
  ADD COLUMN IF NOT EXISTS client_sync_head_submit_id VARCHAR(64) NOT NULL DEFAULT '';

-- 3. user_platform_stats（外部平台生涯汇总表：每用户每平台 1 行，避免向流水表塞假行）
CREATE TABLE IF NOT EXISTS user_platform_stats (
  user_id            BIGINT      NOT NULL,
  platform           VARCHAR(16) NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  total_submits      INT         NOT NULL DEFAULT 0 CHECK (total_submits >= 0),
  ac_submits         INT         NOT NULL DEFAULT 0 CHECK (ac_submits >= 0),
  total_ac           INT         NOT NULL DEFAULT 0 CHECK (total_ac >= 0),
  recent_logs_source VARCHAR(32) NOT NULL DEFAULT '',
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, platform)
);

-- 4. user_platform_daily_stats（外部平台每日提交汇总表：每活跃日 1 行，约 365~700 行，支撑热力图与周期提交统计）
CREATE TABLE IF NOT EXISTS user_platform_daily_stats (
  user_id    BIGINT      NOT NULL,
  platform   VARCHAR(16) NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  stat_date  DATE        NOT NULL,
  submit_cnt INT         NOT NULL DEFAULT 0 CHECK (submit_cnt >= 0),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, platform, stat_date)
);

-- 全站热力图 / 全站周期提交统计走覆盖索引，避免回表
CREATE INDEX IF NOT EXISTS idx_platform_daily_stats_date_plat
  ON user_platform_daily_stats (stat_date DESC, platform)
  INCLUDE (user_id, submit_cnt);

-- 迁移后置校验：确认新表、新列与已校验约束均已生效
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.user_platform_stats') IS NULL
     OR to_regclass('public.user_platform_daily_stats') IS NULL THEN
    RAISE EXCEPTION '0002 migration verification failed: platform stats tables are missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'platforms'
       AND column_name = 'client_sync_head_submit_id'
  ) THEN
    RAISE EXCEPTION '0002 migration verification failed: platforms.client_sync_head_submit_id is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'user_platform_stats'
       AND column_name = 'ac_submits'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'user_platform_stats'
       AND column_name = 'recent_logs_source'
  ) THEN
    RAISE EXCEPTION '0002 migration verification failed: user_platform_stats.ac_submits or recent_logs_source is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = to_regclass('public.platforms')
       AND conname = 'ck_platforms_platform'
       AND convalidated = TRUE
  ) THEN
    RAISE EXCEPTION '0002 migration verification failed: ck_platforms_platform is missing or not validated';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 注意：仅用于空库/测试库迁移对称性验证；生产回滚只回退二进制程序，严禁执行本 Down 段。
-- 原因：Down 会把 platform CHECK 收窄回 5 平台，若库中已存在 LeetCode 行，下方 VALIDATE CONSTRAINT 必然失败。
DROP TABLE IF EXISTS user_platform_daily_stats CASCADE;
DROP TABLE IF EXISTS user_platform_stats CASCADE;
ALTER TABLE platforms DROP COLUMN IF EXISTS client_sync_head_submit_id;

-- +goose StatementBegin
DO $$
DECLARE
  tbl TEXT;
  con_name TEXT;
  target_tables TEXT[] := ARRAY[
    'platforms',
    'spider_sync_statuses',
    'submit_logs',
    'user_solved_problems',
    'contests'
  ];
BEGIN
  FOREACH tbl IN ARRAY target_tables LOOP
    FOR con_name IN
      SELECT c.conname
        FROM pg_constraint c
        JOIN pg_attribute a
          ON a.attrelid = c.conrelid
         AND a.attnum = c.conkey[1]
         AND NOT a.attisdropped
       WHERE c.conrelid = to_regclass('public.' || tbl)
         AND c.contype = 'c'
         AND array_length(c.conkey, 1) = 1
         AND a.attname = 'platform'
    LOOP
      EXECUTE format('ALTER TABLE public.%I DROP CONSTRAINT %I', tbl, con_name);
    END LOOP;

    EXECUTE format(
      'ALTER TABLE public.%I ADD CONSTRAINT %I CHECK (platform IN (''CodeForces'',''AtCoder'',''NowCoder'',''LuoGu'',''QOJ'')) NOT VALID',
      tbl,
      'ck_' || tbl || '_platform'
    );
    EXECUTE format(
      'ALTER TABLE public.%I VALIDATE CONSTRAINT %I',
      tbl,
      'ck_' || tbl || '_platform'
    );
  END LOOP;
END $$;
-- +goose StatementEnd
