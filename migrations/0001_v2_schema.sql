-- 0001_v2_schema：JUXFE Algo 单库 algo 的 v2 基线表结构（pressly/goose/v3）
--
-- 设计要点：
--   1. 本文件是全新「algo」库的唯一 Schema 真相源：第 1A 批把原 algo_user 与
--      algo_core_data 两库合并为单库，两套同名 operation_logs 合并为一张表并新增
--      service 列（'user' / 'core_data'），两个前端日志接口各自按 service 过滤。
--   2. 全部语句使用 CREATE ... IF NOT EXISTS（幂等），**不包含任何 DROP TABLE 重建语句**：
--      版本由 goose 的 goose_db_version 表记录，非受管/漂移库在 Go 侧
--      assertCleanOrManagedDB 前置拦截，迁移末尾再用 DO 块校验关键表与列真实存在。
--   3. 含分号的 PostgreSQL 匿名块（DO 美元符块）必须用 StatementBegin / StatementEnd
--      注解包裹，否则 goose 会按分号错误切分语句。

-- +goose Up

-- 1. groups（用户分组；id=0 为系统保留的「未分组」记录）
CREATE TABLE IF NOT EXISTS groups (
  id         BIGSERIAL    PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  name       VARCHAR(255),
  describe   TEXT         NOT NULL DEFAULT '',
  avatar     TEXT         NOT NULL DEFAULT '',
  owner_id   BIGINT       NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_groups_deleted_at ON groups (deleted_at);

-- 幂等保障 id=0 的「未分组」系统记录，防止新用户注册外键失败
INSERT INTO groups (id, name, describe, avatar, owner_id, created_at, updated_at)
VALUES (0, '未分组', '系统默认未分组', '', 0, NOW(), NOW())
ON CONFLICT (id) DO NOTHING;

-- 2. users（用户；软删除 + token_version 支持会话秒级吊销）
CREATE TABLE IF NOT EXISTS users (
  id            BIGSERIAL    PRIMARY KEY,
  created_at    TIMESTAMPTZ,
  updated_at    TIMESTAMPTZ,
  deleted_at    TIMESTAMPTZ,
  username      VARCHAR(128) NOT NULL,
  password      TEXT         NOT NULL,
  avatar        TEXT         NOT NULL DEFAULT '',
  name          VARCHAR(128) NOT NULL DEFAULT '',
  email         VARCHAR(255) NOT NULL DEFAULT '',
  group_id      BIGINT       NOT NULL DEFAULT 0 REFERENCES groups(id),
  role_id       INT          NOT NULL DEFAULT 0 CHECK (role_id IN (0, 1, 2)),
  email_enabled BOOLEAN      NOT NULL DEFAULT TRUE,
  token_version INT          NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS idx_users_deleted_at ON users (deleted_at);
CREATE INDEX IF NOT EXISTS idx_users_group_id ON users (group_id) WHERE deleted_at IS NULL;

-- 软删除安全的部分唯一索引（兼顾大小写防撞车）
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_username_active
  ON users (LOWER(username))
  WHERE deleted_at IS NULL;

-- 3. group_invites（入组邀请；7 天过期 + 待处理唯一）
CREATE TABLE IF NOT EXISTS group_invites (
  id         BIGSERIAL   PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  group_id   BIGINT      NOT NULL REFERENCES groups(id),
  inviter_id BIGINT      NOT NULL REFERENCES users(id),
  invitee_id BIGINT      NOT NULL REFERENCES users(id),
  status     VARCHAR(32) NOT NULL DEFAULT 'pending',
  expires_at TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '7 days')
);
CREATE INDEX IF NOT EXISTS idx_group_invites_deleted_at ON group_invites (deleted_at);
CREATE INDEX IF NOT EXISTS idx_group_invites_invitee_status ON group_invites (invitee_id, status) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_group_invites_pending
  ON group_invites (group_id, invitee_id)
  WHERE status = 'pending' AND deleted_at IS NULL;

-- 4. direct_message_threads & direct_messages（私信会话与消息）
CREATE TABLE IF NOT EXISTS direct_message_threads (
  id                   BIGSERIAL    PRIMARY KEY,
  created_at           TIMESTAMPTZ,
  updated_at           TIMESTAMPTZ,
  deleted_at           TIMESTAMPTZ,
  pair_key             VARCHAR(64)  NOT NULL,
  user_a_id            BIGINT       NOT NULL,
  user_b_id            BIGINT       NOT NULL,
  last_message_id      BIGINT       NOT NULL DEFAULT 0,
  last_message_preview VARCHAR(255) NOT NULL DEFAULT '',
  last_sender_id       BIGINT       NOT NULL DEFAULT 0,
  last_sent_at         TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  unread_a             BIGINT       NOT NULL DEFAULT 0,
  unread_b             BIGINT       NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_dm_threads_pair_key ON direct_message_threads (pair_key) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_dm_threads_user_a ON direct_message_threads (user_a_id, last_sent_at DESC);
CREATE INDEX IF NOT EXISTS idx_dm_threads_user_b ON direct_message_threads (user_b_id, last_sent_at DESC);

CREATE TABLE IF NOT EXISTS direct_messages (
  id          BIGSERIAL   PRIMARY KEY,
  created_at  TIMESTAMPTZ,
  updated_at  TIMESTAMPTZ,
  deleted_at  TIMESTAMPTZ,
  thread_id   BIGINT      NOT NULL,
  sender_id   BIGINT      NOT NULL,
  receiver_id BIGINT      NOT NULL,
  content     TEXT        NOT NULL,
  is_read     BOOLEAN     NOT NULL DEFAULT FALSE,
  read_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_dm_thread_id_desc ON direct_messages (thread_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_dm_receiver_unread ON direct_messages (receiver_id, is_read) WHERE is_read = FALSE;

-- 5. system_configs（键值配置）
CREATE TABLE IF NOT EXISTS system_configs (
  id         BIGSERIAL    PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  key        VARCHAR(128) NOT NULL,
  value      TEXT         NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_system_configs_key ON system_configs (key) WHERE deleted_at IS NULL;

-- 6. platforms（OJ 账号绑定：双唯一约束 + 绑定版本号 + 待补全量标记）
CREATE TABLE IF NOT EXISTS platforms (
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
-- 同一平台同一账号仅允许绑一人（大小写不敏感，防并发/大小写绕过盗绑）
CREATE UNIQUE INDEX IF NOT EXISTS uq_platforms_platform_username
  ON platforms (platform, LOWER(username));

-- 7. spider_sync_statuses（同步状态；外键级联到 platforms，改绑/解绑无孤儿状态）
CREATE TABLE IF NOT EXISTS spider_sync_statuses (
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

-- 8. spider_refresh_jobs（刷新任务：target_platform 为范围、current_platform 为进度）
CREATE TABLE IF NOT EXISTS spider_refresh_jobs (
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
CREATE INDEX IF NOT EXISTS idx_spider_jobs_user_updated ON spider_refresh_jobs (user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_spider_jobs_status_updated ON spider_refresh_jobs (status, updated_at DESC);
-- 同用户同目标范围同一时刻只能有 1 个活跃任务（防并发重复建单）
CREATE UNIQUE INDEX IF NOT EXISTS uq_spider_jobs_active
  ON spider_refresh_jobs (user_id, target_platform)
  WHERE status IN ('queued', 'running');

-- 9. submit_logs（提交事实表：归一化 verdict + raw_status + 非空 problem_key）
CREATE TABLE IF NOT EXISTS submit_logs (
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
-- 核心覆盖索引：单用户周期统计、热力图、最近提交分页、LastSubmitTime 均 Index-Only Scan
CREATE INDEX IF NOT EXISTS idx_submit_logs_user_time
  ON submit_logs (user_id, time DESC)
  INCLUDE (platform, verdict, problem_key);
-- 全站动态（userId = -1）、全站热力图（userId = 0）、全站近时段统计
CREATE INDEX IF NOT EXISTS idx_submit_logs_time
  ON submit_logs (time DESC);
-- 比赛逐题矩阵专用部分索引
CREATE INDEX IF NOT EXISTS idx_submit_logs_contest_matrix
  ON submit_logs (platform, contest, user_id, time ASC)
  WHERE contest <> '';

-- 10. user_solved_problems（精确去重过题物化表）
CREATE TABLE IF NOT EXISTS user_solved_problems (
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
CREATE INDEX IF NOT EXISTS idx_solved_user_plat_first_ac
  ON user_solved_problems (user_id, platform, first_ac_at DESC);
CREATE INDEX IF NOT EXISTS idx_solved_user_first_ac
  ON user_solved_problems (user_id, first_ac_at DESC);

-- 11. contests + contest_participations（比赛元数据与个人参赛记录拆表）
CREATE TABLE IF NOT EXISTS contests (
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
CREATE INDEX IF NOT EXISTS idx_contests_time_desc ON contests (time DESC NULLS LAST, id DESC);
CREATE INDEX IF NOT EXISTS idx_contests_plat_time_desc ON contests (platform, time DESC NULLS LAST, id DESC);

CREATE TABLE IF NOT EXISTS contest_participations (
  contest_ref_id BIGINT      NOT NULL REFERENCES contests(id) ON DELETE CASCADE,
  user_id        BIGINT      NOT NULL,
  rank           INT         NOT NULL DEFAULT 0,
  ac_count       INT         NOT NULL DEFAULT 0,
  total_count    INT         NOT NULL DEFAULT 0,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (contest_ref_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_contest_part_user ON contest_participations (user_id, contest_ref_id);

-- 12. bulletins（公告）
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

-- 13. feature_snapshots（achievement 等快照）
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

-- 14. operation_logs（合并后的唯一操作日志表；service 区分 user / core_data 两个模块）
CREATE TABLE IF NOT EXISTS operation_logs (
  id            BIGSERIAL   PRIMARY KEY,
  service       VARCHAR(32) NOT NULL DEFAULT '',
  operator_id   BIGINT      NOT NULL DEFAULT 0,
  operator_role INT         NOT NULL DEFAULT 0,
  action        VARCHAR(64) NOT NULL DEFAULT '',
  target_type   VARCHAR(64) NOT NULL DEFAULT '',
  target_id     BIGINT      NOT NULL DEFAULT 0,
  detail        TEXT        NOT NULL DEFAULT '',
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_oplogs_service_action_created ON operation_logs (service, action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_oplogs_service_created ON operation_logs (service, created_at DESC);

-- 迁移后置校验（一）：关键表必须真实存在。
-- CREATE TABLE IF NOT EXISTS 在「同名旧表结构不一致」时会静默跳过，故显式断言，
-- 避免非托管/漂移库上迁移「静默成功」。
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.users') IS NULL
     OR to_regclass('public.submit_logs') IS NULL
     OR to_regclass('public.platforms') IS NULL
     OR to_regclass('public.contests') IS NULL
     OR to_regclass('public.operation_logs') IS NULL THEN
    RAISE EXCEPTION 'v2 schema verification failed: required tables are missing';
  END IF;
END $$;
-- +goose StatementEnd

-- 迁移后置校验（二）：0B 曾依赖 ALTER TABLE 补齐的关键列必须真实存在。
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'token_version'
  ) THEN
    RAISE EXCEPTION 'v2 schema verification failed: users.token_version is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'group_invites' AND column_name = 'expires_at'
  ) THEN
    RAISE EXCEPTION 'v2 schema verification failed: group_invites.expires_at is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'operation_logs' AND column_name = 'service'
  ) THEN
    RAISE EXCEPTION 'v2 schema verification failed: operation_logs.service is missing';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 回滚口径：按创建的反序删除本迁移建立的全部表（索引随表一并删除）；
-- 旧版双库表结构不重建（业务数据为空，如需回退请回退旧版本二进制）。
DROP TABLE IF EXISTS operation_logs CASCADE;
DROP TABLE IF EXISTS feature_snapshots CASCADE;
DROP TABLE IF EXISTS bulletins CASCADE;
DROP TABLE IF EXISTS contest_participations CASCADE;
DROP TABLE IF EXISTS contests CASCADE;
DROP TABLE IF EXISTS user_solved_problems CASCADE;
DROP TABLE IF EXISTS submit_logs CASCADE;
DROP TABLE IF EXISTS spider_refresh_jobs CASCADE;
DROP TABLE IF EXISTS spider_sync_statuses CASCADE;
DROP TABLE IF EXISTS platforms CASCADE;
DROP TABLE IF EXISTS system_configs CASCADE;
DROP TABLE IF EXISTS direct_messages CASCADE;
DROP TABLE IF EXISTS direct_message_threads CASCADE;
DROP TABLE IF EXISTS group_invites CASCADE;
DROP TABLE IF EXISTS users CASCADE;
DROP TABLE IF EXISTS groups CASCADE;
