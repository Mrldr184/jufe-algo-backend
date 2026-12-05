-- 0001_v1_baseline：JUFE Algo 数据库 v1 基线（pressly/goose/v3）
--
-- 设计依据（按优先级）：
--   1. docs/调研-2026-12-05/15-全库数据设计-v1.md（schema 唯一真相源）
--   2. docs/调研-2026-12-05/18-v1基线落地决策记录.md（D1~D14 裁决 + §4 逐表 DDL 施工单）
--   3. docs/调研-2026-12-05/10-后端改造spec.md §2.2（contest_calendar 完整 DDL）
--
-- 本文件是 A 阶段「空库基线重建」的唯一迁移：把旧 0001_v2_schema.sql ~ 0011_ranking_indexes.sql
-- 合并为一条 goose 版本 1，一次建出目标 36 张业务表 + 全部显式命名的约束/索引 + 两个学号生成列
-- + 迁移后置校验 DO 块。旧增量文件已全部删除，goose 库只会记录 version=1 这一条基线。
--
-- 落地约定（对应 18 号 D1~D14）：
--   1. 只用 plain CREATE TABLE（不带 IF NOT EXISTS）：空库基线语义下，非空库执行应当报错而不是
--      静默跳过；Down 段用 DROP TABLE IF EXISTS ... CASCADE 反序清理（D7）。
--   2. 所有 CHECK / FOREIGN KEY / UNIQUE / 索引显式命名：CHECK 用 ck_<table>_<语义>，UNIQUE 用
--      uq_...，索引用 idx_... / uq_...；仅主键保留 PostgreSQL 默认名（D6 + Lead 2026-12-05 裁决）。
--   3. 建表顺序满足域内 FK 依赖；Down 严格按建表反序。域内建 FK，跨域只做逻辑引用。
--   4. DO 匿名块必须被 goose 的 StatementBegin / StatementEnd 注解包裹，且 StatementEnd
--      的下一行必须是普通行；全文件不得使用「禁用事务」的 goose 注解（走 goose 默认事务）。
--   5. 不再保留 groups / group_invites / roster_memberships / domain_events / consumer_inbox /
--      roles 等已下线模型（15 §1）。
--
-- 学号口径（D4/E1）：单列 student_id VARCHAR(10) + 生成列 student_id_7 CHAR(7)
--   = substr(student_id,3,3) || substr(student_id,7,4)；正则 ^220[0-9]{2}0[0-9]{4}$。
--   样例：2202506853 -> 0256853（7 位只作为应用层输入归一，不再落库双列）。
--
-- 平台枚举：除 task_items.ck_task_items_problem_platform 故意保持 5 平台白名单（LeetCode 只能做
--   count/manual 任务，见 0009/AGENTS.md 二期 B3）外，其余 platform 列一律 6 平台枚举。
--
-- 无学期 / 无历史 / 无班主任（15 决策 4/5/6）：classes 无 term/grade/head_teacher_id；
--   roster_batches 无 term/removed_rows；当前班级 = 该学生最近一条 committed 的 roster_entries。

-- +goose Up

-- ============================================================================
-- A/B 组织与身份（classes 先建：users.class_id / users.elective_class_id 外键依赖）
-- ============================================================================

