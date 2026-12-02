-- 安全卫士：仅允许在业务表为空时执行干净重建
DO $$
DECLARE
  cnt BIGINT;
BEGIN
  IF to_regclass('public.submit_logs') IS NOT NULL THEN
    EXECUTE 'SELECT COUNT(*) FROM submit_logs' INTO cnt;
    IF cnt > 0 THEN
      RAISE EXCEPTION 'Refusing v2 clean rebuild: submit_logs is not empty (% rows)', cnt;
    END IF;
  END IF;
  IF to_regclass('public.platforms') IS NOT NULL THEN
    EXECUTE 'SELECT COUNT(*) FROM platforms' INTO cnt;
    IF cnt > 0 THEN
      RAISE EXCEPTION 'Refusing v2 clean rebuild: platforms is not empty (% rows)', cnt;
    END IF;
  END IF;
  IF to_regclass('public.contest_logs') IS NOT NULL THEN
    EXECUTE 'SELECT COUNT(*) FROM contest_logs' INTO cnt;
    IF cnt > 0 THEN
      RAISE EXCEPTION 'Refusing v2 clean rebuild: contest_logs is not empty (% rows)', cnt;
    END IF;
  END IF;
END $$;

DROP TABLE IF EXISTS spider_sync_statuses CASCADE;
DROP TABLE IF EXISTS spider_refresh_jobs CASCADE;
DROP TABLE IF EXISTS platforms CASCADE;
DROP TABLE IF EXISTS submit_logs CASCADE;
DROP TABLE IF EXISTS contest_logs CASCADE;
DROP TABLE IF EXISTS user_solved_problems CASCADE;
DROP TABLE IF EXISTS contest_participations CASCADE;
DROP TABLE IF EXISTS contests CASCADE;

-- 1. platforms（OJ 绑定）
CREATE TABLE platforms (
  id                BIGSERIAL    PRIMARY KEY,
  user_id           BIGINT       NOT NULL,
  platform          VARCHAR(16)  NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')),
  username          VARCHAR(128) NOT NULL,
  binding_version   INT          NOT NULL DEFAULT 1,
  pending_full_sync BOOLEAN      NOT NULL DEFAULT FALSE,
  created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_platforms_user_platform UNIQUE (user_id, platform)
);
CREATE UNIQUE INDEX uq_platforms_platform_username
  ON platforms (platform, LOWER(username));

-- 2. spider_sync_statuses（外键级联到 platforms）
CREATE TABLE spider_sync_statuses (
  id                  BIGSERIAL    PRIMARY KEY,
  user_id             BIGINT       NOT NULL,
  platform            VARCHAR(16)  NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')),
  username            VARCHAR(128) NOT NULL DEFAULT '',
  status              VARCHAR(32)  NOT NULL DEFAULT 'never',
  last_started_at     TIMESTAMPTZ,
  last_finished_at    TIMESTAMPTZ,
  last_success_at     TIMESTAMPTZ,
  last_error          TEXT         NOT NULL DEFAULT '',
  last_fetched_count  BIGINT       NOT NULL DEFAULT 0,
  last_skipped_count  BIGINT       NOT NULL DEFAULT 0,
  consecutive_failure BIGINT       NOT NULL DEFAULT 0,
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_spider_sync_user_platform UNIQUE (user_id, platform),
  CONSTRAINT fk_spider_sync_platform FOREIGN KEY (user_id, platform)
    REFERENCES platforms (user_id, platform) ON DELETE CASCADE
);

