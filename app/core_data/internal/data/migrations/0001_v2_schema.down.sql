-- 0001_v2_schema down（algo_core_data 库）
-- 本迁移在空表断言通过后对旧版自动建表做了干净重建（DROP 后按 v2 结构重建）。
-- 回滚口径：直接删除 v2 表；旧版表结构不重建（业务数据为空，
-- 如需回退请回退旧版本二进制或手工重建）。
DROP TABLE IF EXISTS contest_participations CASCADE;
DROP TABLE IF EXISTS contests CASCADE;
DROP TABLE IF EXISTS user_solved_problems CASCADE;
DROP TABLE IF EXISTS submit_logs CASCADE;
DROP TABLE IF EXISTS spider_refresh_jobs CASCADE;
DROP TABLE IF EXISTS spider_sync_statuses CASCADE;
DROP TABLE IF EXISTS platforms CASCADE;

-- 以下三张表在 v2 之前已存在，仅回滚本迁移新增的索引，保留表与既有数据。
DROP INDEX IF EXISTS idx_bulletins_pin_created;
DROP INDEX IF EXISTS idx_feature_snapshots_kind_gen;
DROP INDEX IF EXISTS idx_core_oplogs_action_created;
DROP INDEX IF EXISTS idx_core_oplogs_created;
