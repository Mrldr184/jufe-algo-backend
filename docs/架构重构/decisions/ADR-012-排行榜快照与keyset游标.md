# ADR-012 · 排行榜快照读模型 + keyset 游标

> 状态：Accepted　日期：2026-12-07

## 背景

- 排行榜需要全量排序、稳定翻页、避免每次请求全表聚合；旧方案全量内存排序+offset 分页会跳项/漏项。
- 预发布可自由设计读模型与表。

## 决定

- River 周期作业每 60s 生成 reporting.ranking_snapshots + ranking_entries（按 scope/period 全量重算）。
- API 游标编码 snapshot_id + (score, user_id)，使用 keyset 查询；快照内稳定，跨快照由客户端按新游标继续。
- 保留最近两个快照与 TTL，旧快照清理；客户端不解析游标。

## 后果

- 排行榜读放大变为一次索引范围查询；snapshot 生成成本固定。
- 删除 offset-cursor 例外；所有集合资源统一真游标。
