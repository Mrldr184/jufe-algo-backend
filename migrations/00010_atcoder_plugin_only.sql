-- 00010_atcoder_plugin_only：AtCoder 改为浏览器插件同步（《数据从哪里来》）
--
-- 背景：AtCoder 官方/镜像数据源停更后改为由浏览器插件同步（与洛谷/QOJ 同链路），
--   服务端不再抓取 AtCoder。历史 SERVER 绑定和未完成的服务端同步作业需要清理，
--   否则到期扫描/在途作业会持续按服务端模式失败。
--
-- 口径：
--   · plugin_authorizations.platform CHECK 允许 ATCODER，插件授权/同步会话可落库。
--     （plugin_sync_sessions/plugin_sync_runs 的 CHECK 在 00001 已含 ATCODER。）
--   · 未完成的 ATCODER sync_jobs（QUEUED/RUNNING）置 FAILED + SYNC_MODE_PLUGIN，释放
--     活跃唯一键；未开始的 River 投递读到终态会幂等空转，后续不再按服务端重试。
--   · 删除现存 ATCODER platform_accounts 行（sync_states 通过 FK ON DELETE CASCADE
--     随之删除）；旧的 ojdata.submissions 事实保留。用户需按插件平台重新绑定。
--   · 删除 ATCODER source_health 行：服务端不再探测该上游（赛历仍保留官方源）。
--   · 约束重建可重复执行；数据清理只适用于升级时清理旧服务端绑定：发布后若又经 API
--     创建了 ATCODER platform_accounts / platform_sync 行，重跑会再次删除它们（插件授权
--     与历史 submissions 不受影响）。不要在生产上线后随意重跑本迁移。
--   · 迁移不写 Down 段；不承诺回滚旧版本（ADR-016）。上线前备份 + 预演（ADR-021）。

-- +goose Up
ALTER TABLE oj.plugin_authorizations
  DROP CONSTRAINT IF EXISTS ck_plugin_authorizations_platform;
ALTER TABLE oj.plugin_authorizations
  ADD CONSTRAINT ck_plugin_authorizations_platform CHECK (platform IN ('LUOGU','QOJ','ATCODER'));

UPDATE oj.sync_jobs
SET status = 'FAILED',
    finished_at = now(),
    updated_at = now(),
    error_code = 'SYNC_MODE_PLUGIN',
    error_message = '该平台只支持插件同步，服务端不抓取。'
WHERE platform = 'ATCODER' AND status IN ('QUEUED','RUNNING');

DELETE FROM oj.platform_accounts WHERE platform = 'ATCODER';

DELETE FROM oj.source_health WHERE platform = 'ATCODER';
