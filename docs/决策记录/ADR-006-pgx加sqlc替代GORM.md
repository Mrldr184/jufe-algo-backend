# ADR-006 · pgx + sqlc 替代 GORM

> 状态：Accepted　日期：2026-12-07

## 背景

- GORM 隐式行为多、SQL 不可见、事务/测试边界模糊；本项目 SQL 与统计口径是核心资产，需要显式可控。
- sqlc 从 SQL 生成类型安全 Go 代码，pgx/v5 是 Postgres 原生驱动，性能与可观测性更好。

## 决定

- 数据访问统一 pgx/v5 + pgxpool；查询写在 .sql 文件，sqlc 生成 repo 包；迁移用 goose。
- 仓储接口由 usecase 定义端口，sqlc 实现适配器；禁止在 handler/usecase 写 SQL。

## 后果

- 需要学习 sqlc/pgx；但换来确定性、可测性与 SQL 可控性。
- 复杂动态查询用 sqlc 的 sqlc.arg/narg 或显式拼接白名单，仍须表驱动测试。
