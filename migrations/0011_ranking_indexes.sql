-- 0011_ranking_indexes：二期 B5 统计与排行榜辅助索引（spec §10 / §13.1）
--
-- 设计要点：
--   1. 榜单/班级详情的聚合 SQL 已把成员 user_id 集合下推到 CTE（`WHERE user_id IN (...)`），
--      因此只需要「按 user_id 收敛」的索引；这里补两条与查询形态一一对应的索引：
--      - idx_submit_logs_user_time_ac：submit_logs 的 AC 部分索引。本周 AC（mode=user 的
--        period.ac.thisWeek、班级/团队本周 AC）与班级详情近 365 天每日 AC 只关心 verdict='AC'
--        的行；部分索引比全量索引小，配合已有 INCLUDE 列可继续 Index Only Scan。
--      - idx_users_ranking_eligible：users 的榜单参与者部分覆盖索引。user 榜每 60s 回源一次
--        「未删除 + role_id<>3 + is_test=false + status='active'」的用户快照；随历史账号
--        （离校/软删/测试号）累积，部分索引让快照扫描面始终只覆盖参与榜单的用户，且
--        INCLUDE 覆盖展示列，避免回表。用户表本身很小，索引主要起「口径固化 + 防退化」作用。
--   2. 班级/团队榜不再 JOIN users/classes/teams（走 contracts.OrgBridge 快照），不需要为
--      classes/team_members 新建索引：0007 已有 idx_users_class_id / idx_users_elective_class_id，
--      0008 已有 team_members 主键 (team_id,user_id) 与 uq_team_members_one_team(user_id)。
--   3. 幂等：CREATE INDEX IF NOT EXISTS；post-check DO 块显式校验两条索引存在。
--      Down 仅用于空库/测试库对称性验证（生产回滚走 DB dump + 回退二进制）。
--
-- +goose Up

-- 1. submit_logs 的 AC 部分索引：服务排行榜 AC 窗口与班级每日 AC 序列（Index Only Scan）。
CREATE INDEX IF NOT EXISTS idx_submit_logs_user_time_ac
  ON submit_logs (user_id, time DESC)
  INCLUDE (platform, problem_key)
  WHERE verdict = 'AC';

-- 2. users 的榜单参与者部分覆盖索引：服务 user/class/team 榜的组织快照查询。
CREATE INDEX IF NOT EXISTS idx_users_ranking_eligible
  ON users (id)
  INCLUDE (username, name, avatar, role_id, status, is_test, class_id, elective_class_id)
  WHERE deleted_at IS NULL AND role_id <> 3 AND is_test = FALSE AND status = 'active';

-- 迁移后置校验：确认两条索引已生效。
-- +goose StatementBegin
DO $$
BEGIN
  IF to_regclass('public.idx_submit_logs_user_time_ac') IS NULL THEN
    RAISE EXCEPTION '0011 migration verification failed: idx_submit_logs_user_time_ac is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_submit_logs_user_time_ac'
  ) THEN
    RAISE EXCEPTION '0011 migration verification failed: idx_submit_logs_user_time_ac is not a valid index';
  END IF;

  IF to_regclass('public.idx_users_ranking_eligible') IS NULL THEN
    RAISE EXCEPTION '0011 migration verification failed: idx_users_ranking_eligible is missing';
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_indexes
     WHERE schemaname = 'public' AND indexname = 'idx_users_ranking_eligible'
  ) THEN
    RAISE EXCEPTION '0011 migration verification failed: idx_users_ranking_eligible is not a valid index';
  END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- 仅用于空库/测试库迁移对称性验证；生产回滚走 DB dump + 回退二进制。
DROP INDEX IF EXISTS idx_users_ranking_eligible;
DROP INDEX IF EXISTS idx_submit_logs_user_time_ac;
