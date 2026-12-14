# 架构决策记录（ADR）索引

> 预发布全量重构（2026-12-07）：无过渡期、无旧数据兼容、无回滚承诺；所有决策按 greenfield 目标架构重定。

| ADR | 标题 | 状态 |
| --- | --- | --- |
| [ADR-001](./ADR-001-认证传输采用同源Cookie会话.md) | 认证传输采用同源 Cookie 会话 | Accepted（部分：会话 Cookie 持久化与时长那半句）Superseded by [ADR-030](./ADR-030-记住我的会话时长.md) |
| [ADR-002](./ADR-002-无URL版本化.md) | 无 URL 版本化：/api 为唯一基线 | Accepted |
| [ADR-003](./ADR-003-PostgreSQL作为唯一状态存储.md) | PostgreSQL 作为唯一状态存储（去掉 Redis） | Accepted |
| [ADR-004](./ADR-004-River作为作业队列与调度.md) | River 作为作业队列与定时调度 | Accepted |
| [ADR-005](./ADR-005-标准库net-http加OpenAPI生成.md) | 标准库 net/http + OpenAPI 生成服务端 | Accepted |
| [ADR-006](./ADR-006-pgx加sqlc替代GORM.md) | pgx + sqlc 替代 GORM | Accepted |
| [ADR-007](./ADR-007-每域PostgreSQL-schema.md) | 每域一个 PostgreSQL schema | Accepted |
| [ADR-008](./ADR-008-UUIDv7主键与公开ID.md) | UUIDv7 主键与字符串公开 ID | Accepted |
| [ADR-009](./ADR-009-审计独立写不阻塞业务.md) | 审计独立写、失败不阻塞业务 | Accepted |
| [ADR-010](./ADR-010-限流响应头采用草案结构化字段.md) | 限流响应头采用草案 -12 | Superseded by ADR-027 |
| [ADR-011](./ADR-011-422语义错误与413请求体过大.md) | 422 语义错误与 413 请求体过大 | Accepted |
| [ADR-012](./ADR-012-排行榜快照与keyset游标.md) | 排行榜快照 + keyset 游标 | Accepted（部分：决定第 2 条的游标编码由 [ADR-032](./ADR-032-排行榜游标钉住快照.md) 取代） |
| [ADR-013](./ADR-013-前端feature模块与生成客户端.md) | 前端 feature 模块 + 生成客户端 | Accepted |
| [ADR-014](./ADR-014-Node22与工具链锁定.md) | Node 22 与工具链锁定 | Accepted |
| [ADR-015](./ADR-015-文档入后端仓库并跟踪.md) | 文档入后端仓库并跟踪 | Accepted |
| [ADR-016](./ADR-016-空库重建与无兼容承诺.md) | 空库重建、无兼容、无回滚承诺 | Accepted |
| [ADR-017](./ADR-017-Argon2id与无客户端预哈希.md) | Argon2id + 无客户端预哈希 | Accepted |
| [ADR-018](./ADR-018-题目key入库归一与LeetCode口径.md) | 题目 key 入库归一 + LeetCode 口径 | Superseded（部分：决定 2 的力扣生涯 AC 复合算法、决定 3 的力扣写路径）by ADR-029；力扣口径以 08 §1 为准 |
| [ADR-019](./ADR-019-跨域读白名单不建只读视图.md) | 跨域读白名单（不建只读视图） | Superseded（部分：决定第 1 条）by ADR-029 |
| [ADR-020](./ADR-020-CSP暂不启用.md) | CSP 暂不启用（理由 / 启用前置条件 / 验证方式） | Accepted |
| [ADR-021](./ADR-021-上线后迁移纪律切换.md) | 上线后迁移纪律切换（空库重建 → 前向增量） | Accepted |
| [ADR-022](./ADR-022-Go-1.26.12与x-net-v0.64.0安全升级.md) | Go 1.26.12 与 x/net v0.64.0 安全升级 | Superseded by ADR-028 |
| [ADR-023](./ADR-023-删除邮箱列.md) | 删除邮箱列 | Accepted |
| [ADR-024](./ADR-024-姓名只读与名单同步.md) | 姓名只读与 ADMIN 名单同步 | Accepted |
| [ADR-025](./ADR-025-用户名自助修改.md) | 用户名自助修改 | Accepted |
| [ADR-026](./ADR-026-用户团队反查接口.md) | 用户 → 团队反查接口 | Accepted |
| [ADR-027](./ADR-027-删除入口限流.md) | 删除入口 IP 限流 | Accepted |
| [ADR-028](./ADR-028-升级Go-1.27.5清除安全公告.md) | 升级 Go 1.27.5 清除最后一条安全公告 | Accepted |
| [ADR-029](./ADR-029-ojdata读模型用视图取代派生表.md) | ojdata 读模型用视图取代派生表 | Accepted |
| [ADR-030](./ADR-030-记住我的会话时长.md) | 「记住我」的会话时长（普通 30 分钟滑动 / 7 天，记住我 7 天滑动 / 30 天） | Accepted（取代 ADR-001 的会话 Cookie 持久化与时长半句） |
| [ADR-031](./ADR-031-文化图片资产的保留与孤儿清理.md) | 文化图片资产的保留与孤儿清理（宽限期 + 双重复查 + 周期作业） | Accepted |
| [ADR-032](./ADR-032-排行榜游标钉住快照.md) | 排行榜游标钉住快照（snapshot_id + rank） | Accepted（取代 ADR-012 决定第 2 条的游标编码） |

## 规则

- 新增/更改影响全局的决策必须先写 ADR；代码评审以 ADR 为准。
- ADR 是历史的：已 Accepted 不静默改；推翻需新 ADR 并在旧 ADR 标注 Superseded。
