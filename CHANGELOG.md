# Changelog

本项目使用语义化版本管理：`v主版本.次版本.修订版本`。

- 修订版本：修复 bug、小接口补充、不改变核心功能，例如 `v1.1.2 -> v1.1.3`。
- 次版本：新增一组完整功能或数据能力，例如 `v1.1.2 -> v1.2.0`。
- 主版本：大规模架构调整、数据库模型重构或接口不兼容，例如 `v1.x.x -> v2.0.0`。

## v2.0.0（重构版）

本版本是面向「空库终态」的整体重构（第 0A~4 批），内部架构与数据层不向后兼容；对外 HTTP 路径与前端功能保持兼容。

### 架构与运行时

- 双进程（`wust-user` + `wust-core-data`）+ 空转网关 + 内部 gRPC → **单进程模块化单体 `juxfe-algo`**（`127.0.0.1:8000`），显式构造函数装配替代生成式依赖注入；模块边界由 CI（`boundary_test.go`）强制。
- 双库（`algo_user` + `algo_core_data`）→ **单库 `algo`**：跨模块写操作在同一 PostgreSQL 事务内完成，彻底消灭孤儿数据。
- GORM `AutoMigrate` → **`pressly/goose/v3` 版本化 SQL 迁移**：启动自动执行（含咨询锁），schema 补齐约束、部分唯一索引与覆盖索引。
- 服务发现 Consul、API 网关（18080）、内部 gRPC、明文站点 8088 → 全部下线；生产终态为 **Nginx + 1 个 Go 进程 + 2 个容器（PostgreSQL 16 / Redis 7）**，除 Nginx 443/80 外均只监听 `127.0.0.1`。

### 登录与会话

- 浏览器存储 JWT → **服务端 HttpOnly Cookie Session**（`scs/v2` + 官方 `goredisstore`，Cookie `juxfe_sid`）：30 天绝对有效期 / 7 天滑动有效期、`HttpOnly` + `Secure` + `SameSite=Lax`、登录换 token 防会话固定。
- 强类型权限与 `token_version` 秒级吊销：改密/改角色后旧会话立即失效；全站白名单仅登录/注册/登出，其余接口统一 401。
- 注册改由 `REGISTER_INVITE_CODE` + 库内记录控制，删除硬编码默认邀请码；密码哈希、敏感字段与日志脱敏加固。

### 队列与爬虫

- 旧消息队列 → **Redis + `hibiken/asynq`**（spider / summary 队列，指数退避重试、死信归档、At-Least-Once 幂等 handler）。
- 5 平台（CodeForces / AtCoder / NowCoder / LuoGu / QOJ）抓取加固：统一 30s 超时、洛谷/QOJ singleflight 登录、单行解析失败跳过计数、分页上限与重复 submitID 检测、verdict 归一化单测。
- `user_solved_problems` 去重过题物化表与 `submit_logs` **同事务写入**（全量重建 / 增量精确重算）；换绑后 `pending_full_sync` 自动补跑全量，任务状态机带 CAS 前置条件防竞态。

### 性能

- 周期统计 16 条查询 → **1 条 FILTER 聚合 SQL**（命中覆盖索引 Index-Only Scan），DB 出错不再吞成 0。
- 热力图按 `AT TIME ZONE 'Asia/Shanghai'` 自然日分组、Go 层补 0；全站成就快照改纯 SQL 聚合 + singleflight，消除大表拉取 OOM。
- PlatformDetail 改查物化表；新增单请求批量排行榜 `/v1/core/statistic/ranking`，前端不再逐用户 N+1。
- 统计缓存接入 singleflight 与有限 TTL；删除负优化的 ZSet/detail 缓存与全库 SCAN。

### 安全与运维

- Nginx 限流（登录/注册 5r/m、普通 API 30r/s）+ 安全响应头；HTTPS 全站启用，会话 Cookie 仅经 HTTPS 传输。
- 发布脚本升级：发布前完整备份、失败自动回滚、真实 401 探针；数据库备份改单库压缩归档（最近 5 份 / 7 天）+ 可选对象存储钩子。
- Redis 固定 noeviction 与 512MB 上限，`status.sh` 巡检 80% 水位并提供 systemd 定时 healthcheck。
- CI 增加 govulncheck、gitleaks、shellcheck、模块边界测试与文档防回潮门禁；依赖升级到 Go 1.26.11 修复安全漏洞。

### 文档

- 两仓 README 按「是什么 / 怎么跑 / 去哪查更深」重写；`deploy/QUICKSTART.md` 同步单进程/单库/HTTPS + Cookie 巡检；
- 新增 v2.0.0 变更汇总、MIT 上游溯源与 SPDX 依赖表；`openapi.yaml` 补充 Cookie 鉴权与手写路由。

## v1.1.5

- 新增用户服务操作日志查询接口 `/v1/user/system/operation-logs`。
- 新增核心数据服务操作日志查询接口 `/v1/core/operation-logs`。
- 新增 `feature_snapshots` 表和 `/v1/core/snapshot` 读写接口，支持训练周报和成就快照。
- 新增全站成就快照接口 `/v1/core/achievement/global-snapshot`，后端聚合成就解锁比例和站内百分位上下文。
- 功能快照自动保留 30 天，超过 5000 行时自动保留最近 3000 行并写入运维日志。
- 发布备份自动清理，备份目录超过默认 2048MiB 时提示管理员并删除更旧备份。
- 统计口径说明补充平台明细、重爬队列和大型账号分批写入的差异原因。
- 抓取审计说明细化 Codeforces、洛谷、牛客、QOJ、AtCoder 与 OJ 主页统计不一致的常见原因。
- 比赛排名接口补充 `username` 字段，便于前端在比赛详情页显示 `@用户名`；Codeforces 官方 standings 缓存改为结束后长缓存、进行中短缓存。
- CodeForces 30 分钟冷却保护下沉到绑定、重试和队列执行层，避免通过其他入口频繁触发 CF 抓取。
- 后台配合：前端 v1.1.5 系统设置页合并展示服务状态、抓取任务、缓存状态、抓取审计与操作日志。

## v1.1.3

- 后台角色调整不再允许直接授予管理员角色。
- 禁止修改管理员账号角色，降低后台误操作和越权风险。
- 禁止管理员修改自己的角色，避免将最后一个管理员降级。
- 本人修改密码必须校验旧密码，包括管理员本人。
- 管理员只能重置非管理员账号密码，不能重置其他管理员密码。
- 群发消息权限改为查询数据库角色，避免旧 JWT 角色导致的权限残留。
- README 补充 v1.1.3 工程质量与权限补洞说明。

## v1.1.2

- 新增队长转移接口 `/v1/user/team/owner/transfer`。
- 保留队员退出团队接口 `/v1/user/team/leave`。
- 保留队长解散团队接口 `/v1/user/team/disband`。
- 团队权限形成创建、邀请、管理、转移、退出、解散闭环。
- README 补充 v1.1.2 功能说明和团队接口说明。

## v1.1.1

- 修复成就、团队、消息、统计 UI 对应的后端接口配合问题。
- 完善系统消息、团队邀请、私信和群发消息相关接口说明。
- 修复用户、团队和统计相关数据边界问题。

## v1.1.0

- 支持成就徽章、训练周报和团队训练看板所需统计数据。
- 新增 OJ 数据同步状态、抓取任务可观测和平台可信度接口。
- 支持训练画像、最近 30 天总结和团队统计相关数据能力。
