-- 00001_init：JUFE Algo greenfield 数据库基线（pressly/goose/v3）
--
-- 设计依据（唯一 schema 真相源）：
--   docs/架构重构/07-数据库设计-v2.md
--   + ADR-007（每域一个 PostgreSQL schema）/ ADR-008（UUIDv7 主键）/ ADR-016（空库重建、无兼容、无回滚）
--   + ADR-019（不建只读视图；读模型表在 ojdata schema 内）
--   + 附录 I §5（空库自由，只减不增）
--
-- 落地约定：
--   1. 单目录、全局递增编号、单 goose 版本表；本文件只有 Up 段，不写 Down 段（空库重建，ADR-016）。
--   2. 每个 schema 先 CREATE SCHEMA IF NOT EXISTS；表名一律 schema 限定；重复执行幂等。
--   3. 主键 UUIDv7 由应用生成（google/uuid NewV7），数据库不装扩展、不用 DEFAULT 生成主键。
--   4. 时间列一律 timestamptz；枚举用 text + 显式命名 CHECK（值 UPPER_SNAKE）；不做 PG enum。
--   5. 域内 FK 保留并显式写明 ON DELETE；跨域一律只存 UUID 逻辑引用，不建跨 schema FK。
--   6. 不建视图（ADR-019）；不建 reporting schema（已并入 ojdata，12 schema/45 表口径）。
--   7. river schema 只建空 schema；river_job / river_leader / river_queue / river_periodic_job
--      等库表由应用启动时的 rivermigrate 创建，不在本 DDL 内（07 §3.13）。
--   8. 07 未逐字给出 NOT NULL/DEFAULT 的紧凑表，按 07 §1 命名/类型总原则与同文其它表的既有写法
--      补齐（created_at/updated_at = NOT NULL DEFAULT now()；计数列 NOT NULL DEFAULT 0；
--      可选业务字段留 NULL），逐项记录在 .tmp/w0-smoke/ddl-author/EVIDENCE-W0-15.md「歧义/推断表」。
--
-- +goose Up

-- ============================================================================
-- 0. 12 个 schema（顺序无关；river 只建空 schema，见文件头约定 7）
-- ============================================================================
CREATE SCHEMA IF NOT EXISTS platform;
CREATE SCHEMA IF NOT EXISTS iam;
CREATE SCHEMA IF NOT EXISTS org;
CREATE SCHEMA IF NOT EXISTS team;
CREATE SCHEMA IF NOT EXISTS oj;
CREATE SCHEMA IF NOT EXISTS ojdata;
CREATE SCHEMA IF NOT EXISTS task;
CREATE SCHEMA IF NOT EXISTS culture;
CREATE SCHEMA IF NOT EXISTS content;
CREATE SCHEMA IF NOT EXISTS export;
CREATE SCHEMA IF NOT EXISTS ops;
CREATE SCHEMA IF NOT EXISTS river;

-- ============================================================================
-- 1. platform（共享内核，2 表）
-- ============================================================================

