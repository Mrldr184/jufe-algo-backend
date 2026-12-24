-- 00011_plugin_authorization_account：插件授权记录可用于公开主页的 OJ 账号标识
--
-- 背景：用户主页要从插件授权展示洛谷 / QOJ / AtCoder 的可跳转账号，而授权行与会话
--   都不存 OJ handle。插件同步前已能发现当前登录账号（洛谷数字 UID、QOJ / AtCoder
--   用户名），由同步开始请求的可选 account 字段上报。
-- 口径：
--   · oj.plugin_authorizations 增 account（默认空串）。一条授权只记录首次上报的 handle；
--     应用层拒绝已存非空时上报的不同账号，空串表示尚未上报。
--   · 公开投影只读生效授权（ACTIVE 且未过期未撤销）上的 account；撤销、过期、解绑
--     与删号沿用现有生命周期，授权失效或删除后就不再公开。
--   · 只影响插件授权行；不改 platform_accounts / sync_states / ojdata，不做历史回填。
--   · 可重入：ADD COLUMN IF NOT EXISTS，CHECK 先 DROP 再 ADD；不写 Down 段。
-- +goose Up
ALTER TABLE oj.plugin_authorizations
  ADD COLUMN IF NOT EXISTS account text NOT NULL DEFAULT '';

ALTER TABLE oj.plugin_authorizations
  DROP CONSTRAINT IF EXISTS ck_plugin_authorizations_account;
ALTER TABLE oj.plugin_authorizations
  ADD CONSTRAINT ck_plugin_authorizations_account CHECK (char_length(account) <= 64);
