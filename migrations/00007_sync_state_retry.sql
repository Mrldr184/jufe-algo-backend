-- 00007_sync_state_retry：同步失败的指数退避与「需重绑」标记（08 §2.7-5）
--
-- 背景：oj.sync_states 缺少「下次可以再试」的位置，周期扫描只能按 6h 到期窗口反复
--   重新建单——从未成功过的绑定每小时都会被扫到一次（≈24 条/天/人），作业页刷屏。
--
-- 口径：
--   · next_retry_at：失败后由抓取管线写入（1h/2h/4h/8h/16h/24h 上限，见
--     domain.RetryDelay）；成功、换绑（MarkPendingFullSync）时清空；
--     周期扫描只选 next_retry_at 已到期（或为 NULL）的行。
--   · needs_rebind：永久错误（平台账号不存在/账号格式非法）置 true——这类绑定重试
--     永远不会成功，周期扫描跳过它，等用户换绑；换绑或成功同步后清除。
--   · 两列只影响 CRON 扫描；BIND/MANUAL/REBUILD 作业直接入队，语义不变。
--
-- 幂等：ADD COLUMN IF NOT EXISTS；重复执行不报错。
-- 迁移不写 Down 段；上线前备份 + 预演（ADR-021）。

-- +goose Up
ALTER TABLE oj.sync_states
  ADD COLUMN IF NOT EXISTS next_retry_at timestamptz,
  ADD COLUMN IF NOT EXISTS needs_rebind  boolean NOT NULL DEFAULT false;