-- 1.1 platform.sessions（scs PostgreSQL store；Cookie 只含随机 token，服务端按 token_hash 查 data）
CREATE TABLE IF NOT EXISTS platform.sessions (
  token_hash  text        PRIMARY KEY,
  data        bytea       NOT NULL,
  expiry      timestamptz NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_sessions_expiry ON platform.sessions (expiry);

-- 1.2 platform.idempotency_keys（仅导出创建 + 插件 claim；只存 result_id，不存 response_body）
CREATE TABLE IF NOT EXISTS platform.idempotency_keys (
  user_id      uuid        NOT NULL,
  key_hash     text        NOT NULL,
  method       text        NOT NULL,
  path         text        NOT NULL,
  request_hash text        NOT NULL,
  state        text        NOT NULL CONSTRAINT ck_idempotency_keys_state CHECK (state IN ('IN_PROGRESS','COMPLETED')),
  status_code  int,
  result_id    uuid,
  created_at   timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  PRIMARY KEY (user_id, method, path, key_hash)
);
CREATE INDEX IF NOT EXISTS idx_idempotency_keys_expires_at ON platform.idempotency_keys (expires_at);

-- ============================================================================
-- 2. iam（身份，1 表）
-- ============================================================================

-- 2.1 iam.users（唯一软删表；班级归属在 org.memberships，不在本表）
CREATE TABLE IF NOT EXISTS iam.users (
  id                    uuid        PRIMARY KEY,
  username              text        NOT NULL CONSTRAINT ck_users_username_format CHECK (username ~ '^[A-Za-z0-9_]{3,32}$'),
  name                  text        NOT NULL CONSTRAINT ck_users_name_length CHECK (char_length(name) BETWEEN 1 AND 64),
  email                 text,
  avatar_url            text        NOT NULL DEFAULT '',
  role                  text        NOT NULL CONSTRAINT ck_users_role CHECK (role IN ('STUDENT','ASSISTANT','ADMIN','TEACHER')),
  status                text        NOT NULL DEFAULT 'ACTIVE' CONSTRAINT ck_users_status CHECK (status IN ('ACTIVE','LEFT','GRADUATED','DISABLED')),
  student_id            varchar(10) CONSTRAINT ck_users_student_id_format CHECK (student_id ~ '^[0-9]{10}$'),
  password_hash         text        NOT NULL,
  password_changed_at   timestamptz,
  password_change_count int         NOT NULL DEFAULT 0,
  session_version       int         NOT NULL DEFAULT 0,
  is_test               boolean     NOT NULL DEFAULT false,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  deleted_at            timestamptz
);
-- 可空唯一列一律用部分唯一索引（NULL 不参与；软删后释放唯一性）
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_username_lower ON iam.users (lower(username)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_email_lower ON iam.users (lower(email)) WHERE email IS NOT NULL AND deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_student_id ON iam.users (student_id) WHERE student_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_users_role_status ON iam.users (role, status);

-- ============================================================================
-- 3. org（组织与名单，4 表）
-- ============================================================================

-- 3.1 org.classes（行政班 / 选班班）
CREATE TABLE IF NOT EXISTS org.classes (
  id         uuid        PRIMARY KEY,
  type       text        NOT NULL CONSTRAINT ck_classes_type CHECK (type IN ('ADMIN','ELECTIVE')),
  name       text        NOT NULL CONSTRAINT ck_classes_name_length CHECK (char_length(name) BETWEEN 1 AND 128),
  college    text        NOT NULL DEFAULT '',
  major      text        NOT NULL DEFAULT '',
  status     text        NOT NULL DEFAULT 'ACTIVE' CONSTRAINT ck_classes_status CHECK (status IN ('ACTIVE','ARCHIVED')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_classes_type_name_active ON org.classes (type, lower(name)) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_classes_type_status ON org.classes (type, status);

-- 3.2 org.roster_batches（名单导入批次；同一 kind 同一文件内容只允许一个活跃批次）
CREATE TABLE IF NOT EXISTS org.roster_batches (
  id              uuid        PRIMARY KEY,
  kind            text        NOT NULL CONSTRAINT ck_roster_batches_kind CHECK (kind IN ('ADMIN','ELECTIVE')),
  file_name       text        NOT NULL,
  file_size_bytes bigint      NOT NULL CONSTRAINT ck_roster_batches_file_size CHECK (file_size_bytes > 0 AND file_size_bytes <= 5242880),
  file_sha256     text        NOT NULL,
  status          text        NOT NULL CONSTRAINT ck_roster_batches_status CHECK (status IN ('PREVIEWED','COMMITTED','FAILED')),
  total_rows      int         NOT NULL DEFAULT 0,
  added_rows      int         NOT NULL DEFAULT 0,
  updated_rows    int         NOT NULL DEFAULT 0,
  unchanged_rows  int         NOT NULL DEFAULT 0,
  diff            jsonb,
  uploaded_by     uuid        NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  committed_at    timestamptz
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roster_batches_kind_sha ON org.roster_batches (kind, file_sha256) WHERE status IN ('PREVIEWED','COMMITTED');
CREATE INDEX IF NOT EXISTS idx_roster_batches_kind_created ON org.roster_batches (kind, created_at DESC);

-- 3.3 org.roster_entries（名单行快照）
CREATE TABLE IF NOT EXISTS org.roster_entries (
  id           uuid        PRIMARY KEY,
  batch_id     uuid        NOT NULL CONSTRAINT fk_roster_entries_batch REFERENCES org.roster_batches(id) ON DELETE CASCADE,
  row_no       int         NOT NULL,
  student_id   varchar(10) NOT NULL CONSTRAINT ck_roster_entries_student_id_format CHECK (student_id ~ '^[0-9]{10}$'),
  name         text        NOT NULL,
  college      text        NOT NULL,
  major        text        NOT NULL,
  class_name   text        NOT NULL,
  source_row   jsonb,
  committed_at timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roster_entries_batch_row ON org.roster_entries (batch_id, row_no);
CREATE UNIQUE INDEX IF NOT EXISTS uq_roster_entries_batch_student ON org.roster_entries (batch_id, student_id);
CREATE INDEX IF NOT EXISTS idx_roster_entries_student_committed ON org.roster_entries (student_id, committed_at DESC) WHERE committed_at IS NOT NULL;

-- 3.4 org.memberships（当前归属投影；唯一写者 ORG；users 存在则本行存在）
CREATE TABLE IF NOT EXISTS org.memberships (
  user_id           uuid        PRIMARY KEY,
  admin_class_id    uuid        CONSTRAINT fk_memberships_admin_class REFERENCES org.classes(id) ON DELETE SET NULL,
  elective_class_id uuid        CONSTRAINT fk_memberships_elective_class REFERENCES org.classes(id) ON DELETE SET NULL,
  source_batch_id   uuid        CONSTRAINT fk_memberships_source_batch REFERENCES org.roster_batches(id) ON DELETE SET NULL,
  updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_memberships_admin_class ON org.memberships (admin_class_id);
CREATE INDEX IF NOT EXISTS idx_memberships_elective_class ON org.memberships (elective_class_id);

-- ============================================================================
-- 4. team（团队，3 表）
-- ============================================================================

-- 4.1 team.teams
CREATE TABLE IF NOT EXISTS team.teams (
  id           uuid        PRIMARY KEY,
  name         text        NOT NULL CONSTRAINT ck_teams_name_length CHECK (char_length(name) BETWEEN 1 AND 32),
  intro        text,
  announcement text,
  leader_id    uuid        NOT NULL,
  status       text        NOT NULL CONSTRAINT ck_teams_status CHECK (status IN ('ACTIVE','DISBANDED')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_teams_name_lower_active ON team.teams (lower(name)) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_teams_leader_active ON team.teams (leader_id) WHERE status = 'ACTIVE';

-- 4.2 team.team_members（容量：成员含队长 ≤10，审批在事务内锁 teams 行后计数；申请中不占位）
CREATE TABLE IF NOT EXISTS team.team_members (
  team_id   uuid        NOT NULL CONSTRAINT fk_team_members_team REFERENCES team.teams(id) ON DELETE CASCADE,
  user_id   uuid        NOT NULL,
  role      text        NOT NULL CONSTRAINT ck_team_members_role CHECK (role IN ('LEADER','MEMBER')),
  joined_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (team_id, user_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_team_members_user ON team.team_members (user_id);

-- 4.3 team.team_applications
CREATE TABLE IF NOT EXISTS team.team_applications (
  id                  uuid        PRIMARY KEY,
  team_id             uuid        NOT NULL CONSTRAINT fk_team_applications_team REFERENCES team.teams(id) ON DELETE CASCADE,
  user_id             uuid        NOT NULL,
  status              text        NOT NULL CONSTRAINT ck_team_applications_status CHECK (status IN ('PENDING','APPROVED','REJECTED','CANCELLED')),
  reason              text,
  reviewer_id         uuid,
  reviewed_at         timestamptz,
  viewed_by_applicant boolean     NOT NULL DEFAULT false,
  created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_team_applications_pending ON team.team_applications (team_id, user_id) WHERE status = 'PENDING';
CREATE INDEX IF NOT EXISTS idx_team_applications_user_status ON team.team_applications (user_id, status);
CREATE INDEX IF NOT EXISTS idx_team_applications_team_status ON team.team_applications (team_id, status);

-- ============================================================================
-- 5. oj（OJ 集成，7 表）
-- ============================================================================

-- 5.1 oj.platform_accounts（OJ 账号绑定）
CREATE TABLE IF NOT EXISTS oj.platform_accounts (
  id              uuid        PRIMARY KEY,
  user_id         uuid        NOT NULL,
  platform        text        NOT NULL CONSTRAINT ck_platform_accounts_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  username        text        NOT NULL,
  binding_version int         NOT NULL DEFAULT 1,
  bound_at        timestamptz NOT NULL DEFAULT now(),
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_platform_accounts_user_platform UNIQUE (user_id, platform)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_accounts_platform_username ON oj.platform_accounts (platform, lower(username));

-- 5.2 oj.sync_states（同步状态机；PK(user_id,platform)，绑定删除级联）
CREATE TABLE IF NOT EXISTS oj.sync_states (
  user_id             uuid        NOT NULL,
  platform            text        NOT NULL,
  mode                text        NOT NULL CONSTRAINT ck_sync_states_mode CHECK (mode IN ('SERVER','PLUGIN')),
  status              text        NOT NULL CONSTRAINT ck_sync_states_status CHECK (status IN ('IDLE','QUEUED','RUNNING','SUCCEEDED','FAILED')),
  checkpoint          text        NOT NULL DEFAULT '',
  pending_full_sync   boolean     NOT NULL DEFAULT false,
  last_started_at     timestamptz,
  last_finished_at    timestamptz,
  last_success_at     timestamptz,
  last_error          text,
  last_fetched_count  int         NOT NULL DEFAULT 0,
  consecutive_failure int         NOT NULL DEFAULT 0,
  updated_at          timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, platform),
  CONSTRAINT fk_sync_states_platform_account FOREIGN KEY (user_id, platform)
    REFERENCES oj.platform_accounts (user_id, platform) ON DELETE CASCADE
);

-- 5.3 oj.sync_jobs（平台任务状态机；platform NULL = 全部平台）
CREATE TABLE IF NOT EXISTS oj.sync_jobs (
  id            uuid        PRIMARY KEY,
  user_id       uuid        NOT NULL,
  platform      text        CONSTRAINT ck_sync_jobs_platform CHECK (platform IS NULL OR platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  kind          text        NOT NULL CONSTRAINT ck_sync_jobs_kind CHECK (kind IN ('CRON','MANUAL','BIND','REBUILD')),
  status        text        NOT NULL CONSTRAINT ck_sync_jobs_status CHECK (status IN ('QUEUED','RUNNING','SUCCEEDED','FAILED','EXPIRED')),
  river_job_id  bigint,
  requested_by  uuid,
  error_code    text,
  error_message text,
  created_at    timestamptz NOT NULL DEFAULT now(),
  started_at    timestamptz,
  finished_at   timestamptz,
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_jobs_active ON oj.sync_jobs (user_id, COALESCE(platform, ''), kind) WHERE status IN ('QUEUED','RUNNING');
CREATE INDEX IF NOT EXISTS idx_sync_jobs_status_created ON oj.sync_jobs (status, created_at);
CREATE INDEX IF NOT EXISTS idx_sync_jobs_user_created ON oj.sync_jobs (user_id, created_at DESC);

-- 5.4 oj.plugin_authorizations（授权码与 device token 同表；哈希一律 SHA-256 hex）
CREATE TABLE IF NOT EXISTS oj.plugin_authorizations (
  id               uuid        PRIMARY KEY,
  user_id          uuid        NOT NULL,
  platform         text        NOT NULL CONSTRAINT ck_plugin_authorizations_platform CHECK (platform IN ('LUOGU','QOJ')),
  status           text        NOT NULL CONSTRAINT ck_plugin_authorizations_status CHECK (status IN ('PENDING','ACTIVE','REVOKED')),
  token_hash       text,
  scope            text        NOT NULL DEFAULT 'oj.sync',
  code_hash        text,
  claim_code_hash  text,
  challenge        text,
  challenge_method text        NOT NULL DEFAULT 'S256',
  client_kind      text,
  client_version   text,
  risk_version     text,
  code_expires_at  timestamptz,
  claimed_at       timestamptz,
  consumed_at      timestamptz,
  expires_at       timestamptz,
  revoked_at       timestamptz,
  last_used_at     timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_plugin_authorizations_token_hash ON oj.plugin_authorizations (token_hash) WHERE token_hash IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_plugin_authorizations_code_hash ON oj.plugin_authorizations (code_hash) WHERE code_hash IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_plugin_authorizations_claim_code_hash ON oj.plugin_authorizations (claim_code_hash) WHERE claim_code_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_plugin_authorizations_user ON oj.plugin_authorizations (user_id);
CREATE INDEX IF NOT EXISTS idx_plugin_authorizations_expires_active ON oj.plugin_authorizations (expires_at) WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_plugin_authorizations_code_expires_pending ON oj.plugin_authorizations (code_expires_at) WHERE status = 'PENDING';

-- 5.5 oj.plugin_sync_sessions（替代旧 Redis Lua 状态机；唯一 (authorization_id,request_id_hash) 防重放）
CREATE TABLE IF NOT EXISTS oj.plugin_sync_sessions (
  id               uuid        PRIMARY KEY,
  authorization_id uuid        NOT NULL CONSTRAINT fk_plugin_sync_sessions_authorization REFERENCES oj.plugin_authorizations(id) ON DELETE CASCADE,
  user_id          uuid        NOT NULL,
  platform         text        NOT NULL CONSTRAINT ck_plugin_sync_sessions_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  token_hash       text,
  request_id_hash  text        NOT NULL,
  generation       int         NOT NULL DEFAULT 1,
  status           text        NOT NULL CONSTRAINT ck_plugin_sync_sessions_status CHECK (status IN ('ACTIVE','DONE','TERMINATED')),
  expected_page    int         NOT NULL DEFAULT 0,
  per_page         int         NOT NULL,
  remote_count     bigint      NOT NULL DEFAULT 0,
  checkpoint       text        NOT NULL DEFAULT '',
  expires_at       timestamptz NOT NULL,
  last_progress_at timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_plugin_sync_sessions_authorization_request UNIQUE (authorization_id, request_id_hash)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_plugin_sync_sessions_token_hash ON oj.plugin_sync_sessions (token_hash) WHERE token_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_plugin_sync_sessions_expires ON oj.plugin_sync_sessions (expires_at);
CREATE INDEX IF NOT EXISTS idx_plugin_sync_sessions_user_status ON oj.plugin_sync_sessions (user_id, status);

-- 5.6 oj.plugin_sync_runs（同步运行审计；保留 30 天；id = session id）
CREATE TABLE IF NOT EXISTS oj.plugin_sync_runs (
  id                uuid        PRIMARY KEY,
  authorization_id  uuid        NOT NULL,
  user_id           uuid        NOT NULL,
  platform          text        NOT NULL CONSTRAINT ck_plugin_sync_runs_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  status            text        NOT NULL CONSTRAINT ck_plugin_sync_runs_status CHECK (status IN ('RUNNING','SUCCEEDED','FAILED','TERMINATED')),
  client_version    text,
  remote_count      bigint      NOT NULL DEFAULT 0,
  fetched_count     bigint      NOT NULL DEFAULT 0,
  completion_reason text,
  started_at        timestamptz NOT NULL DEFAULT now(),
  finished_at       timestamptz
);
CREATE INDEX IF NOT EXISTS idx_plugin_sync_runs_user_started ON oj.plugin_sync_runs (user_id, started_at DESC);

-- 5.7 oj.plugin_sync_pages（分页幂等回执；PK(run_id,restart,page)）
CREATE TABLE IF NOT EXISTS oj.plugin_sync_pages (
  run_id        uuid        NOT NULL CONSTRAINT fk_plugin_sync_pages_run REFERENCES oj.plugin_sync_runs(id) ON DELETE CASCADE,
  restart       int         NOT NULL,
  page          int         NOT NULL,
  digest        text        NOT NULL,
  records_count int         NOT NULL DEFAULT 0,
  received_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, restart, page)
);

-- ============================================================================
-- 6. ojdata（OJ 数据 + 读模型，10 表）
-- ============================================================================

-- 6.1 ojdata.submissions（提交事实；只存真实抓到的提交，不写合成行）
CREATE TABLE IF NOT EXISTS ojdata.submissions (
  id                 uuid        PRIMARY KEY,
  user_id            uuid        NOT NULL,
  platform           text        NOT NULL CONSTRAINT ck_submissions_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  external_submit_id text        NOT NULL,
  problem_key        text        NOT NULL,
  problem_name       text        NOT NULL DEFAULT '',
  verdict            text        NOT NULL CONSTRAINT ck_submissions_verdict CHECK (verdict IN ('AC','WRONG_ANSWER','TIME_LIMIT_EXCEEDED','MEMORY_LIMIT_EXCEEDED','RUNTIME_ERROR','COMPILE_ERROR','OUTPUT_LIMIT_EXCEEDED','PRESENTATION_ERROR','UNKNOWN')),
  language           text        NOT NULL DEFAULT '',
  submitted_at       timestamptz NOT NULL,
  contest_id         text        NOT NULL DEFAULT '',
  created_at         timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_submissions_user_platform_external UNIQUE (user_id, platform, external_submit_id)
);
CREATE INDEX IF NOT EXISTS idx_submissions_user_submitted ON ojdata.submissions (user_id, submitted_at DESC);
CREATE INDEX IF NOT EXISTS idx_submissions_user_platform_problem ON ojdata.submissions (user_id, platform, problem_key);
CREATE INDEX IF NOT EXISTS idx_submissions_user_submitted_ac ON ojdata.submissions (user_id, submitted_at DESC) WHERE verdict = 'AC';
CREATE INDEX IF NOT EXISTS idx_submissions_platform_problem ON ojdata.submissions (platform, problem_key);

-- 6.2 ojdata.solved_problems（精确去重过题；力扣走汇总、不写本表明细）
CREATE TABLE IF NOT EXISTS ojdata.solved_problems (
  user_id      uuid        NOT NULL,
  platform     text        NOT NULL CONSTRAINT ck_solved_problems_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  problem_key  text        NOT NULL,
  problem_name text        NOT NULL DEFAULT '',
  first_ac_at  timestamptz NOT NULL,
  PRIMARY KEY (user_id, platform, problem_key)
);
CREATE INDEX IF NOT EXISTS idx_solved_problems_platform_problem ON ojdata.solved_problems (platform, problem_key);

-- 6.3 ojdata.platform_stats（零假行；无流水平台只写汇总）
CREATE TABLE IF NOT EXISTS ojdata.platform_stats (
  user_id            uuid        NOT NULL,
  platform           text        NOT NULL CONSTRAINT ck_platform_stats_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  total_ac           bigint      NOT NULL DEFAULT 0,
  total_submits      bigint      NOT NULL DEFAULT 0,
  ac_submits         bigint      NOT NULL DEFAULT 0,
  recent_logs_source text,
  updated_at         timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, platform)
);

-- 6.4 ojdata.platform_daily_stats（不保留 ac_* 列：力扣日 AC 不可得）
CREATE TABLE IF NOT EXISTS ojdata.platform_daily_stats (
  user_id    uuid        NOT NULL,
  platform   text        NOT NULL CONSTRAINT ck_platform_daily_stats_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  stat_date  date        NOT NULL,
  submits    int         NOT NULL DEFAULT 0,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, platform, stat_date)
);
CREATE INDEX IF NOT EXISTS idx_platform_daily_stats_date_platform ON ojdata.platform_daily_stats (stat_date, platform);

-- 6.5 ojdata.contests（「我参加的」比赛元数据）
CREATE TABLE IF NOT EXISTS ojdata.contests (
  id                  uuid        PRIMARY KEY,
  platform            text        NOT NULL CONSTRAINT ck_contests_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  external_contest_id text        NOT NULL,
  name                text        NOT NULL,
  url                 text        NOT NULL DEFAULT '',
  start_at            timestamptz NOT NULL,
  end_at              timestamptz,
  total_count         int         NOT NULL DEFAULT 0,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_contests_platform_external UNIQUE (platform, external_contest_id)
);
CREATE INDEX IF NOT EXISTS idx_contests_start ON ojdata.contests (start_at DESC);
CREATE INDEX IF NOT EXISTS idx_contests_platform_start ON ojdata.contests (platform, start_at DESC);

-- 6.6 ojdata.contest_participations
CREATE TABLE IF NOT EXISTS ojdata.contest_participations (
  contest_id  uuid        NOT NULL CONSTRAINT fk_contest_participations_contest REFERENCES ojdata.contests(id) ON DELETE CASCADE,
  user_id     uuid        NOT NULL,
  rank        int         NOT NULL DEFAULT 0,
  ac_count    int         NOT NULL DEFAULT 0,
  total_count int         NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (contest_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_contest_participations_user ON ojdata.contest_participations (user_id);

-- 6.7 ojdata.contest_calendar（平台赛历；不存 raw，减少无消费者的大字段）
CREATE TABLE IF NOT EXISTS ojdata.contest_calendar (
  id                  uuid        PRIMARY KEY,
  platform            text        NOT NULL CONSTRAINT ck_contest_calendar_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  external_contest_id text        NOT NULL,
  title               text        NOT NULL,
  url                 text        NOT NULL DEFAULT '',
  start_at            timestamptz NOT NULL,
  duration_seconds    int         NOT NULL DEFAULT 0,
  end_at              timestamptz NOT NULL,
  rule_type           text        NOT NULL DEFAULT '',
  kind                text        NOT NULL DEFAULT '',
  source              text        NOT NULL DEFAULT '',
  first_seen_at       timestamptz NOT NULL DEFAULT now(),
  last_seen_at        timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_contest_calendar_platform_external UNIQUE (platform, external_contest_id)
);
CREATE INDEX IF NOT EXISTS idx_contest_calendar_start ON ojdata.contest_calendar (start_at);
CREATE INDEX IF NOT EXISTS idx_contest_calendar_platform_start ON ojdata.contest_calendar (platform, start_at);

-- 6.8 ojdata.ranking_snapshots（OJD 派生；每 60s 一轮，保留最近 2 轮 + 10 分钟 TTL）
CREATE TABLE IF NOT EXISTS ojdata.ranking_snapshots (
  id           uuid        PRIMARY KEY,
  scope_type   text        NOT NULL CONSTRAINT ck_ranking_snapshots_scope_type CHECK (scope_type IN ('GLOBAL','CLASS','TEAM')),
  scope_id     uuid,
  period       text        NOT NULL CONSTRAINT ck_ranking_snapshots_period CHECK (period IN ('CAREER','WEEK')),
  generated_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  CONSTRAINT ck_ranking_snapshots_scope_id CHECK ((scope_type = 'GLOBAL') = (scope_id IS NULL))
);
CREATE INDEX IF NOT EXISTS idx_ranking_snapshots_scope ON ojdata.ranking_snapshots (scope_type, scope_id, period, generated_at DESC);
CREATE INDEX IF NOT EXISTS idx_ranking_snapshots_expires ON ojdata.ranking_snapshots (expires_at);

-- 6.9 ojdata.ranking_entries
CREATE TABLE IF NOT EXISTS ojdata.ranking_entries (
  snapshot_id    uuid        NOT NULL CONSTRAINT fk_ranking_entries_snapshot REFERENCES ojdata.ranking_snapshots(id) ON DELETE CASCADE,
  rank           int         NOT NULL CONSTRAINT ck_ranking_entries_rank CHECK (rank > 0),
  user_id        uuid        NOT NULL,
  score          bigint      NOT NULL DEFAULT 0,
  week_score     bigint      NOT NULL DEFAULT 0,
  last_submit_at timestamptz,
  meta           jsonb,
  PRIMARY KEY (snapshot_id, user_id),
  CONSTRAINT uq_ranking_entries_snapshot_rank UNIQUE (snapshot_id, rank)
);
CREATE INDEX IF NOT EXISTS idx_ranking_entries_score ON ojdata.ranking_entries (snapshot_id, score DESC, user_id);
CREATE INDEX IF NOT EXISTS idx_ranking_entries_week_score ON ojdata.ranking_entries (snapshot_id, week_score DESC, user_id);

-- 6.10 ojdata.achievement_unlocks（后端计算并持久化；48 条规则目录见附录 G）
CREATE TABLE IF NOT EXISTS ojdata.achievement_unlocks (
  user_id         uuid        NOT NULL,
  achievement_key text        NOT NULL,
  rule_version    int         NOT NULL DEFAULT 1,
  unlocked_at     timestamptz NOT NULL,
  progress        int         NOT NULL DEFAULT 0,
  source          text        NOT NULL DEFAULT 'ALGO' CONSTRAINT ck_achievement_unlocks_source CHECK (source IN ('ALGO','ADMIN','BACKFILL')),
  computed_at     timestamptz NOT NULL DEFAULT now(),
  context         jsonb,
  PRIMARY KEY (user_id, achievement_key)
);
CREATE INDEX IF NOT EXISTS idx_achievement_unlocks_key ON ojdata.achievement_unlocks (achievement_key);

-- ============================================================================
-- 7. task（任务，5 表）
-- ============================================================================

-- 7.1 task.tasks（只归档不物理删；due_at > start_at）
CREATE TABLE IF NOT EXISTS task.tasks (
  id           uuid        PRIMARY KEY,
  title        text        NOT NULL CONSTRAINT ck_tasks_title_length CHECK (char_length(title) BETWEEN 1 AND 200),
  description  text,
  creator_id   uuid        NOT NULL,
  creator_role text        NOT NULL,
  start_at     timestamptz NOT NULL,
  due_at       timestamptz NOT NULL,
  status       text        NOT NULL CONSTRAINT ck_tasks_status CHECK (status IN ('ACTIVE','ARCHIVED')),
  archived_by  uuid,
  archived_at  timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_tasks_window CHECK (due_at > start_at)
);
CREATE INDEX IF NOT EXISTS idx_tasks_status_due ON task.tasks (status, due_at DESC);
CREATE INDEX IF NOT EXISTS idx_tasks_creator_status ON task.tasks (creator_id, status);

-- 7.2 task.task_items（PROBLEM/COUNT/MANUAL 三类形态互斥；唯一 (task_id,id) 供 checks 复合 FK）
CREATE TABLE IF NOT EXISTS task.task_items (
  id           uuid   PRIMARY KEY,
  task_id      uuid   NOT NULL CONSTRAINT fk_task_items_task REFERENCES task.tasks(id) ON DELETE CASCADE,
  type         text   NOT NULL CONSTRAINT ck_task_items_type CHECK (type IN ('PROBLEM','COUNT','MANUAL')),
  sort         int    NOT NULL DEFAULT 0,
  platform     text,
  problem_key  text,
  problem_name text,
  problem_url  text,
  target_count int,
  manual_title text,
  manual_desc  text,
  CONSTRAINT ck_task_items_shape CHECK (
    (type = 'PROBLEM'
      AND platform IS NOT NULL AND platform <> ''
      AND problem_key IS NOT NULL AND problem_key <> ''
      AND target_count IS NULL)
    OR (type = 'COUNT' AND target_count IS NOT NULL AND target_count > 0)
    OR (type = 'MANUAL' AND manual_title IS NOT NULL AND manual_title <> '')
  ),
  CONSTRAINT uq_task_items_task_id_id UNIQUE (task_id, id)
);
CREATE INDEX IF NOT EXISTS idx_task_items_task_sort ON task.task_items (task_id, sort);

-- 7.3 task.task_targets（班级/团队/用户混选；成员实时解析）
CREATE TABLE IF NOT EXISTS task.task_targets (
  id          uuid PRIMARY KEY,
  task_id     uuid NOT NULL CONSTRAINT fk_task_targets_task REFERENCES task.tasks(id) ON DELETE CASCADE,
  target_type text NOT NULL CONSTRAINT ck_task_targets_target_type CHECK (target_type IN ('CLASS','TEAM','USER')),
  target_id   uuid NOT NULL,
  CONSTRAINT uq_task_targets UNIQUE (task_id, target_type, target_id)
);

-- 7.4 task.task_checks（只存人工确认/覆盖，撤销 = 删行；复合 FK 保证 item 属于该 task）
CREATE TABLE IF NOT EXISTS task.task_checks (
  task_id    uuid        NOT NULL,
  item_id    uuid        NOT NULL,
  user_id    uuid        NOT NULL,
  checked_by uuid        NOT NULL,
  note       text,
  checked_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (item_id, user_id),
  CONSTRAINT fk_task_checks_item FOREIGN KEY (task_id, item_id)
    REFERENCES task.task_items (task_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_task_checks_task_user ON task.task_checks (task_id, user_id);

-- 7.5 task.task_archives（归档快照；ARCHIVED 任务的统计/进度/导出只读此快照）
CREATE TABLE IF NOT EXISTS task.task_archives (
  task_id     uuid        PRIMARY KEY,
  snapshot    jsonb       NOT NULL,
  archived_by uuid        NOT NULL,
  archived_at timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT fk_task_archives_task FOREIGN KEY (task_id) REFERENCES task.tasks(id) ON DELETE CASCADE
);

-- ============================================================================
-- 8. culture（文化，5 表）
-- ============================================================================

-- 8.1 culture.assets（图片元数据；文件本体在 DATA_DIR）
CREATE TABLE IF NOT EXISTS culture.assets (
  id            uuid        PRIMARY KEY,
  uploader_id   uuid        NOT NULL,
  stored_name   text        NOT NULL CONSTRAINT uq_culture_assets_stored_name UNIQUE,
  original_name text,
  mime          text        NOT NULL CONSTRAINT ck_culture_assets_mime CHECK (mime IN ('image/jpeg','image/png','image/webp')),
  size_bytes    int         NOT NULL CONSTRAINT ck_culture_assets_size_bytes CHECK (size_bytes > 0 AND size_bytes <= 2097152),
  created_at    timestamptz NOT NULL DEFAULT now()
);

-- 8.2 culture.articles（审核状态机 + 冗余计数；author_name 为删号后仍可展示的快照列）
CREATE TABLE IF NOT EXISTS culture.articles (
  id             uuid        PRIMARY KEY,
  category       text        NOT NULL CONSTRAINT ck_articles_category CHECK (category IN ('NEWS','NOTE','GALLERY','HONOR','CLUB')),
  status         text        NOT NULL CONSTRAINT ck_articles_status CHECK (status IN ('DRAFT','PENDING','PUBLISHED','REJECTED','ARCHIVED')),
  title          text        NOT NULL CONSTRAINT ck_articles_title_length CHECK (char_length(title) BETWEEN 1 AND 200),
  summary        text,
  content_md     text,
  cover_asset_id uuid,
  author_id      uuid        NOT NULL,
  author_name    text        NOT NULL DEFAULT '',
  pinned         boolean     NOT NULL DEFAULT false,
  published_at   timestamptz,
  reviewer_id    uuid,
  reject_reason  text,
  view_count     int         NOT NULL DEFAULT 0 CONSTRAINT ck_articles_view_count CHECK (view_count >= 0),
  like_count     int         NOT NULL DEFAULT 0 CONSTRAINT ck_articles_like_count CHECK (like_count >= 0),
  favorite_count int         NOT NULL DEFAULT 0 CONSTRAINT ck_articles_favorite_count CHECK (favorite_count >= 0),
  tags           text[]      NOT NULL DEFAULT '{}',
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_articles_list ON culture.articles (status, category, pinned DESC, published_at DESC);
CREATE INDEX IF NOT EXISTS idx_articles_author ON culture.articles (author_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_articles_pending ON culture.articles (status) WHERE status = 'PENDING';

-- 8.3 culture.likes
CREATE TABLE IF NOT EXISTS culture.likes (
  article_id uuid        NOT NULL CONSTRAINT fk_likes_article REFERENCES culture.articles(id) ON DELETE CASCADE,
  user_id    uuid        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_likes_user ON culture.likes (user_id);

-- 8.4 culture.favorites
CREATE TABLE IF NOT EXISTS culture.favorites (
  article_id uuid        NOT NULL CONSTRAINT fk_favorites_article REFERENCES culture.articles(id) ON DELETE CASCADE,
  user_id    uuid        NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (article_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_favorites_user ON culture.favorites (user_id);

-- 8.5 culture.honors（结构化荣誉墙；成员 uuid[]）
CREATE TABLE IF NOT EXISTS culture.honors (
  id                   uuid        PRIMARY KEY,
  contest_name         text        NOT NULL,
  award_level          text        NOT NULL,
  member_user_ids      uuid[]      NOT NULL DEFAULT '{}',
  awarded_on           date,
  certificate_asset_id uuid,
  article_id           uuid,
  link                 text,
  created_by           uuid        NOT NULL,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_honors_awarded_on ON culture.honors (awarded_on DESC);

-- ============================================================================
-- 9. content（内容，5 表）
-- ============================================================================

-- 9.1 content.bulletins（content_md 为 Markdown 源，前端 marked+DOMPurify 渲染）
CREATE TABLE IF NOT EXISTS content.bulletins (
  id          uuid        PRIMARY KEY,
  title       text        NOT NULL,
  content_md  text        NOT NULL,
  is_pinned   boolean     NOT NULL DEFAULT false,
  author_id   uuid        NOT NULL,
  author_name text        NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_bulletins_pinned_created ON content.bulletins (is_pinned DESC, created_at DESC);

-- 9.2 content.conversations（私信会话；user_a_id < user_b_id 规范化，一把锁唯一）
CREATE TABLE IF NOT EXISTS content.conversations (
  id              uuid        PRIMARY KEY,
  user_a_id       uuid        NOT NULL,
  user_b_id       uuid        NOT NULL,
  last_message_at timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT ck_conversations_user_order CHECK (user_a_id < user_b_id),
  CONSTRAINT uq_conversations_pair UNIQUE (user_a_id, user_b_id)
);
CREATE INDEX IF NOT EXISTS idx_conversations_user_a ON content.conversations (user_a_id, last_message_at DESC);
CREATE INDEX IF NOT EXISTS idx_conversations_user_b ON content.conversations (user_b_id, last_message_at DESC);

-- 9.3 content.messages（body 1..2000）
CREATE TABLE IF NOT EXISTS content.messages (
  id              uuid        PRIMARY KEY,
  conversation_id uuid        NOT NULL CONSTRAINT fk_messages_conversation REFERENCES content.conversations(id) ON DELETE CASCADE,
  sender_id       uuid        NOT NULL,
  receiver_id     uuid        NOT NULL,
  body            text        NOT NULL CONSTRAINT ck_messages_body_length CHECK (char_length(body) BETWEEN 1 AND 2000),
  read_at         timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_messages_conversation_created ON content.messages (conversation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_messages_receiver_unread ON content.messages (receiver_id) WHERE read_at IS NULL;

-- 9.4 content.broadcasts（群发主体；不 fan-out 成私信）
CREATE TABLE IF NOT EXISTS content.broadcasts (
  id          uuid        PRIMARY KEY,
  author_id   uuid        NOT NULL,
  author_name text        NOT NULL DEFAULT '',
  title       text        NOT NULL,
  body        text        NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- 9.5 content.broadcast_deliveries（群发投递记录）
CREATE TABLE IF NOT EXISTS content.broadcast_deliveries (
  broadcast_id uuid        NOT NULL CONSTRAINT fk_broadcast_deliveries_broadcast REFERENCES content.broadcasts(id) ON DELETE CASCADE,
  user_id      uuid        NOT NULL,
  read_at      timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (broadcast_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_broadcast_deliveries_user_unread ON content.broadcast_deliveries (user_id, read_at) WHERE read_at IS NULL;

-- ============================================================================
-- 10. export（导出，1 表）
-- ============================================================================

-- 10.1 export.export_jobs（幂等唯一来源是 platform.idempotency_keys，本表不存 idempotency_key）
CREATE TABLE IF NOT EXISTS export.export_jobs (
  id             uuid        PRIMARY KEY,
  requester_id   uuid        NOT NULL,
  target_type    text        NOT NULL CONSTRAINT ck_export_jobs_target_type CHECK (target_type IN ('USER','CLASS','TEAM','TASK')),
  target_id      uuid,
  format         text        NOT NULL CONSTRAINT ck_export_jobs_format CHECK (format IN ('CSV','TXT')),
  package_format text        NOT NULL CONSTRAINT ck_export_jobs_package_format CHECK (package_format IN ('SINGLE_FILE','ZIP')),
  options        jsonb       NOT NULL DEFAULT '{}',
  status         text        NOT NULL CONSTRAINT ck_export_jobs_status CHECK (status IN ('QUEUED','RUNNING','SUCCEEDED','FAILED')),
  rows           bigint      NOT NULL DEFAULT 0,
  students       int         NOT NULL DEFAULT 0 CONSTRAINT ck_export_jobs_students CHECK (students >= 0 AND students <= 300),
  bytes          bigint      NOT NULL DEFAULT 0,
  file_path      text,
  error_code     text,
  error_message  text,
  river_job_id   bigint,
  created_at     timestamptz NOT NULL DEFAULT now(),
  started_at     timestamptz,
  finished_at    timestamptz,
  expires_at     timestamptz
);
CREATE INDEX IF NOT EXISTS idx_export_jobs_requester_created ON export.export_jobs (requester_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_export_jobs_status ON export.export_jobs (status);
CREATE INDEX IF NOT EXISTS idx_export_jobs_expires ON export.export_jobs (expires_at);

-- ============================================================================
-- 11. ops（运维/审计，2 表）
-- ============================================================================

-- 11.1 ops.operation_logs（唯一审计表；detail 脱敏；actor_name 为快照列；长期保留（不自动删除））
CREATE TABLE IF NOT EXISTS ops.operation_logs (
  id          uuid        PRIMARY KEY,
  actor_id    uuid,
  actor_name  text        NOT NULL DEFAULT '',
  actor_role  text,
  action      text        NOT NULL,
  target_type text,
  target_id   text,
  detail      jsonb       NOT NULL DEFAULT '{}',
  request_id  text,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_operation_logs_created ON ops.operation_logs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_operation_logs_actor_created ON ops.operation_logs (actor_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_operation_logs_action_created ON ops.operation_logs (action, created_at DESC);

-- 11.2 ops.system_configs（教师邀请码等配置；读方经 ADM config.Reader）
CREATE TABLE IF NOT EXISTS ops.system_configs (
  key        text        PRIMARY KEY,
  value      jsonb       NOT NULL,
  updated_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now()
);
