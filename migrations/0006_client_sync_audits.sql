-- 0006_client_sync_audits：阶段 2 插件同步会话审计、分页回执与全量完成标记
--
-- 设计要点：
--   1. client_sync_audits：一次同步会话一行（session_id 为客户端生成的幂等键），记录
--      授权/绑定、进度计数、restart 次数、错误码与保留期；retention_until 供维护 worker
--      按保留期清理，避免审计表无限膨胀。
--   2. client_sync_page_receipts：分页幂等回执（session_id+restart+page 主键）。同一页重复上传时
--      直接回放 digest/response_json，保证 asynq 至少一次投递与客户端重试都不会重复写提交。
--   3. platforms.client_sync_completed_at：记录某绑定首次/最近一次全量同步完成时间，
--      供「首次全量 vs 每小时增量」判断，与 0002 的 client_sync_head_submit_id 互补。
--   4. 回滚红线：只增表/只增列，不删既有数据；生产异常回滚只回退二进制程序，不执行 Down 段。

-- +goose Up

-- 1. client_sync_audits（同步会话审计：一行一会话，含进度/错误/保留期）
CREATE TABLE IF NOT EXISTS client_sync_audits (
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
  processed_pages   INT         NOT NULL DEFAULT 0 CHECK (processed_pages >= 0),
  remote_count      INT         NOT NULL DEFAULT 0 CHECK (remote_count >= 0),
  inserted          INT         NOT NULL DEFAULT 0 CHECK (inserted >= 0),
  restart_count     INT         NOT NULL DEFAULT 0 CHECK (restart_count >= 0),
  error_code        VARCHAR(64) NOT NULL DEFAULT '',
  error_message     TEXT        NOT NULL DEFAULT ''
);

-- 清理 worker 按 retention_until 过期清理；「我的同步记录」按用户+时间倒序；按授权反查会话
CREATE INDEX IF NOT EXISTS idx_client_sync_audits_retention
  ON client_sync_audits (retention_until);
CREATE INDEX IF NOT EXISTS idx_client_sync_audits_user_started
  ON client_sync_audits (user_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_client_sync_audits_authorization
  ON client_sync_audits (authorization_id);

-- 2. client_sync_page_receipts（分页幂等回执：同会话同 restart 同页只允许一条）
CREATE TABLE IF NOT EXISTS client_sync_page_receipts (
  session_id    VARCHAR(64) NOT NULL REFERENCES client_sync_audits(session_id) ON DELETE CASCADE,
  restart       SMALLINT    NOT NULL CHECK (restart >= 0),
  page          INT         NOT NULL CHECK (page >= 0),
  digest        VARCHAR(64) NOT NULL,
  response_json JSONB       NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (session_id, restart, page)
);

-- 3. platforms 增加客户端全量同步完成时间（与 0002 的断点列互补）
ALTER TABLE platforms
  ADD COLUMN IF NOT EXISTS client_sync_completed_at TIMESTAMPTZ;

-- 迁移后置校验：两张表、分页主键、级联外键、保留期非空与 platforms 新列均已生效
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.client_sync_audits') IS NULL
     OR to_regclass('public.client_sync_page_receipts') IS NULL THEN
    RAISE EXCEPTION '0006 migration verification failed: client sync tables are missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'client_sync_audits'
       AND column_name = 'retention_until'
       AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0006 migration verification failed: client_sync_audits.retention_until is missing or nullable';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'client_sync_page_receipts'
       AND column_name = 'response_json'
       AND udt_name = 'jsonb'
  ) THEN
    RAISE EXCEPTION '0006 migration verification failed: client_sync_page_receipts.response_json is missing or not JSONB';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = to_regclass('public.client_sync_page_receipts')
       AND contype = 'p'
  ) THEN
    RAISE EXCEPTION '0006 migration verification failed: client_sync_page_receipts primary key is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conrelid = to_regclass('public.client_sync_page_receipts')
       AND contype = 'f'
       AND confdeltype = 'c'
  ) THEN
    RAISE EXCEPTION '0006 migration verification failed: client_sync_page_receipts cascade FK is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'platforms'
       AND column_name = 'client_sync_completed_at'
  ) THEN
    RAISE EXCEPTION '0006 migration verification failed: platforms.client_sync_completed_at is missing';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚只回退二进制程序，严禁执行本段。
ALTER TABLE platforms DROP COLUMN IF EXISTS client_sync_completed_at;
DROP TABLE IF EXISTS client_sync_page_receipts CASCADE;
DROP TABLE IF EXISTS client_sync_audits CASCADE;
