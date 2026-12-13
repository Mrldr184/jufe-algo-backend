-- 00006_source_health：上游数据源新鲜度状态（数据源停更止血）
--
-- 设计依据：08 §2.7-8（同步周期内探测上游新鲜度；判定 stale 时本轮不得记为成功）/ 07 §3.5。
-- 口径：这张表记录「上游本身还有没有新数据」，与「某个用户同步得怎么样」是两件事
--   （后者仍是 oj.sync_states）。分开存才能区分「用户没提交」与「数据源停更」。
--   · 行数 = 接线了探测的平台数（当前 1 行：ATCODER 走 kenkoooo 镜像的全局窗口）；
--   · 写入口只有 OJI 的服务端抓取管线；读口是后台健康快照（经 OJI 的 app Reader）；
--   · status 取 ok/stale/unknown，与 health 接口的 status 词表一致（不另造一套翻译）。
--
-- 幂等：CREATE TABLE IF NOT EXISTS；重复执行不报错。
-- 迁移不写 Down 段；上线前备份 + 预演（ADR-021）。空库重建时在 00005 之后执行。

-- +goose Up
CREATE SCHEMA IF NOT EXISTS oj;

CREATE TABLE IF NOT EXISTS oj.source_health (
  platform          text        NOT NULL CONSTRAINT ck_source_health_platform CHECK (platform IN ('CODEFORCES','ATCODER','NOWCODER','LUOGU','QOJ','LEETCODE')),
  status            text        NOT NULL DEFAULT 'unknown' CONSTRAINT ck_source_health_status CHECK (status IN ('ok','stale','unknown')),
  last_upstream_at  timestamptz,
  checked_at        timestamptz,
  consecutive_empty integer     NOT NULL DEFAULT 0,
  last_error        text,
  PRIMARY KEY (platform)
);
