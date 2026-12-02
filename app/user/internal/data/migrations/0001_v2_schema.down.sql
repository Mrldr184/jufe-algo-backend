-- 0001_v2_schema down（algo_user 库）
-- 本迁移在「业务数据为空」窗口内完成 user 库归一化：兼容旧版 GORM 自动建表结构并补齐
-- token_version / expires_at 与目标索引。回滚口径：删除本迁移新增的索引、列与表；
-- 旧版自动建表的松散结构不重建（如需回到旧结构，请回退旧版本二进制或手工重建）。
-- 说明：groups id=0 是系统保留的「未分组」记录，随 groups 表一并删除；重新执行 up 会再次幂等插入。
DROP INDEX IF EXISTS uq_users_username_active;
DROP INDEX IF EXISTS idx_users_group_id;
DROP INDEX IF EXISTS idx_users_deleted_at;
ALTER TABLE IF EXISTS users DROP COLUMN IF EXISTS token_version;

DROP INDEX IF EXISTS uq_group_invites_pending;
DROP INDEX IF EXISTS idx_group_invites_invitee_status;
DROP INDEX IF EXISTS idx_group_invites_deleted_at;
ALTER TABLE IF EXISTS group_invites DROP COLUMN IF EXISTS expires_at;

DROP INDEX IF EXISTS uq_system_configs_key;
DROP INDEX IF EXISTS uq_dm_threads_pair_key;
DROP INDEX IF EXISTS idx_dm_threads_user_a;
DROP INDEX IF EXISTS idx_dm_threads_user_b;
DROP INDEX IF EXISTS idx_dm_thread_id_desc;
DROP INDEX IF EXISTS idx_dm_receiver_unread;
DROP INDEX IF EXISTS idx_groups_deleted_at;
DROP INDEX IF EXISTS idx_user_oplogs_action_created;
DROP INDEX IF EXISTS idx_user_oplogs_created;

DROP TABLE IF EXISTS operation_logs CASCADE;
DROP TABLE IF EXISTS system_configs CASCADE;
DROP TABLE IF EXISTS direct_messages CASCADE;
DROP TABLE IF EXISTS direct_message_threads CASCADE;
DROP TABLE IF EXISTS group_invites CASCADE;
DROP TABLE IF EXISTS users CASCADE;
DROP TABLE IF EXISTS groups CASCADE;