-- 01. classes（行政班 / 选班班；无学期、无年级、无班主任，保留学院/专业）
CREATE TABLE classes (
  id         BIGSERIAL    PRIMARY KEY,
  type       VARCHAR(16)  NOT NULL CONSTRAINT ck_classes_type CHECK (type IN ('admin','elective')),
  name       VARCHAR(128) NOT NULL,
  college    VARCHAR(128) NOT NULL DEFAULT '',
  major      VARCHAR(128) NOT NULL DEFAULT '',
  status     VARCHAR(16)  NOT NULL DEFAULT 'active'
             CONSTRAINT ck_classes_status CHECK (status IN ('active','archived')),
  created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
-- 活跃班级内同名（大小写不敏感）唯一；已归档班级不参与重名校验。
CREATE UNIQUE INDEX uq_classes_type_name_active ON classes (type, LOWER(name)) WHERE status = 'active';
CREATE INDEX idx_classes_type_status ON classes (type, status);

-- 02. users（单学号列 + 生成列；role 0 学生 / 1 助教 / 2 管理员 / 3 教师；仅 users 软删）
CREATE TABLE users (
  id                BIGSERIAL    PRIMARY KEY,
  created_at        TIMESTAMPTZ,
  updated_at        TIMESTAMPTZ,
  deleted_at        TIMESTAMPTZ,
  username          VARCHAR(64)  NOT NULL,
  password          VARCHAR(255) NOT NULL,
  avatar            TEXT         NOT NULL DEFAULT '',
  name              VARCHAR(64)  NOT NULL DEFAULT '',
  email             VARCHAR(255) NOT NULL DEFAULT '',
  role_id           SMALLINT     NOT NULL DEFAULT 0
                    CONSTRAINT ck_users_role_id CHECK (role_id IN (0,1,2,3)),
  email_enabled     BOOLEAN      NOT NULL DEFAULT TRUE,
  token_version     INT          NOT NULL DEFAULT 1,
  status            VARCHAR(16)  NOT NULL DEFAULT 'active'
                    CONSTRAINT ck_users_status CHECK (status IN ('active','left','graduated','disabled')),
  student_id        VARCHAR(10)
                    CONSTRAINT ck_users_student_id_format CHECK (student_id ~ '^220[0-9]{2}0[0-9]{4}$'),
  student_id_7      CHAR(7)      GENERATED ALWAYS AS (substr(student_id, 3, 3) || substr(student_id, 7, 4)) STORED,
  class_id          BIGINT       CONSTRAINT fk_users_class
                    REFERENCES classes(id) ON DELETE SET NULL,
  elective_class_id BIGINT       CONSTRAINT fk_users_elective_class
                    REFERENCES classes(id) ON DELETE SET NULL,
  is_test           BOOLEAN      NOT NULL DEFAULT FALSE
);
-- 软删除安全的部分唯一索引（用户名大小写不敏感；邮箱只在非空且未删时唯一）。
CREATE UNIQUE INDEX uq_users_username_active ON users (LOWER(username)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX uq_users_email_active ON users (email) WHERE email <> '' AND deleted_at IS NULL;
-- 学号唯一：NULL（教师/管理员）不参与，多行 NULL 允许。
CREATE UNIQUE INDEX uq_users_student_id ON users (student_id) WHERE student_id IS NOT NULL;
CREATE INDEX idx_users_class_id ON users (class_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_users_elective_class_id ON users (elective_class_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_users_status ON users (status) WHERE deleted_at IS NULL;
CREATE INDEX idx_users_deleted_at ON users (deleted_at);
-- 排行榜参与者部分覆盖索引（合并旧 0011）：未删除 + 非教师 + 非测试号 + active。
CREATE INDEX idx_users_ranking_eligible ON users (id)
  INCLUDE (username, name, avatar, role_id, status, is_test, class_id, elective_class_id)
  WHERE deleted_at IS NULL AND role_id <> 3 AND is_test = FALSE AND status = 'active';

-- 03. plugin_authorizations（浏览器插件授权：只存 token 哈希，可过期/撤销）
CREATE TABLE plugin_authorizations (
  id             BIGSERIAL    PRIMARY KEY,
  user_id        BIGINT       NOT NULL,
  provider       VARCHAR(16)  NOT NULL,
  platform       VARCHAR(16)  NOT NULL,
  oj_uid         VARCHAR(64)  NOT NULL DEFAULT '',
  client_kind    VARCHAR(32)  NOT NULL DEFAULT '',
  client_version VARCHAR(32)  NOT NULL DEFAULT '',
  token_hash     VARCHAR(80)  NOT NULL,
  risk_version   VARCHAR(32)  NOT NULL DEFAULT '',
  scope          VARCHAR(64)  NOT NULL DEFAULT '',
  accepted_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  expires_at     TIMESTAMPTZ  NOT NULL,
  last_used_at   TIMESTAMPTZ,
  revoked_at     TIMESTAMPTZ,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_plugin_authorizations_token_hash UNIQUE (token_hash)
);
CREATE INDEX idx_plugin_auth_user_provider ON plugin_authorizations (user_id, provider);
CREATE INDEX idx_plugin_auth_expires_at ON plugin_authorizations (expires_at);
CREATE INDEX idx_plugin_auth_revoked_at ON plugin_authorizations (revoked_at);

-- 04. operation_logs（唯一审计表；detail 为 JSONB，operator_role 0..3）
CREATE TABLE operation_logs (
  id            BIGSERIAL   PRIMARY KEY,
  service       VARCHAR(32) NOT NULL DEFAULT '',
  action        VARCHAR(64) NOT NULL DEFAULT '',
  operator_id   BIGINT      NOT NULL DEFAULT 0,
  operator_role SMALLINT    NOT NULL DEFAULT 0
                CONSTRAINT ck_operation_logs_operator_role CHECK (operator_role IN (0,1,2,3)),
  target_type   VARCHAR(64) NOT NULL DEFAULT '',
  target_id     BIGINT      NOT NULL DEFAULT 0,
  detail        JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_oplogs_service_action_created ON operation_logs (service, action, created_at DESC);
CREATE INDEX idx_oplogs_operator_created ON operation_logs (operator_id, created_at DESC);

-- 05. system_configs（键值配置；key 即主键，无 id / created_at / deleted_at；无 org.current_term）
CREATE TABLE system_configs (
  key        VARCHAR(128) PRIMARY KEY,
  value      TEXT         NOT NULL DEFAULT '',
  updated_by BIGINT       NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- B 组织名单（批次 + 行快照；无学期、无「移除」概念）
-- ============================================================================

-- 06. roster_batches（名单导入批次；previewed 仅暂存，committed 才生效）
CREATE TABLE roster_batches (
  id               BIGSERIAL    PRIMARY KEY,
  kind             VARCHAR(16)  NOT NULL
                   CONSTRAINT ck_roster_batches_kind CHECK (kind IN ('admin','elective')),
  file_name        VARCHAR(255) NOT NULL DEFAULT '',
  file_size_bytes  BIGINT       NOT NULL DEFAULT 0
                   CONSTRAINT ck_roster_batches_file_size_bytes CHECK (file_size_bytes >= 0),
  file_sha256      CHAR(64)     NOT NULL DEFAULT '',
  template_version VARCHAR(16)  NOT NULL DEFAULT 'v1',
  parser_version   VARCHAR(32)  NOT NULL DEFAULT '',
  uploaded_by      BIGINT       NOT NULL DEFAULT 0,
  total_rows       INT          NOT NULL DEFAULT 0
                   CONSTRAINT ck_roster_batches_total_rows CHECK (total_rows >= 0),
  added_rows       INT          NOT NULL DEFAULT 0
                   CONSTRAINT ck_roster_batches_added_rows CHECK (added_rows >= 0),
  updated_rows     INT          NOT NULL DEFAULT 0
                   CONSTRAINT ck_roster_batches_updated_rows CHECK (updated_rows >= 0),
  status           VARCHAR(16)  NOT NULL DEFAULT 'previewed'
                   CONSTRAINT ck_roster_batches_status CHECK (status IN ('previewed','committed','aborted','failed')),
  diff_json        JSONB,
  error_code       VARCHAR(64)  NOT NULL DEFAULT '',
  error_message    TEXT         NOT NULL DEFAULT '',
  created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  committed_at     TIMESTAMPTZ,
  aborted_at       TIMESTAMPTZ
);
-- 同一 kind 同一文件内容只允许一个活跃批次（previewed/committed），防止重复导入。
CREATE UNIQUE INDEX uq_roster_batches_kind_sha ON roster_batches (kind, file_sha256)
  WHERE file_sha256 <> '' AND status IN ('previewed','committed');
CREATE INDEX idx_roster_batches_kind_status ON roster_batches (kind, status, id DESC);
-- 后台批次列表 / 最近提交批次查询（不是「当前名单」概念）。
CREATE INDEX idx_roster_batches_kind_committed ON roster_batches (kind, committed_at DESC)
  WHERE status = 'committed';

-- 07. roster_entries（批次行快照；单学号 10 位 + 生成列 student_id_7）
CREATE TABLE roster_entries (
  id           BIGSERIAL    PRIMARY KEY,
  kind         VARCHAR(16)  NOT NULL
               CONSTRAINT ck_roster_entries_kind CHECK (kind IN ('admin','elective')),
  batch_id     BIGINT       NOT NULL
               CONSTRAINT fk_roster_entries_batch REFERENCES roster_batches(id) ON DELETE CASCADE,
  row_no       INT          NOT NULL DEFAULT 0,
  student_id   VARCHAR(10)  NOT NULL
               CONSTRAINT ck_roster_entries_student_id_format CHECK (student_id ~ '^220[0-9]{2}0[0-9]{4}$'),
  student_id_7 CHAR(7)      GENERATED ALWAYS AS (substr(student_id, 3, 3) || substr(student_id, 7, 4)) STORED,
  name         VARCHAR(128) NOT NULL,
  college      VARCHAR(128) NOT NULL DEFAULT '',
  major        VARCHAR(128) NOT NULL DEFAULT '',
  class_name   VARCHAR(128) NOT NULL DEFAULT '',
  user_id      BIGINT       NOT NULL DEFAULT 0,
  claim_status VARCHAR(16)  NOT NULL DEFAULT 'pending'
               CONSTRAINT ck_roster_entries_claim_status CHECK (claim_status IN ('pending','claimed','left','absent')),
  source_row   JSONB,
  errors       JSONB        NOT NULL DEFAULT '[]'::jsonb,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  committed_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_roster_entries_batch_row ON roster_entries (batch_id, row_no);
CREATE UNIQUE INDEX uq_roster_entries_batch_student ON roster_entries (batch_id, student_id);
-- 查「该学生最近一条 committed 记录」（认领注册 / 逐人对比基准）。
CREATE INDEX idx_roster_entries_kind_student ON roster_entries (kind, student_id, committed_at DESC)
  WHERE committed_at IS NOT NULL;
CREATE INDEX idx_roster_entries_student_id ON roster_entries (student_id);
CREATE INDEX idx_roster_entries_user ON roster_entries (user_id) WHERE user_id <> 0;

-- ============================================================================
-- C OJ 绑定与同步控制（platforms 只存绑定；同步状态与任务状态机独立）
-- ============================================================================

-- 08. platforms（OJ 绑定：只存账号绑定，不存同步进度/断点）
CREATE TABLE platforms (
  id              BIGSERIAL    PRIMARY KEY,
  user_id         BIGINT       NOT NULL,
  platform        VARCHAR(16)  NOT NULL
                  CONSTRAINT ck_platforms_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  username        VARCHAR(128) NOT NULL,
  binding_version INT          NOT NULL DEFAULT 1,
  bound_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_platforms_user_platform UNIQUE (user_id, platform)
);
-- 同一平台同一账号仅允许绑一人（大小写不敏感，防并发/大小写绕过盗绑）。
CREATE UNIQUE INDEX uq_platforms_platform_username ON platforms (platform, LOWER(username));

-- 09. spider_sync_statuses（同步状态机：PK(user_id,platform)，与绑定解耦）
CREATE TABLE spider_sync_statuses (
  user_id             BIGINT      NOT NULL,
  platform            VARCHAR(16) NOT NULL
                      CONSTRAINT ck_spider_sync_statuses_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  mode                VARCHAR(16) NOT NULL DEFAULT 'server'
                      CONSTRAINT ck_spider_sync_statuses_mode CHECK (mode IN ('server','plugin')),
  status              VARCHAR(16) NOT NULL DEFAULT 'idle'
                      CONSTRAINT ck_spider_sync_statuses_status CHECK (status IN ('idle','queued','running','success','failed')),
  last_started_at     TIMESTAMPTZ,
  last_finished_at    TIMESTAMPTZ,
  last_success_at     TIMESTAMPTZ,
  last_error          TEXT        NOT NULL DEFAULT '',
  last_fetched_count  BIGINT      NOT NULL DEFAULT 0,
  consecutive_failure BIGINT      NOT NULL DEFAULT 0,
  head_submit_id      VARCHAR(64) NOT NULL DEFAULT '',
  pending_full_sync   BOOLEAN     NOT NULL DEFAULT FALSE,
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, platform),
  CONSTRAINT fk_spider_sync_platform FOREIGN KEY (user_id, platform)
    REFERENCES platforms (user_id, platform) ON DELETE CASCADE
);

-- 10. spider_refresh_jobs（单一任务状态机；platform='' 表示全部平台）
CREATE TABLE spider_refresh_jobs (
  id           BIGSERIAL    PRIMARY KEY,
  user_id      BIGINT       NOT NULL,
  platform     VARCHAR(16)  NOT NULL DEFAULT ''
               CONSTRAINT ck_spider_refresh_jobs_platform CHECK (platform = '' OR platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  kind         VARCHAR(16)  NOT NULL DEFAULT 'manual'
               CONSTRAINT ck_spider_refresh_jobs_kind CHECK (kind IN ('cron','manual','bind','plugin','rebuild')),
  source       VARCHAR(32)  NOT NULL DEFAULT '',
  requested_by BIGINT       NOT NULL DEFAULT 0,
  status       VARCHAR(16)  NOT NULL
               CONSTRAINT ck_spider_refresh_jobs_status CHECK (status IN ('queued','running','success','failed','expired')),
  attempts     INT          NOT NULL DEFAULT 0,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  started_at   TIMESTAMPTZ,
  finished_at  TIMESTAMPTZ,
  error_code   VARCHAR(64)  NOT NULL DEFAULT '',
  error_message TEXT        NOT NULL DEFAULT ''
);
-- 同用户同平台同 kind 同一时刻只允许 1 个活跃任务（防并发重复建单）。
CREATE UNIQUE INDEX uq_spider_jobs_active ON spider_refresh_jobs (user_id, platform, kind)
  WHERE status IN ('queued','running');
CREATE INDEX idx_spider_jobs_status_created ON spider_refresh_jobs (status, created_at);

-- 11. client_sync_audits（插件同步会话审计：一行一会话，含保留期）
CREATE TABLE client_sync_audits (
  session_id        VARCHAR(64) PRIMARY KEY,
  authorization_id  BIGINT      NOT NULL,
  user_id           BIGINT      NOT NULL,
  platform          VARCHAR(16) NOT NULL,
  oj_uid            VARCHAR(64) NOT NULL DEFAULT '',
  client_kind       VARCHAR(32) NOT NULL DEFAULT '',
  client_version    VARCHAR(32) NOT NULL DEFAULT '',
  status            VARCHAR(32) NOT NULL DEFAULT 'running',
  completion_reason VARCHAR(64) NOT NULL DEFAULT '',
  started_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  terminal_at       TIMESTAMPTZ,
  retention_until   TIMESTAMPTZ NOT NULL,
  processed_pages   INT         NOT NULL DEFAULT 0
                    CONSTRAINT ck_client_sync_audits_processed_pages CHECK (processed_pages >= 0),
  remote_count      INT         NOT NULL DEFAULT 0
                    CONSTRAINT ck_client_sync_audits_remote_count CHECK (remote_count >= 0),
  inserted          INT         NOT NULL DEFAULT 0
                    CONSTRAINT ck_client_sync_audits_inserted CHECK (inserted >= 0),
  restart_count     INT         NOT NULL DEFAULT 0
                    CONSTRAINT ck_client_sync_audits_restart_count CHECK (restart_count >= 0),
  error_code        VARCHAR(64) NOT NULL DEFAULT '',
  error_message     TEXT        NOT NULL DEFAULT ''
);
CREATE INDEX idx_client_sync_audits_retention ON client_sync_audits (retention_until);
CREATE INDEX idx_client_sync_audits_user_started ON client_sync_audits (user_id, started_at DESC);
CREATE INDEX idx_client_sync_audits_authorization ON client_sync_audits (authorization_id);

-- 12. client_sync_page_receipts（分页幂等回执；PK(session_id,restart,page)；FK 级联）
CREATE TABLE client_sync_page_receipts (
  session_id    VARCHAR(64) NOT NULL,
  restart       SMALLINT    NOT NULL
                CONSTRAINT ck_client_sync_page_receipts_restart CHECK (restart >= 0),
  page          INT         NOT NULL
                CONSTRAINT ck_client_sync_page_receipts_page CHECK (page >= 0),
  digest        VARCHAR(64) NOT NULL,
  response_json JSONB       NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (session_id, restart, page),
  CONSTRAINT fk_client_sync_page_receipts_session FOREIGN KEY (session_id)
    REFERENCES client_sync_audits (session_id) ON DELETE CASCADE
);

-- ============================================================================
-- D OJ 业务数据（比赛 / 提交事实 / 去重过题 / 汇总 / 赛历）
-- ============================================================================

-- 13. contests（「我参加的」比赛元数据）
CREATE TABLE contests (
  id           BIGSERIAL    PRIMARY KEY,
  platform     VARCHAR(16)  NOT NULL
               CONSTRAINT ck_contests_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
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

-- 14. contest_participations（个人参赛记录）
CREATE TABLE contest_participations (
  contest_ref_id BIGINT      NOT NULL
                 CONSTRAINT fk_contest_participations_contest REFERENCES contests(id) ON DELETE CASCADE,
  user_id        BIGINT      NOT NULL,
  rank           INT         NOT NULL DEFAULT 0,
  ac_count       INT         NOT NULL DEFAULT 0,
  total_count    INT         NOT NULL DEFAULT 0,
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (contest_ref_id, user_id)
);
CREATE INDEX idx_contest_part_user ON contest_participations (user_id, contest_ref_id);

-- 15. contest_calendar（新：平台赛历。end_at 由写入方显式写，不用生成列——timestamptz+interval 非 immutable）
CREATE TABLE contest_calendar (
  id                  BIGSERIAL    PRIMARY KEY,
  platform            VARCHAR(16)  NOT NULL
                      CONSTRAINT ck_contest_calendar_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  platform_contest_id VARCHAR(128) NOT NULL,
  title               TEXT         NOT NULL DEFAULT '',
  url                 TEXT         NOT NULL DEFAULT '',
  start_at            TIMESTAMPTZ  NOT NULL,
  duration_seconds    INT          NOT NULL DEFAULT 0
                      CONSTRAINT ck_contest_calendar_duration_seconds CHECK (duration_seconds >= 0),
  end_at              TIMESTAMPTZ  NOT NULL,
  rule_type           VARCHAR(32)  NOT NULL DEFAULT '',
  kind                VARCHAR(16)  NOT NULL DEFAULT 'other',
  source              VARCHAR(16)  NOT NULL DEFAULT 'api'
                      CONSTRAINT ck_contest_calendar_source CHECK (source IN ('api','html','graphql','manual')),
  raw                 JSONB,
  first_seen_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  last_seen_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT ck_contest_calendar_end_after_start CHECK (end_at >= start_at),
  CONSTRAINT uq_contest_calendar_platform_external UNIQUE (platform, platform_contest_id)
);
CREATE INDEX idx_contest_calendar_start ON contest_calendar (start_at);
CREATE INDEX idx_contest_calendar_platform_start ON contest_calendar (platform, start_at);

-- 16. submit_logs（提交事实表：列名 problem_name / language / contest_id；raw_status 保留用于审计）
CREATE TABLE submit_logs (
  id           BIGSERIAL    PRIMARY KEY,
  user_id      BIGINT       NOT NULL,
  platform     VARCHAR(16)  NOT NULL
               CONSTRAINT ck_submit_logs_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  submit_id    VARCHAR(64)  NOT NULL,
  contest_id   VARCHAR(128) NOT NULL DEFAULT '',
  problem_key  VARCHAR(255) NOT NULL,
  problem_name TEXT         NOT NULL DEFAULT '',
  verdict      VARCHAR(16)  NOT NULL
               CONSTRAINT ck_submit_logs_verdict CHECK (verdict IN ('AC','WA','TLE','MLE','RE','CE','OLE','PE','UNKNOWN')),
  language     VARCHAR(64)  NOT NULL DEFAULT '',
  raw_status   VARCHAR(128) NOT NULL DEFAULT '',
  time         TIMESTAMPTZ  NOT NULL,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_submit_logs_user_platform_submit UNIQUE (user_id, platform, submit_id)
);
-- 核心覆盖索引：单用户周期统计、热力图、最近提交分页、LastSubmitTime 均 Index-Only Scan。
CREATE INDEX idx_submit_logs_user_time ON submit_logs (user_id, time DESC)
  INCLUDE (platform, verdict, problem_key);
CREATE INDEX idx_submit_logs_time ON submit_logs (time DESC);
-- 排行榜 AC 窗口与班级每日 AC 序列（合并旧 0011 的部分索引）。
CREATE INDEX idx_submit_logs_user_time_ac ON submit_logs (user_id, time DESC)
  INCLUDE (platform, problem_key)
  WHERE verdict = 'AC';
CREATE INDEX idx_submit_logs_contest_matrix ON submit_logs (platform, contest_id, user_id, time ASC)
  WHERE contest_id <> '';

-- 17. user_solved_problems（精确去重过题物化表；first_ac_time 为改名后的列）
CREATE TABLE user_solved_problems (
  user_id      BIGINT       NOT NULL,
  platform     VARCHAR(16)  NOT NULL
               CONSTRAINT ck_user_solved_problems_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  problem_key  VARCHAR(255) NOT NULL,
  problem_name TEXT         NOT NULL DEFAULT '',
  first_ac_time TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (user_id, platform, problem_key)
);
CREATE INDEX idx_solved_user_plat_first_ac ON user_solved_problems (user_id, platform, first_ac_time DESC);
CREATE INDEX idx_solved_platform_problem ON user_solved_problems (platform, problem_key);

-- 18. user_platform_stats（外部平台生涯汇总；零假行，不写流水表）
CREATE TABLE user_platform_stats (
  user_id            BIGINT      NOT NULL,
  platform           VARCHAR(16) NOT NULL
                     CONSTRAINT ck_user_platform_stats_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  total_submits      INT         NOT NULL DEFAULT 0
                     CONSTRAINT ck_user_platform_stats_total_submits CHECK (total_submits >= 0),
  ac_submits         INT         NOT NULL DEFAULT 0
                     CONSTRAINT ck_user_platform_stats_ac_submits CHECK (ac_submits >= 0),
  total_ac           INT         NOT NULL DEFAULT 0
                     CONSTRAINT ck_user_platform_stats_total_ac CHECK (total_ac >= 0),
  recent_logs_source VARCHAR(32) NOT NULL DEFAULT '',
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, platform)
);

-- 19. user_platform_daily_stats（每日汇总；submit_cnt 改名 submits，新增 ac_submits / ac_count）
CREATE TABLE user_platform_daily_stats (
  user_id    BIGINT      NOT NULL,
  platform   VARCHAR(16) NOT NULL
             CONSTRAINT ck_user_platform_daily_stats_platform CHECK (platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ','LeetCode')),
  stat_date  DATE        NOT NULL,
  submits    INT         NOT NULL DEFAULT 0
             CONSTRAINT ck_user_platform_daily_stats_submits CHECK (submits >= 0),
  ac_submits INT         NOT NULL DEFAULT 0
             CONSTRAINT ck_user_platform_daily_stats_ac_submits CHECK (ac_submits >= 0),
  ac_count   INT         NOT NULL DEFAULT 0
             CONSTRAINT ck_user_platform_daily_stats_ac_count CHECK (ac_count >= 0),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (user_id, platform, stat_date)
);
CREATE INDEX idx_platform_daily_stats_date_plat ON user_platform_daily_stats (stat_date DESC, platform)
  INCLUDE (user_id, submits, ac_submits, ac_count);

-- ============================================================================
-- E 团队（申请制；一人一队；仅 active 团队参与唯一校验）
-- ============================================================================

-- 20. teams（团队主体；队名 active 内大小写不敏感唯一）
CREATE TABLE teams (
  id           BIGSERIAL    PRIMARY KEY,
  name         VARCHAR(64)  NOT NULL
               CONSTRAINT ck_teams_name CHECK (length(btrim(name)) BETWEEN 1 AND 64),
  intro        TEXT         NOT NULL DEFAULT '',
  announcement TEXT         NOT NULL DEFAULT '',
  leader_id    BIGINT       NOT NULL,
  status       VARCHAR(16)  NOT NULL DEFAULT 'active'
               CONSTRAINT ck_teams_status CHECK (status IN ('active','disbanded')),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX uq_teams_name_active ON teams (LOWER(name)) WHERE status = 'active';
CREATE INDEX idx_teams_leader ON teams (leader_id) WHERE status = 'active';

-- 21. team_members（成员；PK(team_id,user_id)，user_id 再唯一 → 一人一队）
CREATE TABLE team_members (
  team_id   BIGINT      NOT NULL
            CONSTRAINT fk_team_members_team REFERENCES teams(id) ON DELETE CASCADE,
  user_id   BIGINT      NOT NULL,
  role      VARCHAR(16) NOT NULL DEFAULT 'member'
            CONSTRAINT ck_team_members_role CHECK (role IN ('leader','member')),
  joined_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (team_id, user_id)
);
CREATE UNIQUE INDEX uq_team_members_one_team ON team_members (user_id);

-- 22. team_applications（入队申请；pending 部分唯一；viewed_by_applicant 供红点）
CREATE TABLE team_applications (
  id                  BIGSERIAL   PRIMARY KEY,
  team_id             BIGINT      NOT NULL
                      CONSTRAINT fk_team_applications_team REFERENCES teams(id) ON DELETE CASCADE,
  user_id             BIGINT      NOT NULL,
  reason              TEXT        NOT NULL DEFAULT '',
  status              VARCHAR(16) NOT NULL DEFAULT 'pending'
                      CONSTRAINT ck_team_applications_status CHECK (status IN ('pending','approved','rejected','cancelled')),
  viewed_by_applicant BOOLEAN     NOT NULL DEFAULT FALSE,
  reviewer_id         BIGINT      NOT NULL DEFAULT 0,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  reviewed_at         TIMESTAMPTZ
);
CREATE UNIQUE INDEX uq_team_app_pending ON team_applications (team_id, user_id) WHERE status = 'pending';
CREATE INDEX idx_team_apps_team_status ON team_applications (team_id, status, id DESC);
CREATE INDEX idx_team_apps_user ON team_applications (user_id, id DESC);
CREATE INDEX idx_team_apps_user_unread ON team_applications (user_id)
  WHERE viewed_by_applicant = FALSE AND status IN ('approved','rejected');

-- ============================================================================
-- F 任务（三类 item 用 CHECK 锁死形态；自动判定实时算、不落库）
-- ============================================================================

-- 23. tasks（只归档不物理删除；due_at > start_at）
CREATE TABLE tasks (
  id           BIGSERIAL    PRIMARY KEY,
  title        VARCHAR(200) NOT NULL
               CONSTRAINT ck_tasks_title CHECK (length(btrim(title)) BETWEEN 1 AND 200),
  description  TEXT         NOT NULL DEFAULT '',
  creator_id   BIGINT       NOT NULL,
  creator_role INT          NOT NULL DEFAULT 0
               CONSTRAINT ck_tasks_creator_role CHECK (creator_role IN (0,1,2,3)),
  start_at     TIMESTAMPTZ  NOT NULL,
  due_at       TIMESTAMPTZ  NOT NULL,
  status       VARCHAR(16)  NOT NULL DEFAULT 'active'
               CONSTRAINT ck_tasks_status CHECK (status IN ('active','archived')),
  archived_by  BIGINT       NOT NULL DEFAULT 0,
  archived_at  TIMESTAMPTZ,
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT ck_tasks_window CHECK (due_at > start_at)
);
CREATE INDEX idx_tasks_creator_status ON tasks (creator_id, status);
CREATE INDEX idx_tasks_status_due ON tasks (status, due_at DESC);
CREATE INDEX idx_tasks_status_created ON tasks (status, created_at DESC, id DESC);

-- 24. task_items（problem / count / manual 三类；problem 只允许有完整流水的 5 平台）
CREATE TABLE task_items (
  id            BIGSERIAL    PRIMARY KEY,
  task_id       BIGINT       NOT NULL
                CONSTRAINT fk_task_items_task REFERENCES tasks(id) ON DELETE CASCADE,
  item_type     VARCHAR(16)  NOT NULL
                CONSTRAINT ck_task_items_item_type CHECK (item_type IN ('problem','count','manual')),
  sort          INT          NOT NULL DEFAULT 0
                CONSTRAINT ck_task_items_sort CHECK (sort >= 0),
  platform      VARCHAR(16),
  problem_key   VARCHAR(255),
  problem_name  TEXT,
  problem_url   TEXT,
  target_count  INT,
  manual_title  VARCHAR(200),
  manual_desc   TEXT,
  CONSTRAINT ck_task_items_shape CHECK (
    (item_type = 'problem'
      AND platform IS NOT NULL AND btrim(platform) <> ''
      AND problem_key IS NOT NULL AND btrim(problem_key) <> ''
      AND target_count IS NULL)
    OR (item_type = 'count' AND target_count IS NOT NULL AND target_count > 0)
    OR (item_type = 'manual' AND manual_title IS NOT NULL AND btrim(manual_title) <> '')
  ),
  CONSTRAINT ck_task_items_problem_platform CHECK (
    item_type <> 'problem' OR platform IN ('CodeForces','AtCoder','NowCoder','LuoGu','QOJ')
  )
);
CREATE INDEX idx_task_items_task ON task_items (task_id, sort, id);

-- 25. task_targets（class/team/user 混选；目标成员查询时实时解析）
CREATE TABLE task_targets (
  id          BIGSERIAL   PRIMARY KEY,
  task_id     BIGINT      NOT NULL
              CONSTRAINT fk_task_targets_task REFERENCES tasks(id) ON DELETE CASCADE,
  target_type VARCHAR(16) NOT NULL
              CONSTRAINT ck_task_targets_target_type CHECK (target_type IN ('class','team','user')),
  target_id   BIGINT      NOT NULL
              CONSTRAINT ck_task_targets_target_id CHECK (target_id > 0),
  CONSTRAINT uq_task_targets UNIQUE (task_id, target_type, target_id)
);
CREATE INDEX idx_task_targets_lookup ON task_targets (target_type, target_id);

-- 26. task_item_checks（只存人工确认/覆盖；自动判定不落库）
CREATE TABLE task_item_checks (
  task_id    BIGINT       NOT NULL
             CONSTRAINT fk_task_item_checks_task REFERENCES tasks(id) ON DELETE CASCADE,
  item_id    BIGINT       NOT NULL
             CONSTRAINT fk_task_item_checks_item REFERENCES task_items(id) ON DELETE CASCADE,
  user_id    BIGINT       NOT NULL,
  checked_by BIGINT       NOT NULL,
  note       VARCHAR(200) NOT NULL DEFAULT '',
  checked_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  PRIMARY KEY (item_id, user_id)
);
CREATE INDEX idx_task_item_checks_task_user ON task_item_checks (task_id, user_id);
CREATE INDEX idx_task_item_checks_user ON task_item_checks (user_id);

-- 27. task_snapshots（归档快照；每个任务至多一份）
CREATE TABLE task_snapshots (
  task_id    BIGINT      PRIMARY KEY
             CONSTRAINT fk_task_snapshots_task REFERENCES tasks(id) ON DELETE CASCADE,
  payload    JSONB       NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- G 文化（文章/审核/图片/点赞收藏/荣誉墙）
-- ============================================================================

-- 28. culture_assets（图片元数据；文件本体在 UPLOAD_DIR）
CREATE TABLE culture_assets (
  id            BIGSERIAL    PRIMARY KEY,
  uploader_id   BIGINT       NOT NULL
                CONSTRAINT ck_culture_assets_uploader_id CHECK (uploader_id > 0),
  stored_name   VARCHAR(128) NOT NULL,
  original_name VARCHAR(255) NOT NULL DEFAULT '',
  mime          VARCHAR(64)  NOT NULL
                CONSTRAINT ck_culture_assets_mime CHECK (mime IN ('image/jpeg','image/png','image/webp')),
  size_bytes    INT          NOT NULL
                CONSTRAINT ck_culture_assets_size_bytes CHECK (size_bytes > 0 AND size_bytes <= 2097152),
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_culture_assets_stored_name UNIQUE (stored_name),
  CONSTRAINT ck_culture_assets_stored_name CHECK (
    btrim(stored_name) <> '' AND position('..' in stored_name) = 0
  )
);
CREATE INDEX idx_culture_assets_uploader ON culture_assets (uploader_id, created_at DESC);

-- 29. culture_articles（文章主体 + 审核状态机 + 冗余计数）
CREATE TABLE culture_articles (
  id             BIGSERIAL    PRIMARY KEY,
  category       VARCHAR(16)  NOT NULL,
  title          VARCHAR(200) NOT NULL
                 CONSTRAINT ck_culture_articles_title CHECK (length(btrim(title)) BETWEEN 1 AND 200),
  summary        VARCHAR(500) NOT NULL DEFAULT '',
  content_md     TEXT         NOT NULL DEFAULT '',
  cover_asset_id BIGINT       NOT NULL DEFAULT 0,
  tags           TEXT[]       NOT NULL DEFAULT '{}',
  status         VARCHAR(16)  NOT NULL DEFAULT 'pending',
  pinned         BOOLEAN      NOT NULL DEFAULT FALSE,
  author_id      BIGINT       NOT NULL
                 CONSTRAINT ck_culture_articles_author_id CHECK (author_id > 0),
  published_at   TIMESTAMPTZ,
  reviewer_id    BIGINT       NOT NULL DEFAULT 0,
  reject_reason  TEXT         NOT NULL DEFAULT '',
  view_count     BIGINT       NOT NULL DEFAULT 0
                 CONSTRAINT ck_culture_articles_view_count CHECK (view_count >= 0),
  like_count     INT          NOT NULL DEFAULT 0
                 CONSTRAINT ck_culture_articles_like_count CHECK (like_count >= 0),
  favorite_count INT          NOT NULL DEFAULT 0
                 CONSTRAINT ck_culture_articles_favorite_count CHECK (favorite_count >= 0),
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT ck_culture_articles_category CHECK (category IN ('news','note','gallery','honor','club')),
  CONSTRAINT ck_culture_articles_status CHECK (status IN ('draft','pending','published','rejected','archived')),
  CONSTRAINT ck_culture_articles_published CHECK (status <> 'published' OR published_at IS NOT NULL)
);
CREATE INDEX idx_culture_articles_list ON culture_articles (category, status, pinned DESC, published_at DESC);
CREATE INDEX idx_culture_articles_review ON culture_articles (status, created_at DESC, id DESC);
CREATE INDEX idx_culture_articles_author ON culture_articles (author_id, status, created_at DESC);
CREATE INDEX idx_culture_articles_pinned ON culture_articles (pinned, published_at DESC) WHERE pinned;

-- 30. culture_likes（点赞；toggle 幂等；删除文章级联）
CREATE TABLE culture_likes (
  article_id BIGINT      NOT NULL
             CONSTRAINT fk_culture_likes_article REFERENCES culture_articles(id) ON DELETE CASCADE,
  user_id    BIGINT      NOT NULL
             CONSTRAINT ck_culture_likes_user_id CHECK (user_id > 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX idx_culture_likes_user ON culture_likes (user_id, created_at DESC);

-- 31. culture_favorites（收藏）
CREATE TABLE culture_favorites (
  article_id BIGINT      NOT NULL
             CONSTRAINT fk_culture_favorites_article REFERENCES culture_articles(id) ON DELETE CASCADE,
  user_id    BIGINT      NOT NULL
             CONSTRAINT ck_culture_favorites_user_id CHECK (user_id > 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX idx_culture_favorites_user ON culture_favorites (user_id, created_at DESC);

-- 32. culture_honors（结构化荣誉墙；成员 BIGINT[]）
CREATE TABLE culture_honors (
  id                   BIGSERIAL    PRIMARY KEY,
  contest_name         VARCHAR(200) NOT NULL
                       CONSTRAINT ck_culture_honors_contest_name CHECK (length(btrim(contest_name)) BETWEEN 1 AND 200),
  award_level          VARCHAR(32)  NOT NULL
                       CONSTRAINT ck_culture_honors_award_level CHECK (length(btrim(award_level)) BETWEEN 1 AND 32),
  member_user_ids      BIGINT[]     NOT NULL DEFAULT '{}',
  award_date           DATE,
  certificate_asset_id BIGINT       NOT NULL DEFAULT 0,
  article_id           BIGINT       NOT NULL DEFAULT 0,
  link                 TEXT         NOT NULL DEFAULT '',
  created_by           BIGINT       NOT NULL
                       CONSTRAINT ck_culture_honors_created_by CHECK (created_by > 0),
  created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_culture_honors_award_date ON culture_honors (award_date DESC NULLS LAST, id DESC);
CREATE INDEX idx_culture_honors_article ON culture_honors (article_id) WHERE article_id > 0;

-- ============================================================================
-- H 公告 / 私信 / 快照
-- ============================================================================

-- 33. bulletins（公告）
CREATE TABLE bulletins (
  id          BIGSERIAL    PRIMARY KEY,
  title       TEXT         NOT NULL,
  content     TEXT         NOT NULL,
  author_id   BIGINT       NOT NULL,
  author_name VARCHAR(128) NOT NULL,
  is_pinned   BOOLEAN      NOT NULL DEFAULT FALSE,
  created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_bulletins_pin_created ON bulletins (is_pinned DESC, created_at DESC);

-- 34. direct_message_threads（私信会话）
CREATE TABLE direct_message_threads (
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
CREATE UNIQUE INDEX uq_dm_threads_pair_key ON direct_message_threads (pair_key) WHERE deleted_at IS NULL;
CREATE INDEX idx_dm_threads_user_a ON direct_message_threads (user_a_id, last_sent_at DESC);
CREATE INDEX idx_dm_threads_user_b ON direct_message_threads (user_b_id, last_sent_at DESC);

-- 35. direct_messages（私信消息）
CREATE TABLE direct_messages (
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
CREATE INDEX idx_dm_thread_id_desc ON direct_messages (thread_id, id DESC);
CREATE INDEX idx_dm_receiver_unread ON direct_messages (receiver_id, is_read) WHERE is_read = FALSE;

-- 36. feature_snapshots（成就/周报快照；source_hash 直接 TEXT，合并旧 0003）
CREATE TABLE feature_snapshots (
  id           BIGSERIAL    PRIMARY KEY,
  user_id      BIGINT       NOT NULL,
  kind         VARCHAR(64)  NOT NULL,
  source_hash  TEXT         NOT NULL DEFAULT '',
  payload      JSONB        NOT NULL DEFAULT '{}'::jsonb,
  generated_at TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  CONSTRAINT uq_feature_snapshot_user_kind UNIQUE (user_id, kind)
);
CREATE INDEX idx_feature_snapshots_kind_gen ON feature_snapshots (kind, generated_at DESC);

-- ============================================================================
-- 迁移后置校验（空库基线：36 张业务表 + 旧模型必须已下线 + 关键列/类型/生成列）
-- ============================================================================

-- 校验（一）：36 张目标表必须全部真实存在，且 public schema 恰好只有这 36 张业务表
--（goose_db_version 由 goose 自己维护，不算业务表；非空库应在 CREATE TABLE 阶段就报错）。
-- +goose StatementBegin
DO $$
DECLARE
  required TEXT[] := ARRAY[
    'classes', 'users', 'plugin_authorizations', 'operation_logs', 'system_configs',
    'roster_batches', 'roster_entries',
    'platforms', 'spider_sync_statuses', 'spider_refresh_jobs',
    'client_sync_audits', 'client_sync_page_receipts',
    'contests', 'contest_participations', 'contest_calendar',
    'submit_logs', 'user_solved_problems', 'user_platform_stats', 'user_platform_daily_stats',
    'teams', 'team_members', 'team_applications',
    'tasks', 'task_items', 'task_targets', 'task_item_checks', 'task_snapshots',
    'culture_assets', 'culture_articles', 'culture_likes', 'culture_favorites', 'culture_honors',
    'bulletins', 'direct_message_threads', 'direct_messages', 'feature_snapshots'
  ];
  tbl TEXT;
  actual INT;
BEGIN
  FOREACH tbl IN ARRAY required LOOP
    IF to_regclass('public.' || tbl) IS NULL THEN
      RAISE EXCEPTION 'v1 baseline verification failed: required table % is missing', tbl;
    END IF;
  END LOOP;
  SELECT count(*) INTO actual
    FROM pg_tables
   WHERE schemaname = 'public' AND tablename <> 'goose_db_version';
  IF actual <> 36 THEN
    RAISE EXCEPTION 'v1 baseline verification failed: expected 36 business tables, found %', actual;
  END IF;
END $$;
-- +goose StatementEnd

-- 校验（二）：旧组模型/事件表/双学号列/学期列/断点列等旧对象必须全部不存在
--（空库基线语义：旧结构一个都不许带进来，防止「合并迁移」漏删）。
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.groups') IS NOT NULL
     OR to_regclass('public.group_invites') IS NOT NULL
     OR to_regclass('public.roster_memberships') IS NOT NULL
     OR to_regclass('public.domain_events') IS NOT NULL
     OR to_regclass('public.consumer_inbox') IS NOT NULL
     OR to_regclass('public.roles') IS NOT NULL THEN
    RAISE EXCEPTION 'v1 baseline verification failed: legacy table still exists';
  END IF;
  IF EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND ((table_name = 'users' AND column_name IN ('student_id_10','group_id'))
         OR (table_name = 'classes' AND column_name IN ('term','grade','head_teacher_id'))
         OR (table_name = 'roster_batches' AND column_name IN ('term','removed_rows'))
         OR (table_name = 'roster_entries' AND column_name IN ('student_id_10','claimed_at'))
         OR (table_name = 'platforms' AND column_name IN ('pending_full_sync','client_sync_head_submit_id','client_sync_completed_at'))
         OR (table_name = 'spider_sync_statuses' AND column_name IN ('id','username','last_skipped_count','created_at'))
         OR (table_name = 'spider_refresh_jobs' AND column_name IN ('requester_id','target_platform','current_platform','need_all','allow_shrink','total_platforms','finished_platforms','error','updated_at'))
         OR (table_name = 'submit_logs' AND column_name IN ('problem','lang','contest'))
         OR (table_name = 'user_solved_problems' AND column_name IN ('first_ac_at','last_ac_at','ac_submits','total_submits'))
         OR (table_name = 'user_platform_daily_stats' AND column_name = 'submit_cnt')
         OR (table_name = 'system_configs' AND column_name IN ('id','created_at','deleted_at')))
  ) THEN
    RAISE EXCEPTION 'v1 baseline verification failed: legacy column still exists';
  END IF;
  IF EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public'
       AND indexname IN (
         'idx_groups_deleted_at', 'idx_users_group_id', 'idx_users_deleted_at_old',
         'idx_spider_jobs_user_updated', 'idx_spider_jobs_status_updated',
         'idx_solved_user_first_ac', 'idx_oplogs_service_created',
         'idx_roster_batches_kind_term', 'idx_classes_term_type',
         'idx_roster_entries_lookup', 'idx_roster_entries_student_id10', 'idx_roster_entries_student_id7',
         'uq_users_student_id_7', 'uq_users_student_id_10', 'uq_system_configs_key',
         'uq_spider_sync_user_platform', 'idx_platform_daily_stats_date_plat_old')
  ) THEN
    RAISE EXCEPTION 'v1 baseline verification failed: legacy index still exists';
  END IF;
END $$;
-- +goose StatementEnd

-- 校验（三）：15/18 要求的关键列、JSONB 列类型与两个学号生成列必须真实存在且定义正确。
-- +goose StatementBegin
DO $$
DECLARE
  missing_columns INT;
  wrong_types INT;
BEGIN
  SELECT count(*) INTO missing_columns
    FROM (VALUES
      ('users', 'student_id'), ('users', 'student_id_7'), ('users', 'class_id'),
      ('users', 'elective_class_id'), ('users', 'status'), ('users', 'is_test'),
      ('users', 'token_version'), ('users', 'email_enabled'),
      ('classes', 'type'), ('classes', 'name'), ('classes', 'college'), ('classes', 'major'),
      ('roster_batches', 'kind'), ('roster_batches', 'file_sha256'), ('roster_batches', 'diff_json'),
      ('roster_batches', 'committed_at'), ('roster_batches', 'aborted_at'),
      ('roster_batches', 'template_version'), ('roster_batches', 'parser_version'),
      ('roster_entries', 'kind'), ('roster_entries', 'student_id'), ('roster_entries', 'student_id_7'),
      ('roster_entries', 'source_row'), ('roster_entries', 'errors'), ('roster_entries', 'committed_at'),
      ('platforms', 'bound_at'), ('platforms', 'binding_version'),
      ('spider_sync_statuses', 'mode'), ('spider_sync_statuses', 'head_submit_id'),
      ('spider_sync_statuses', 'pending_full_sync'), ('spider_sync_statuses', 'consecutive_failure'),
      ('spider_refresh_jobs', 'platform'), ('spider_refresh_jobs', 'kind'),
      ('spider_refresh_jobs', 'requested_by'), ('spider_refresh_jobs', 'attempts'),
      ('spider_refresh_jobs', 'error_code'),
      ('client_sync_audits', 'retention_until'), ('client_sync_audits', 'processed_pages'),
      ('client_sync_page_receipts', 'digest'), ('client_sync_page_receipts', 'response_json'),
      ('contests', 'contest_id'), ('contests', 'total_count'),
      ('contest_participations', 'contest_ref_id'),
      ('contest_calendar', 'platform_contest_id'), ('contest_calendar', 'start_at'),
      ('contest_calendar', 'duration_seconds'), ('contest_calendar', 'end_at'),
      ('contest_calendar', 'rule_type'), ('contest_calendar', 'kind'),
      ('contest_calendar', 'source'), ('contest_calendar', 'raw'),
      ('contest_calendar', 'first_seen_at'),
      ('submit_logs', 'contest_id'), ('submit_logs', 'problem_name'),
      ('submit_logs', 'language'), ('submit_logs', 'raw_status'),
      ('user_solved_problems', 'first_ac_time'),
      ('user_platform_stats', 'ac_submits'), ('user_platform_stats', 'recent_logs_source'),
      ('user_platform_daily_stats', 'submits'), ('user_platform_daily_stats', 'ac_submits'),
      ('user_platform_daily_stats', 'ac_count'),
      ('teams', 'intro'), ('teams', 'announcement'),
      ('tasks', 'archived_by'), ('tasks', 'creator_role'),
      ('task_items', 'problem_url'), ('task_items', 'manual_title'), ('task_items', 'manual_desc'),
      ('culture_articles', 'tags'), ('culture_articles', 'pinned'),
      ('culture_honors', 'member_user_ids'),
      ('operation_logs', 'detail'), ('operation_logs', 'service'),
      ('system_configs', 'key'), ('system_configs', 'updated_by')
    ) AS v(tbl, col)
   WHERE NOT EXISTS (
     SELECT 1 FROM information_schema.columns c
      WHERE c.table_schema = 'public' AND c.table_name = v.tbl AND c.column_name = v.col
   );
  IF missing_columns > 0 THEN
    RAISE EXCEPTION 'v1 baseline verification failed: % required column(s) are missing', missing_columns;
  END IF;

  SELECT count(*) INTO wrong_types
    FROM (VALUES
      ('operation_logs', 'detail', 'jsonb'),
      ('roster_batches', 'diff_json', 'jsonb'),
      ('roster_entries', 'source_row', 'jsonb'),
      ('roster_entries', 'errors', 'jsonb'),
      ('contest_calendar', 'raw', 'jsonb'),
      ('client_sync_page_receipts', 'response_json', 'jsonb'),
      ('task_snapshots', 'payload', 'jsonb'),
      ('feature_snapshots', 'payload', 'jsonb'),
      ('feature_snapshots', 'source_hash', 'text'),
      ('culture_articles', 'tags', '_text'),
      ('culture_honors', 'member_user_ids', '_int8')
    ) AS v(tbl, col, udt)
   WHERE NOT EXISTS (
     SELECT 1 FROM information_schema.columns c
      WHERE c.table_schema = 'public' AND c.table_name = v.tbl
        AND c.column_name = v.col AND c.udt_name = v.udt
   );
  IF wrong_types > 0 THEN
    RAISE EXCEPTION 'v1 baseline verification failed: % column(s) have unexpected types', wrong_types;
  END IF;

  -- 两个学号生成列：必须 STORED 生成、CHAR(7)、表达式非空。
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'student_id_7'
       AND is_generated = 'ALWAYS' AND data_type = 'character'
       AND character_maximum_length = 7 AND generation_expression <> ''
  ) THEN
    RAISE EXCEPTION 'v1 baseline verification failed: users.student_id_7 is not a CHAR(7) STORED generated column';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'roster_entries' AND column_name = 'student_id_7'
       AND is_generated = 'ALWAYS' AND data_type = 'character'
       AND character_maximum_length = 7 AND generation_expression <> ''
  ) THEN
    RAISE EXCEPTION 'v1 baseline verification failed: roster_entries.student_id_7 is not a CHAR(7) STORED generated column';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.users'::regclass
       AND conname = 'ck_users_student_id_format' AND convalidated
  ) THEN
    RAISE EXCEPTION 'v1 baseline verification failed: users student id format CHECK is missing or not validated';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 回滚口径（D7）：严格按建表反序 DROP TABLE IF EXISTS ... CASCADE，共 36 张；
-- 仅用于空库/测试库迁移对称性验证。生产落地走「旧库改名 + 新建空库」，回滚=把库名改回去，
-- 不执行本 Down 段。

DROP TABLE IF EXISTS feature_snapshots CASCADE;
DROP TABLE IF EXISTS direct_messages CASCADE;
DROP TABLE IF EXISTS direct_message_threads CASCADE;
DROP TABLE IF EXISTS bulletins CASCADE;
DROP TABLE IF EXISTS culture_honors CASCADE;
DROP TABLE IF EXISTS culture_favorites CASCADE;
DROP TABLE IF EXISTS culture_likes CASCADE;
DROP TABLE IF EXISTS culture_articles CASCADE;
DROP TABLE IF EXISTS culture_assets CASCADE;
DROP TABLE IF EXISTS task_snapshots CASCADE;
DROP TABLE IF EXISTS task_item_checks CASCADE;
DROP TABLE IF EXISTS task_targets CASCADE;
DROP TABLE IF EXISTS task_items CASCADE;
DROP TABLE IF EXISTS tasks CASCADE;
DROP TABLE IF EXISTS team_applications CASCADE;
DROP TABLE IF EXISTS team_members CASCADE;
DROP TABLE IF EXISTS teams CASCADE;
DROP TABLE IF EXISTS user_platform_daily_stats CASCADE;
DROP TABLE IF EXISTS user_platform_stats CASCADE;
DROP TABLE IF EXISTS user_solved_problems CASCADE;
DROP TABLE IF EXISTS submit_logs CASCADE;
DROP TABLE IF EXISTS contest_calendar CASCADE;
DROP TABLE IF EXISTS contest_participations CASCADE;
DROP TABLE IF EXISTS contests CASCADE;
DROP TABLE IF EXISTS client_sync_page_receipts CASCADE;
DROP TABLE IF EXISTS client_sync_audits CASCADE;
DROP TABLE IF EXISTS spider_refresh_jobs CASCADE;
DROP TABLE IF EXISTS spider_sync_statuses CASCADE;
DROP TABLE IF EXISTS platforms CASCADE;
DROP TABLE IF EXISTS roster_entries CASCADE;
DROP TABLE IF EXISTS roster_batches CASCADE;
DROP TABLE IF EXISTS system_configs CASCADE;
DROP TABLE IF EXISTS operation_logs CASCADE;
DROP TABLE IF EXISTS plugin_authorizations CASCADE;
DROP TABLE IF EXISTS users CASCADE;
DROP TABLE IF EXISTS classes CASCADE;
