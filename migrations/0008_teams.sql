-- 0008_teams：二期团队系统（申请制；spec §7 / §13.1）
--
-- 设计要点：
--   1. teams：status=active|disbanded；队名 LOWER(name) 唯一但只约束 active——
--      解散后队名可复用，且历史解散团队保留可查（成员行已删除）。
--   2. team_members：主键 (team_id,user_id)；user_id 上再建唯一索引实现「一人同时只能进 1 个团队」。
--      含队长共 10 人的上限由 service 在 teams 行 SELECT FOR UPDATE 的事务里校验（并发安全）。
--   3. team_applications：入队只有申请制（无邀请/无黑名单）；同队同人只允许一条 pending
--      （pending 部分唯一索引），被拒/被取消后可再次申请。
--      viewed_by_applicant 供学生端团队红点：审批结果（approved/rejected）未读时计数。
--      解散/移出/退出在同一事务内删除 team_members 行并取消 pending，避免 user_id 唯一索引
--      让被解散/被移出的同学永远无法加入新队。
--   4. 幂等：CREATE TABLE IF NOT EXISTS / CREATE [UNIQUE] INDEX IF NOT EXISTS；
--      post-check DO 块显式校验表、列、主键与索引。
--   5. Down 仅用于空库/测试库对称性验证；生产回滚走 DB dump + 回退二进制（spec §15.3）。

-- +goose Up

-- 1. teams：团队主体；leader_id 是逻辑组长（成员角色另存 team_members.role=leader）
CREATE TABLE IF NOT EXISTS teams (
  id           BIGSERIAL    PRIMARY KEY,
  name         VARCHAR(64)  NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 64),
  intro        TEXT         NOT NULL DEFAULT '',
  announcement TEXT         NOT NULL DEFAULT '',
  leader_id    BIGINT       NOT NULL,
  status       VARCHAR(16)  NOT NULL DEFAULT 'active' CHECK (status IN ('active','disbanded')),
  created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
-- 队名在 active 团队内不区分大小写唯一：表达式索引 + 部分谓词，解散团队不参与重名校验。
CREATE UNIQUE INDEX IF NOT EXISTS uq_teams_name_active ON teams (LOWER(name)) WHERE status = 'active';
-- spec §13.1 明确要求：按组长过滤的索引仅覆盖 active 团队。
CREATE INDEX IF NOT EXISTS idx_teams_leader ON teams (leader_id) WHERE status = 'active';

-- 2. team_members：一人一队（user_id 唯一）；团队内角色 leader|member
CREATE TABLE IF NOT EXISTS team_members (
  team_id   BIGINT      NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  user_id   BIGINT      NOT NULL,
  role      VARCHAR(16) NOT NULL DEFAULT 'member' CHECK (role IN ('leader','member')),
  joined_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (team_id, user_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_team_members_one_team ON team_members (user_id);

-- 3. team_applications：申请制入队；pending 部分唯一；viewed_by_applicant 供红点
CREATE TABLE IF NOT EXISTS team_applications (
  id                  BIGSERIAL   PRIMARY KEY,
  team_id             BIGINT      NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
  user_id             BIGINT      NOT NULL,
  reason              TEXT        NOT NULL DEFAULT '',
  status              VARCHAR(16) NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending','approved','rejected','cancelled')),
  viewed_by_applicant BOOLEAN     NOT NULL DEFAULT FALSE,
  reviewer_id         BIGINT      NOT NULL DEFAULT 0,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  reviewed_at         TIMESTAMPTZ
);
-- 同队同人只能有一条待审申请；被拒/取消后可再次申请。
CREATE UNIQUE INDEX IF NOT EXISTS uq_team_app_pending
  ON team_applications (team_id, user_id) WHERE status = 'pending';
-- 组长待审批列表 / 申请人历史 / 红点未读结果
CREATE INDEX IF NOT EXISTS idx_team_apps_team_status ON team_applications (team_id, status, id DESC);
CREATE INDEX IF NOT EXISTS idx_team_apps_user ON team_applications (user_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_team_apps_user_unread
  ON team_applications (user_id) WHERE viewed_by_applicant = FALSE AND status IN ('approved','rejected');

-- 4. 迁移后置校验（表 / 列 / 主键 / 部分唯一索引 / 组长索引）
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.teams') IS NULL
     OR to_regclass('public.team_members') IS NULL
     OR to_regclass('public.team_applications') IS NULL THEN
    RAISE EXCEPTION '0008 migration verification failed: teams tables are missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'teams'
       AND column_name = 'leader_id' AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: teams.leader_id is missing or nullable';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public' AND table_name = 'team_applications'
       AND column_name = 'viewed_by_applicant' AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: team_applications.viewed_by_applicant is missing or nullable';
  END IF;

  -- team_members 主键必须是 (team_id,user_id) 两列。
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = 'public.team_members'::regclass
       AND contype = 'p'
       AND array_length(conkey, 1) = 2
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: team_members primary key (team_id,user_id) is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'uq_teams_name_active'
       AND indexdef ILIKE '%lower%'
       AND indexdef ILIKE '%name%'
       AND indexdef ILIKE '%active%'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: uq_teams_name_active is missing or malformed';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_teams_leader'
       AND indexdef ILIKE '%leader_id%'
       AND indexdef ILIKE '%active%'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: idx_teams_leader is missing or malformed';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'uq_team_members_one_team'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: uq_team_members_one_team is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'uq_team_app_pending'
       AND indexdef ILIKE '%pending%'
  ) THEN
    RAISE EXCEPTION '0008 migration verification failed: uq_team_app_pending is missing or malformed';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚走 DB dump + 回退二进制。
DROP TABLE IF EXISTS team_applications CASCADE;
DROP TABLE IF EXISTS team_members CASCADE;
DROP TABLE IF EXISTS teams CASCADE;
