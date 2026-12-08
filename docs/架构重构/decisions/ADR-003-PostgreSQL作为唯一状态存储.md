# ADR-003 · PostgreSQL 作为唯一状态存储（去掉 Redis）

> 状态：Accepted　日期：2026-12-07

## 背景

- 原设计用 Redis 存会话、asynq 队列、统计缓存、插件同步状态，带来 noeviction、状态双写、备份缺失等系统性问题。
- 单机 2C3.5G、数百用户规模，PostgreSQL 完全可承担会话/作业/临时状态；减少一个状态组件显著降低运维与故障面。

## 决定

- 会话：scs + 自研 PostgreSQL SessionStore（表 platform.sessions，token 哈希 + data + expiry）。
- 作业：River（PostgreSQL 队列，见 ADR-004）；临时状态（插件同步会话）放 oj.plugin_sync_sessions，带 expiry 清理。
- 限流：进程内 token bucket + Nginx；缓存默认不引入跨请求缓存，需要时用进程内 LRU（单实例）。
- 部署只保留 Go 二进制 + PostgreSQL + Nginx 三个组件；Redis 从架构与运维文档中删除。

## 后果

- 会话每请求一次 SELECT/UPDATE，量级可忽略；需要索引 expiry 并定期清理。
- 单实例内进程内限流/缓存失效简单；未来多实例时再评估 Redis/外部缓存。
