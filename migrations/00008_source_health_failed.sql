-- 00008_source_health_failed：数据源探测的连续失败计数（08 §2.7-8）
--
-- 背景：探测失败此前只把状态记成 unknown 且不留计数，于是「源一直在超时/被墙」和
--   「源正常但确实没新数据」在库里长得一样；一旦连 last_upstream_at 都没有（全新部署
--   或镜像长期不可达），闸门永远不会升级成 stale，只剩一个不动的 checked_at。
--
-- 口径：
--   · consecutive_failed：连续探测失败次数，探测成功（有数据/空窗口）即清零；
--     达到 domain.SourceHealthConfig.FailureThreshold（默认 3）判 stale。
--   · 每次探测（成功/空/失败）都写 checked_at：它是「探测还在不在跑」的唯一证据。
--   · 只影响上游新鲜度闸门；同步管线的抓取语义不变（失败仍只记 unknown、不阻塞同步）。
--
-- 幂等：ADD COLUMN IF NOT EXISTS；重复执行不报错。
-- 迁移不写 Down 段；上线前备份 + 预演（ADR-021）。

-- +goose Up
ALTER TABLE oj.source_health
  ADD COLUMN IF NOT EXISTS consecutive_failed integer NOT NULL DEFAULT 0;
