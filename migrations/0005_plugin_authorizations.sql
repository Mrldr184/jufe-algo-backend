-- 0005_plugin_authorizations：阶段 2 洛谷/QOJ 浏览器插件授权表
--
-- 设计要点：
--   1. 一次「插件授权」对应一行：用户在 JUXFE 页面确认授权后，插件用短期 token 调用同步接口，
--      服务端只落 token_hash（不存明文），支持按 expires_at 过期、按 revoked_at 撤销。
--   2. token_hash 全局唯一，用于按 token 反查授权；(user_id, provider) 索引支撑「我的设备」列表
--      与同平台授权数限制；(expires_at)/(revoked_at) 支撑过期清理与撤销查询。
--   3. 字段与 goalgo 参考实现对齐：provider/platform/oj_uid/client_kind/client_version/
--      risk_version/scope；后续协议演进只增列不删列。
--   4. 回滚红线：本迁移只增表，不删任何既有数据；生产异常回滚只回退二进制程序，不执行 Down 段。
--
-- 版本说明：0003/0004 已被阶段 1 占用（source_hash→TEXT、角色编号互换），阶段 2 迁移从 0005 起编号。

-- +goose Up

-- 1. plugin_authorizations（插件授权：一授权一 token，只存哈希，可过期/撤销）
CREATE TABLE IF NOT EXISTS plugin_authorizations (
  id             BIGSERIAL    PRIMARY KEY,
  user_id        BIGINT       NOT NULL,
  provider       VARCHAR(16)  NOT NULL,
  platform       VARCHAR(16)  NOT NULL,
  oj_uid         VARCHAR(64)  NOT NULL DEFAULT '',
  client_kind    VARCHAR(32)  NOT NULL DEFAULT '',
  client_version VARCHAR(32)  NOT NULL DEFAULT '',
  token_hash     VARCHAR(80)  NOT NULL UNIQUE,
  risk_version   VARCHAR(32)  NOT NULL DEFAULT '',
  scope          VARCHAR(64)  NOT NULL DEFAULT '',
  accepted_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  expires_at     TIMESTAMPTZ  NOT NULL,
  last_used_at   TIMESTAMPTZ,
  revoked_at     TIMESTAMPTZ,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
  updated_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- 查询索引：按用户+平台列设备、按过期时间清理、按撤销状态过滤
CREATE INDEX IF NOT EXISTS idx_plugin_auth_user_provider
  ON plugin_authorizations (user_id, provider);
CREATE INDEX IF NOT EXISTS idx_plugin_auth_expires_at
  ON plugin_authorizations (expires_at);
CREATE INDEX IF NOT EXISTS idx_plugin_auth_revoked_at
  ON plugin_authorizations (revoked_at);

-- 迁移后置校验：确认表、token_hash 唯一约束与三个索引均已生效
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.plugin_authorizations') IS NULL THEN
    RAISE EXCEPTION '0005 migration verification failed: plugin_authorizations is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'plugin_authorizations'
       AND column_name = 'token_hash'
  ) OR NOT EXISTS (
    SELECT 1 FROM information_schema.columns
     WHERE table_schema = 'public'
       AND table_name = 'plugin_authorizations'
       AND column_name = 'expires_at'
       AND is_nullable = 'NO'
  ) THEN
    RAISE EXCEPTION '0005 migration verification failed: token_hash/expires_at column is missing';
  END IF;
  IF NOT EXISTS (
    SELECT 1
      FROM pg_constraint c
      JOIN pg_attribute a
        ON a.attrelid = c.conrelid
       AND a.attnum = ANY (c.conkey)
       AND NOT a.attisdropped
     WHERE c.conrelid = to_regclass('public.plugin_authorizations')
       AND c.contype = 'u'
       AND a.attname = 'token_hash'
  ) THEN
    RAISE EXCEPTION '0005 migration verification failed: token_hash unique constraint is missing';
  END IF;
  IF to_regclass('public.idx_plugin_auth_user_provider') IS NULL
     OR to_regclass('public.idx_plugin_auth_expires_at') IS NULL
     OR to_regclass('public.idx_plugin_auth_revoked_at') IS NULL THEN
    RAISE EXCEPTION '0005 migration verification failed: plugin_authorizations indexes are missing';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚只回退二进制程序，严禁执行本段。
DROP TABLE IF EXISTS plugin_authorizations CASCADE;
