-- 0003_feature_snapshot_source_hash_text：把 feature_snapshots.source_hash 从 VARCHAR(128) 扩为 TEXT
--
-- 原因：训练周报 / 成就快照的 source_hash 由前端拼接全部平台指标（含未绑定平台的 undefined 占位），
-- 真实用户绑定多个平台后长度会超过 128，触发 SQLSTATE 22001（value too long for type character varying(128)），
-- 导致 SaveFeatureSnapshot 持续失败、快照无法落库。该表只存快照摘要，扩为 TEXT 无额外索引/查询代价。
--
-- 回滚红线：本迁移为兼容增量，异常回滚只回退二进制程序，不执行 Down 段。

-- +goose Up
-- +goose StatementBegin
ALTER TABLE feature_snapshots ALTER COLUMN source_hash TYPE TEXT;
-- +goose StatementEnd

-- 迁移后置校验：确认列类型已为 TEXT
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_schema = 'public'
      AND table_name = 'feature_snapshots'
      AND column_name = 'source_hash'
      AND data_type = 'text'
  ) THEN
    RAISE EXCEPTION '0003 migration verification failed: feature_snapshots.source_hash is not TEXT';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；若表中已有 >128 字符的 source_hash，生产执行本段会失败。
-- +goose StatementBegin
ALTER TABLE feature_snapshots ALTER COLUMN source_hash TYPE VARCHAR(128);
-- +goose StatementEnd