-- 3. spider_refresh_jobs（拆分 target_platform 与 current_platform + 活跃部分唯一索引）
CREATE TABLE spider_refresh_jobs (
  id                 BIGSERIAL    PRIMARY KEY,
  user_id            BIGINT       NOT NULL,
  requester_id       BIGINT       NOT NULL DEFAULT 0,
  source             VARCHAR(32)  NOT NULL DEFAULT '',
  status             VARCHAR(32)  NOT NULL CHECK (status IN ('queued','running','success','failed')),
  need_all           BOOLEAN      NOT NULL DEFAULT FALSE,
  allow_shrink       BOOLEAN      NOT NULL DEFAULT FALSE,
  target_platform    VARCHAR(16)  NOT NULL DEFAULT '',
  current_platform   VARCHAR(16)  NOT NULL DEFAULT '',
  total_platforms    INT          NOT NULL DEFAULT 0,
  finished_platforms INT          NOT NULL DEFAULT 0,
  error              TEXT         NOT NULL DEFAULT '',
  started_at         TIMESTAMPTZ,
  finished_at        TIMESTAMPTZ,
  created_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_spider_jobs_user_updated ON spider_refresh_jobs (user_id, updated_at DESC);
CREATE INDEX idx_spider_jobs_status_updated ON spider_refresh_jobs (status, updated_at DESC);
CREATE UNIQUE INDEX uq_spider_jobs_active
  ON spider_refresh_jobs (user_id, target_platform)
  WHERE status IN ('queued', 'running');

-- 4. submit_logs（归一化 verdict + raw_status + problem_key + 精准覆盖索引）
CREATE TABLE submit_logs (
  id          BIGSERIAL    PRIMARY KEY,
  user_id     BIGINT       NOT NULL,
  platform    VARCHAR(16)  NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')),
  submit_id   VARCHAR(64)  NOT NULL,
  contest     VARCHAR(128) NOT NULL DEFAULT '',
  problem     TEXT         NOT NULL DEFAULT '',
  problem_key VARCHAR(255) NOT NULL,
  lang        VARCHAR(64)  NOT NULL DEFAULT '',
  verdict     VARCHAR(16)  NOT NULL CHECK (verdict IN ('AC','WA','TLE','MLE','RE','CE','OLE','PE','UNKNOWN')),
  raw_status  VARCHAR(128) NOT NULL DEFAULT '',
  time        TIMESTAMPTZ  NOT NULL,
  CONSTRAINT uq_submit_logs_user_platform_submit UNIQUE (user_id, platform, submit_id)
);
CREATE INDEX idx_submit_logs_user_time
  ON submit_logs (user_id, time DESC)
  INCLUDE (platform, verdict, problem_key);
CREATE INDEX idx_submit_logs_time
  ON submit_logs (time DESC);
CREATE INDEX idx_submit_logs_contest_matrix
  ON submit_logs (platform, contest, user_id, time ASC)
  WHERE contest <> '';

-- 5. user_solved_problems（精确去重过题物化表）
CREATE TABLE user_solved_problems (
  user_id       BIGINT       NOT NULL,
  platform      VARCHAR(16)  NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')),
  problem_key   VARCHAR(255) NOT NULL,
  problem_name  TEXT         NOT NULL DEFAULT '',
  first_ac_at   TIMESTAMPTZ  NOT NULL,
  last_ac_at    TIMESTAMPTZ  NOT NULL,
  ac_submits    INT          NOT NULL DEFAULT 1,
  total_submits INT          NOT NULL DEFAULT 1,
  PRIMARY KEY (user_id, platform, problem_key)
);
CREATE INDEX idx_solved_user_plat_first_ac
  ON user_solved_problems (user_id, platform, first_ac_at DESC);
CREATE INDEX idx_solved_user_first_ac
  ON user_solved_problems (user_id, first_ac_at DESC);

-- 6. contests + contest_participations（拆分原 contest_logs）
CREATE TABLE contests (
  id           BIGSERIAL    PRIMARY KEY,
  platform     VARCHAR(16)  NOT NULL CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')),
  contest_id   VARCHAR(128) NOT NULL,
  contest_name TEXT         NOT NULL DEFAULT '',
  contest_url  TEXT         NOT NULL DEFAULT '',
  total_count  INT          NOT NULL DEFAULT 0,
  time         TIMESTAMPTZ,
  end_time     TIMESTAMPTZ,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_contests_platform_contest_id UNIQUE (platform, contest_id)
);
CREATE INDEX idx_contests_time_desc ON contests (time DESC NULLS LAST, id DESC);
CREATE INDEX idx_contests_plat_time_desc ON contests (platform, time DESC NULLS LAST, id DESC);

CREATE TABLE contest_participations (
  contest_ref_id BIGINT      NOT NULL REFERENCES contests(id) ON DELETE CASCADE,
  user_id        BIGINT      NOT NULL,
  rank           INT         NOT NULL DEFAULT 0,
  ac_count       INT         NOT NULL DEFAULT 0,
  total_count    INT         NOT NULL DEFAULT 0,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (contest_ref_id, user_id)
);
CREATE INDEX idx_contest_part_user ON contest_participations (user_id, contest_ref_id);

-- 7. bulletins / feature_snapshots / operation_logs（保留并补索引）
CREATE TABLE IF NOT EXISTS bulletins (
  id          BIGSERIAL    PRIMARY KEY,
  title       TEXT         NOT NULL,
  content     TEXT         NOT NULL,
  author_id   BIGINT       NOT NULL,
  author_name VARCHAR(128) NOT NULL,
  is_pinned   BOOLEAN      NOT NULL DEFAULT FALSE,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_bulletins_pin_created ON bulletins (is_pinned DESC, created_at DESC);

CREATE TABLE IF NOT EXISTS feature_snapshots (
  id           BIGSERIAL    PRIMARY KEY,
  user_id      BIGINT       NOT NULL,
  kind         VARCHAR(64)  NOT NULL,
  source_hash  VARCHAR(128) NOT NULL DEFAULT '',
  payload      JSONB        NOT NULL DEFAULT '{}'::jsonb,
  generated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_feature_snapshot_user_kind UNIQUE (user_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_feature_snapshots_kind_gen ON feature_snapshots (kind, generated_at DESC);

CREATE TABLE IF NOT EXISTS operation_logs (
  id            BIGSERIAL   PRIMARY KEY,
  operator_id   BIGINT      NOT NULL DEFAULT 0,
  operator_role INT         NOT NULL DEFAULT 0,
  action        VARCHAR(64) NOT NULL DEFAULT '',
  target_type   VARCHAR(64) NOT NULL DEFAULT '',
  target_id     BIGINT      NOT NULL DEFAULT 0,
  detail        TEXT        NOT NULL DEFAULT '',
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_core_oplogs_action_created ON operation_logs (action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_core_oplogs_created ON operation_logs (created_at DESC);
