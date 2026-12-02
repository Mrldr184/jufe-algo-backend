-- 1. groups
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

-- 幂等保障 id=0 的"未分组"系统记录，防止新用户注册外键失败
INSERT INTO groups (id, name, describe, avatar, owner_id, created_at, updated_at)
VALUES (0, '未分组', '系统默认未分组', '', 0, NOW(), NOW())
ON CONFLICT (id) DO NOTHING;

-- 2. users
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
ALTER TABLE users ADD COLUMN IF NOT EXISTS token_version INT NOT NULL DEFAULT 1;
CREATE INDEX IF NOT EXISTS idx_users_deleted_at ON users (deleted_at);
CREATE INDEX IF NOT EXISTS idx_users_group_id ON users (group_id) WHERE deleted_at IS NULL;

-- 软删除安全的部分唯一索引（兼顾大小写防撞车）
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_username_active
  ON users (LOWER(username))
  WHERE deleted_at IS NULL;

-- 3. group_invites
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
ALTER TABLE group_invites ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '7 days');
CREATE INDEX IF NOT EXISTS idx_group_invites_deleted_at ON group_invites (deleted_at);
CREATE INDEX IF NOT EXISTS idx_group_invites_invitee_status ON group_invites (invitee_id, status) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_group_invites_pending
  ON group_invites (group_id, invitee_id)
  WHERE status = 'pending' AND deleted_at IS NULL;

-- 4. direct_message_threads & direct_messages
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

-- 5. system_configs & operation_logs
CREATE TABLE IF NOT EXISTS system_configs (
  id         BIGSERIAL    PRIMARY KEY,
  created_at TIMESTAMPTZ,
  updated_at TIMESTAMPTZ,
  deleted_at TIMESTAMPTZ,
  key        VARCHAR(128) NOT NULL,
  value      TEXT         NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_system_configs_key ON system_configs (key) WHERE deleted_at IS NULL;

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
CREATE INDEX IF NOT EXISTS idx_user_oplogs_action_created ON operation_logs (action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_oplogs_created ON operation_logs (created_at DESC);
