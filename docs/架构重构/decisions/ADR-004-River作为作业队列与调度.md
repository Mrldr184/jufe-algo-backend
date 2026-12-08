# ADR-004 · River 作为作业队列与定时调度

> 状态：Accepted　日期：2026-12-07

## 背景

- 需要可靠异步作业：OJ 抓取、导出、榜单快照、赛历抓取、清理任务；要求与业务写同事务入队，不丢作业。
- Redis + asynq 的作业状态与业务状态分离，跨版本/重启易丢；River 基于 PostgreSQL，支持 InsertTx、周期作业、唯一作业。

## 决定

- 引入 github.com/riverqueue/river，schema river 由库迁移管理；队列按域划分：oj、export、reporting、ops。
- 业务写与 River 入队在同一 pgx 事务内（InsertTx）；作业状态以业务表（oj.sync_jobs、export.export_jobs）为准，River 只负责调度与重试。
- 周期作业：OJ 定时同步、赛历抓取、榜单快照、会话/导出文件/插件会话清理。

## 后果

- 部署迁移同时执行 goose 与 River 迁移；升级 River 版本须先读 changelog 并跑迁移演练。
- 作业执行至少一次，业务写入必须幂等（唯一键/状态 CAS）。
