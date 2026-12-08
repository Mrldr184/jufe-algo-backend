# 附录 A · 后端业务主流程与代码边界审查

> ⚠️ **历史文档（2026-12-06 旧 v1 审查）**：仅作业务知识与风险证据；新架构/新库以 docs/架构重构/00/03/07/08 为准，结论不直接作为执行清单。

> 角色：后端代码与业务边界审计员（Team 成员 backend-auditor）。审查对象：juxfe-algo-backend @ **46e3289**（2026-12-06 main），前端对照 juxfe-algo-frontend @ ff574ef。
> 基线文档：AGENTS.md、docs/01、docs/02、docs/调研-2026-12-05/15、19、20 §8、教学组织与任务系统/01 §3/§12、docs/架构重构/00。
> 方法：只读（read/grep/wc/find/sed + git rev-parse），未修改任何源码、未跑需共享 PG 的集成测试、未连服务器。证据格式 文件:行号；「待核实」= 需运行/线上确认。
> 用途：给 Lead 写「综合审查 + 风险清单 + 业务拆分 + 三合一执行计划」提供可验证事实底稿。

---

## 0. 结论速览（先看 12 条）

1. **P0 · 分层只在文档里成立。** 两个模块的 service 层同时承担 usecase 与 repo：29 个 service/biz 文件直接使用 *gorm.DB/*redis.Client 共 **185 处**（statistic_ops 32、client_sync 20、service/spider 17、biz/spider 13、auth 12…），GORM 事务 37 处中 **31 处开在 service/biz**（user service 15、core service 12、core biz 4；DAL 5、task 1）。总纲 §4.1 要求的「repo 是唯一 SQL 层」在现状是 0 分起点，v2 每搬一个域都要先抽 repo。
2. **P0 · 跨模块边界是单向门。** CI 只守「user 不碰 core 表」（app/common/contracts/boundary_test.go:31-42,64），反向无人守：core_data 直读 users（app/core_data/internal/service/client_sync.go:685、app/core_data/internal/biz/service/team_stats.go:109,141），并直接删除 user 模块拥有的 plugin_authorizations（app/core_data/internal/biz/service/client_sync_import.go:179,188，注释自认「仅此一处」例外）。拆分业务域前必须先把这条反向门补上，否则「谁拥有组织数据」永远说不清。
3. **P0 · 响应/错误层 4+1 套并行。** core 手写 writeHTTPJSON（app/core_data/internal/server/http.go:465-486）58 处；user 走 proto 信封 ctx.Result 50 处；导出专用 writer（export_http.go:187-213，业务码 40001/40301…）；statistic/platform-period 特例 {code:0,data}（http.go:142）；kratos 默认错误体。v2 若只新增 httpkit 而不改这 5 条路径，进程内会同时存在 6 种错误形状。
4. **P1 · 三类 god file 是「按层切不动的根因」**：查询+缓存+成就+快照+日志混在一个 statistic_ops.go（1460）；Redis Lua 状态机+参数校验+落库+审计+错误码混在 client_sync.go（1447）；建/改/归档/判定/统计/导出/快照混在 task.go（1404）+ task_stats.go（611）；权限+事务+统计混在 team.go（1388）。拆分建议不是「按文件拆」而是「先抽 repo/domain 再拆 transport」。
5. **P1 · 统计口径 SQL 至少 4 份**：dal/statistic.go:316-375、service/ranking_stats.go:156-260、biz/service/team_stats.go:94-160、dal/task.go:511-556（任务 AC 窗口）。四处都手写「非力扣 solved 行数 + 力扣 GREATEST」；改口径必须同步 4+ 处，是口径漂移的结构性来源（与 metrics-auditor 结论交叉验证）。
6. **P1 · 缓存失效有 3 份互不一致的 key 清单**：biz/service/spider.go:980-996（9 键，无 heatmap SCAN）、service/spider.go:1068-1098（8 键 + 3 个 SCAN 前缀）、biz/service/purge.go:62-93（6 键 + 2 个 SCAN）。同一「用户数据变了要清什么」有三套答案；其中 purge 版漏了 user:-1:lastSubmitTime 与 core:contest_log:user:<id>。
7. **P1 · 权限判断分散在 8 个 require* + 12 处 capability 调用点**：handler 里 requireAdminHTTPContext（app/user/internal/server/http.go:631-640）与 service 里 requireAdminSession/requireAdmin/requireClassAdminSession/requireTaskSession/requireSession 并存；同一「仅管理员」语义有 2 套实现。v2 统一 401/403 problem 映射前必须先收口成一个 authz 层。
8. **P1 · 事务跨模块、锁内做跨模块 RPC/全量判定**：删号在 user service 开事务后把 tx 交给 CoreBridge.PurgeUserDataTx（app/user/internal/service/profile.go:235-256 + contracts/bridge.go:96）；任务归档在 tasks 行锁内调 contracts.OrgBridge 并全量判定（task.go:655,729 → task_stats.go:486-591）；团队审批锁内做 6 次 DAL 调用（可接受）但任务归档是「持锁秒级」风险。
9. **P1 · 限流 7 套、全部进程内**：claim-register 滑动窗口（claim_register.go:49-96）、插件 token/claim（plugin_authorization.go:133-181）、spider 绑定/刷新（service/spider.go:119-131）、题目解析（task_problem.go:36）、导出创建（export_limiter.go）、力扣全局（platform/leetcode.go:95-103）。单进程够用，但「多实例/灰度 v2 并行」即失效；v2 的 429+Retry-After 必须改成集中限流或明确单实例约束。
10. **P1 · 时间与时钟注入只做了一半**：非测试代码 time.Now() 66 处（core service+biz+user service 43 处），可注入 clock 的只有 export / plugin / claim / contest_calendar / spider task；ranking、team_stats、statistic SQL 各自 time.Now+LoadLocation("Asia/Shanghai") 回退（9 处 LoadLocation），无统一 Clock；热力图/周窗口口径因此天生难测。
11. **P1 · 异步契约无版本字段、双真相**：event/tasks.go 两个 payload（spider :36-46、export :108-119）都没有 schema_version；consumer 注释声明「以 job 行为唯一真相」（biz/service/consumer.go:197），但 payload 仍带 user/platform/from/to 等可漂移字段；导出状态真相在 Redis hash（export_job.go:558-566），PG 无 job 表。v2 若引入 Idempotency-Key/202 轮询，需要先把这层契约固定下来。
12. **P2 · 只在前端成立的业务规则有 2 条关键项**：密码先做无盐 SHA-256 再传输（前端 src/utils/hash.ts:8、src/utils/api.ts:2704,2773-2779；docs/02 §二 FE-07 承认），后端只收哈希后 bcrypt；角色落地页路由（src/utils/role.ts:31）。第一条是安全/兼容规则单点在前端，v2 改认证契约时必须一起处理。

---

## 1. 审查方法与量化基线

### 1.1 方法

- 全量统计：find/wc/grep 对 app/ cmd/ api/ migrations/ 做规模、路由、DB/Redis、事务、时间、错误、缓存 key、限流点计数（命令可复现，见各表脚注）。
- 结构阅读：读完 cmd/server/app.go、两个 module.go、两份 HTTP server（110 个 handler）、两份 contracts、状态机/审核/团队/任务/导出/插件等 20+ 个核心服务文件的关键函数。
- 交叉验证：优先用代码行号复核 docs/19、20 的既有结论；只在代码可验证时采信文档。
- 未覆盖项见 §7。

### 1.2 代码规模（实测）

| 指标 | 数值 |
| --- | --- |
| 非测试 Go 文件 / 行数 | **160 / 41,363**（app+cmd，非测试非生成；Lead 复核 2026-12-07） |
| 测试文件 / 行数 | **112 / 25,324**（Lead 复核 2026-12-07，含 migrations；测试:生产 ≈ 0.61:1） |
| 生成代码 *.pb.go | 25 个（未计入上表；*_http.pb.go 内含路由注册） |
| 迁移 | 1 个基线 SQL（migrations/0001_v1_baseline.sql，1004 行，**36 张业务表**，见 CREATE TABLE at :40,56,96,120,136,148,183,218,234,257,281,311,330,348,361,388,417,430,446,468,484,496,520,543,573,586,601,613,632,666,677,688,712,725,745,761） |
| 前端路由 | 43 个 path:（含后台 13 个子路由），src/router/index.ts:41-301 |

分层行数（非测试）：

| 包 | 文件 | 行数 | 说明 |
| --- | --- | --- | --- |
| app/common | 15 | 2,175 | 配置/DB/Redis/migrate/asynq/session/auth 能力 |
| app/user/internal/service | 21 | 6,875 | 事实上的全部 user 业务 |
| app/user/internal/server | 1 | 1,060 | 51 条路由 + 权限 + 文件上传 |
| app/user/internal/data(+dal) | 15+5 | 1,746+1,360 | 模型 + 部分 DAL |
| app/user/internal/biz | 1 | **25** | 近乎空壳（仅 ProfileUseCase） |
| app/core_data/internal/service | 35 | **15,839** | 事实上的全部 core 业务（含 HTTP DTO） |
| app/core_data/internal/biz/service | 8 | 2,224 | 抓取/消费者/导入/统计（另一套 usecase 命名） |
| app/core_data/internal/server | 3 | 1,504 | 59 条路由 |
| app/core_data/internal/data(+dal) | 25+10 | 3,352+2,511 | 模型 + DAL |
| app/core_data/internal/spider | 17 | 3,592 | 平台抓取器（含 6 平台） |

### 1.3 文件行数 Top20（非测试、非生成）

| 行数 | 文件 |
| --- | --- |
| 1460 | app/core_data/internal/service/statistic_ops.go |
| 1447 | app/core_data/internal/service/client_sync.go |
| 1404 | app/core_data/internal/service/task.go |
| 1388 | app/user/internal/service/team.go |
| 1107 | app/core_data/internal/service/spider.go |
| 1060 | app/user/internal/server/http.go |
| 1056 | app/core_data/internal/spider/platform/leetcode.go |
| 1003 | app/core_data/internal/biz/service/spider.go |
| 950 | app/core_data/internal/service/contest_matrix.go |
| 907 | app/core_data/internal/service/export.go |
| 847 | app/core_data/internal/server/http.go |
| 824 | app/core_data/internal/data/dal/statistic.go |
| 799 | app/core_data/internal/service/ranking.go |
| 796 | app/user/internal/service/roster.go |
| 793 | app/user/internal/service/plugin_authorization.go |
| 674 | app/core_data/internal/service/culture.go |
| 611 | app/core_data/internal/service/task_stats.go |
| 578 | app/user/internal/data/dal/team.go |
| 568 | app/core_data/internal/service/export_job.go |
| 537 | app/user/internal/service/class.go |

> 判定：总纲「单文件 ≤400 行」当前 **28 个文件超限、最大 3.65 倍**（Top20 全部 >400）；且超限文件全是承载主流程的核心文件，不是边角。

### 1.4 路由与 handler 清点

| 层 | 数量 | 证据 |
| --- | --- | --- |
| proto 生成 HTTP 服务 | 8 个服务（submit/spider/statistic/contest/bulletin/auth/profile/role），8 处 RegisterXHTTPServer | api/core/v1/*/*_http.pb.go、api/user/v1/*/*_http.pb.go |
| 手写路由 | **110 条**（core http.go 36、user http.go 51、culture_http.go 18、export_http.go 5） | grep 手写 GET/POST 110 次；分布见下 |
| 手写 handler | 110 个 func(c khttp.Context) / func(ctx http.Context) | 1:1 对应上表 |
| OpenAPI 已声明 path | 132（20 §2.3 实测，含 proto 25 条） | docs/调研-2026-12-05/20 §2.3 |
| 登录白名单 operation | 9 | cmd/server/app.go:294-305 |
| CSRF 精确豁免 | 3 条插件 POST | cmd/server/app.go:282-288，测试 cmd/server/app_test.go:55 |

| 文件 | 路由数 | 行数 |
| --- | --- | --- |
| app/user/internal/server/http.go | 51 | 1060 |
| app/core_data/internal/server/http.go | 36 | 847 |
| app/core_data/internal/server/culture_http.go | 18 | 415 |
| app/core_data/internal/server/export_http.go | 5 | 242 |

> 口径：一个文件同时注册「/v1/... 路径 + operation 常量 + 中间件包装」，导致新增接口要改 3 处（路径、operation 常量/白名单、CSRF 表），这是 v2 薄 handler 的直接冲突点。

### 1.5 数据访问 / 事务 / 时间 / 错误 / 缓存 / 限流分散点（实测）

| 维度 | 计量 | 结论 |
| --- | --- | --- |
| 直接持有 *gorm.DB 的文件 | 68（含测试）/ 53（非测试）；其中 service/biz 29 个 | 非 DAL 层 185 处 .db./data.DB/.rdb. 访问 |
| 事务 .Transaction( | **37** 处（team 9、task 4、culture_article 4、biz/spider 3、roster 2、dal/profile 2、dal/message 2、service/spider 2、culture_interaction 2…） | 31 处在 service/biz（user 15、core 12、biz 4），DAL 5、task 1 |
| Redis 客户端持有 | 8 个 service 文件 + common 缓存层 | client_sync、export_job、spider、submit_log、task、contest、plugin_authorization、profile |
| time.Now() | 66 处（非测试） | 43 处在 service/biz；仅 7 类对象可注入 clock |
| Asia/Shanghai | 39 处；LoadLocation 9 处（各自 fallback FixedZone） | 时区常量散落 9 个文件 |
| 缓存 key 命名空间 | 12 组：auth:sess、auth:tv、statistic:*（period/platform-period/heatmap/ranking:v3/class-detail/class-teams/achievement）、task:*（datasync/progress/stats/target-summary）、export:*（job/user）、luogu:plugin:*、luogu:sync:*、core:submit_log:*、core:contest_log:*、user:*:lastSubmitTime、asynq:*、scs:* | 无 key 注册表/无统一版本命名规则 |
| 缓存失效实现 | 3 份不一致清单（§0-6）+ statisticCacheClearPlan（statistic_ops.go:885-916） | 同一事实 4 套清理口径 |
| 错误创建 | kerrors.* 372 处；errors.New 56 处；错误映射 helper 10 份（task/team/class/culture/export/spider/user internalError） | 错误分类按文件复制 |
| 响应写出 | writeHTTPJSON 58 次、ctx.Result( 50 次、导出 writer 2 种、kratos 默认、platform-period 特例 | 4+1 套 |
| 限流器 | 7 类（见 §0-9），全部进程内 | 多实例失效 |
| 请求体大小限制 | 仅 3 处：problem/resolve（core http.go:796）、文化上传（culture_http.go:330-332）、名单上传（user http.go:467-481）；其余 JSON body 无 MaxBytesReader | v2 需统一 body 限制 |
| 全局可变状态 | boundCoreServices（core http.go:83）、boundServices（user http.go:36）、cacheFlights（common/data/dal.go:24）、成就缓存/清理锁（statistic_ops.go:253,260）、resolveLimiters（task_problem.go:36）、luoguResolverCache（luogu_resolver.go:74）、lcGlobalLimiter（platform/leetcode.go:67,103） | 单例装配 + 包级缓存混合，测试隔离困难 |

### 1.6 测试基线

| 指标 | 数值 | 证据 |
| --- | --- | --- |
| func Test | **624** | grep 全仓（Lead 复核 2026-12-07，含 migrations） |
| 测试文件分布 | core/service 268、user/service 85、spider 53、core/biz 52、core/data 26、migrate 15、auth 12、core/server 11 | 同上 |
| HTTP handler 测试 | **13**（core/server 11 + user/server 2）vs 110 手写 handler | 覆盖率结构性缺口 |
| 集成测试文件（build tag） | **17** | grep build tag |
| CI 是否跑集成测试 | **否**：make test = go test ./...（Makefile:55-57），CI 只跑 make test（.github/workflows/ci.yml:48-49） | 集成测试仅在本地共享 PG 容器串行跑 |
| 集成测试硬依赖 | JUFE_TEST_POSTGRES_DSN 必须 127.0.0.1:15433，-p 1 串行（AGENTS.md:55-63） | 与开发/CI 环境强耦合 |
| 契约测试 | 0（无 OpenAPI ↔ 路由 ↔ 响应 schema 校验） | 与 20 §8 第 2 条一致 |

---

## 2. 业务主流程清单（21 条端到端）

> 每条：触发者/入口 → 调用链 → 读写表/Redis → 异步/外部依赖 → 失败模式 → 幂等与并发 → 一致性风险 → 现有测试。证据只列关键节点。

### 2.0 启动装配与发布迁移

- **触发者/入口**：进程启动 cmd/server/main.go → newApp（app.go:50-159）；发布 -migrate（app.go:217-233）。
- **调用链**：initDatabase（:187-211）→ migrate.CheckV1Schema（:72-75，校验 goose 恰 2 行 + 签名）→ EnsureBootstrapAdmin（:79-82）→ core_data.NewModule（:95）→ user.NewModule（:102）→ BindUserBridge（:109）→ 自检（:115-127）→ HTTP server（:130-132）→ StartWorkers（:136-139，失败 fatal）。
- **读写**：启动时写 users（bootstrap，幂等）；不跑迁移；读取 goose_db_version/schema。
- **异步/外部**：PostgreSQL、Redis（会话+队列），asynq server 启动失败会终止进程。
- **失败模式**：schema 不符 fail-fast；bootstrap 失败退出；worker 起不来退出；导出消费者起不来**只降级**（module.go:205-218）。
- **幂等/并发**：bootstrap 按 username 幂等；模块 StartWorkers/StopWorkers/Close 带 mutex/started/stopped（module.go:51-54,168-293）。
- **一致性风险**：装配顺序靠注释与运行时断言（app.go:3-16,114-127），BindCoreServices/BindServices 是全局 atomic（两处 Register 前必须 Bind），单测/多实例无法各建一套模块。
- **测试**：cmd/server/app_test.go 5 条（白名单 9 项、CSRF 3 条、flag、迁移拒绝）。

### 2.1 登录 / 会话 / 鉴权链

- **触发者/入口**：匿名 → POST /v1/user/auth/login（proto 路由，白名单 operation authutil.OperationLogin）；登出 /v1/user/auth/logout（白名单）；GET /v1/user/auth/me（强制登录）。
- **调用链**：Kratos Filter csrfProt.Handler, sm.LoadAndSave（app.go:255-261）→ selector 白名单（app.go:312-318）→ SessionAuthMiddleware（auth/middleware.go:90-119：取 scs 会话 → 查 Redis auth:tv:<uid> → 比较 token_version → 写 *Session 上下文）→ AuthService.Login（auth.go:122-175：查 users → verifyPassword → 状态检查 → RenewToken → Put 5 个会话键）。
- **读写**：users（读、必要时 rehash 写 password）；Redis auth:sess:*（scs，30 天 / 闲置 7 天，session/manager.go:43-49）、auth:tv:<uid>（31 天，middleware.go:46-52,69-77）。
- **异步/外部**：Redis 是硬依赖（scs 存储 + 吊销查询）；无 OJ 外部调用。
- **失败模式**：用户不存在/密码错统一「用户名或密码错误」但 **HTTP 200 + success:false**（auth.go:130-151；docs/02 API-12 仍在账）；状态非 active 拒绝（:148-152）；Me 在用户软删/状态变更时销毁会话返回 401（:194-213）。
- **幂等/并发**：登录非幂等（RenewToken）；登出幂等；token_version 比对 fail-closed（Redis 读失败即 401，middleware.go:104-109）。
- **一致性风险**：会话里存的是 role/name/tv 快照，改角色后靠 RevokeUserSessions（admin.go:331-333、profile dal）秒级失效；中间件只信 Redis 版本号，DB 直改 users.token_version 不刷 Redis 会漏发。
- **测试**：app/common/utils/auth 12 条（吊销矩阵）；无 handler 级登录测试；无 contract 测试。

### 2.2 学生认领注册

- **触发者/入口**：匿名学生 → POST /v1/user/auth/claim-register（手写路由 user/server/http.go:439-453；白名单 OperationClaimRegister；per-IP 限流）。
- **调用链**：handler ctx.Bind → ClaimRegister（claim_register.go:100-267）→ 限流（:107-110）→ NormalizeStudentNo（:112）→ 唯一性预检（:137-151）→ 按 kind 各取「最近一条 committed」名单（:154-163，matchRosterEntry :271-291）→ 姓名精确匹配（:173-181）→ 解析班级（:184-193）→ 单事务建号 + 标记条目 claimed + 写 operation_logs（:216-250）。
- **读写**：写 users、roster_entries.claim_status/user_id、operation_logs；读 roster_entries/classes。
- **异步/外部**：无；bcrypt cost=12 为主成本。
- **失败模式**：参数格式 400；学号已注册/已认领/用户名占用 409；名单未找到/姓名不符 400；DB 唯一冲突兜底 409（:251-257）；失败写 auth.claim_register_failed 审计（:316-329）但不含 IP。
- **幂等/并发**：学号/用户名唯一索引 + 学号字段部分唯一索引（migration :85）兜底并发；名单条目 claimed 与用户创建同事务；两个并发认领同一学号时一个成功、另一个唯一冲突 409。
- **一致性风险**：名单匹配是「SQL 查询 + 事务写」，事务内不锁 roster_entries（依赖唯一键），两次并发请求可能都通过预检、一个在事务内失败（可接受）；但 users.class_id 与 roster_entries 的最近 committed 记录一致性只在 commit/认领时维护，后台改班不更新名单（§4.3）。
- **测试**：claim_register_integration_test.go（真实 PG：最近 committed、认领、重复）；单测限流/归一/错误映射。

### 2.3 教师注册 + 初始管理员

- **触发者/入口**：教师 → POST /v1/user/auth/register（白名单）；管理员查看/改教师邀请码 GET/POST /v1/user/system/register-invite-code（手写路由 user/server/http.go:129-154）。
- **调用链**：Register（auth.go:245-314）→ 密码长度/用户名/姓名/email 校验 → validateRegisterInviteCode（:275-279，来源 system_configs.register.invite_code.teacher 或 env，auth.go:423-461）→ 用户名唯一预检 → 创建 role3（:299-307）。
- **读写**：users（role_id=3）；读 system_configs。
- **异步/外部**：无。
- **失败模式**：校验失败返回 HTTP 200 + success:false（同登录口径）；DB 唯一冲突未专门映射，走「注册失败」。
- **幂等/并发**：无幂等键；依赖 uq_users_username_active（migration :82）。
- **一致性风险**：邀请码存 system_configs 单行，读写非事务；改码后旧码立即失效（读时取当前值）。
- **测试**：单测覆盖邀请码/长度；集成测试 config_logs_integration_test.go 覆盖 system_configs 主键读写与 operation_logs JSONB。

### 2.4 名单导入 preview / commit（后台）

- **触发者/入口**：管理员 → POST /v1/user/admin/roster/preview（multipart，handler user/server/http.go:460-490）→ RosterService.PreviewBytes（roster.go:161-269）；POST /roster/commit（handler :491-510）→ Commit（:274-432）；另有 CLI cmd/roster-import。
- **调用链**：handler 读 multipart（8MB 内存/5MB 上限，:467-481）→ 解析 xlsx/csv（parseRosterFile）→ 选班名单只有姓名时按「最近 committed 行政班条目」反查学号（resolveElectiveNameOnlyRows :709-767）→ 整批查重（:183-186）→ 逐人 vs 自身最近 committed 计算 diff（:194-198）→ 单事务写 roster_batches（previewed）+ roster_entries（:235-248）。
- **commit**：单事务 CAS previewed→committed（:311-324）→ 事务内**重算 diff**（:326-334）→ 建缺失班级（:336-340）→ 回填已有用户条目（:345-357）→ 按 kind 更新 users.class_id/elective_class_id（:358-382）→ 写 committed_at（:383-387）→ 覆盖批次计数/diff_json（:388-396）→ 写 operation_logs（:397-416）。
- **读写**：写 roster_batches/roster_entries/classes/users/operation_logs；读 roster_entries/classes/users。
- **异步/外部**：无。文件解析在进程内（xlsx 库）。
- **失败模式**：文件重复 409（唯一索引 uq_roster_batches_kind_sha，migration :175）；非法行/重复学号整批 400；并发双提交靠 CAS 409；解析失败不落库。
- **幂等/并发**：preview 同文件重复 409；commit CAS；**diff 在 preview 和 commit 各算一次**（提交时可能因期间名单变化而与预览不同）。
- **一致性风险**：commit 内逐条 UPDATE roster_entries（:346-357）与逐班 UPDATE users（:363-382）是 N 次单行更新，2000 行批次放大事务时长；committed_at = time.Now() 在 commit 事务内两次取（:317、:385）可能微差；「最近 committed 记录」语义靠时间排序，若同一秒多批并列则靠 id 兜底（claim_register.go:278 committed_at DESC, id DESC）。
- **测试**：roster_integration_test.go、roster_diff/parse 单测覆盖较完整（AGENTS.md:285-290）。

### 2.5 班级 CRUD / 合并 / 删除 / 恢复

- **触发者/入口**：staff 读 GET /v1/user/classes（user/server/http.go:668-682）；管理员写 /v1/user/admin/classes/{create,update,delete,merge}（:684-746）。
- **调用链**：ClassService.List/Create/Update/Delete/Merge（class.go:112/153/225/288/321）；权限 = staff 读 / CanManageUsers 写（:405-428）；删除前 countClassReferencedUsers（:472-489）有成员 409；合并单事务迁成员+归档源班（:321-378）；写 operation_logs（:395-403）。
- **读写**：classes、users.class_id/elective_class_id、operation_logs。
- **异步/外部**：无。
- **失败模式**：同名 active 唯一索引（migration :52）；类型不可改；目标班必须 active；重复合并 409；有成员禁删。
- **幂等/并发**：同名已归档班 create 会恢复为 active（class.go:190-220）；合并无显式行锁（靠唯一索引/事务），并发合并同一目标靠唯一键兜底（待核实：两事务同时迁同一批用户可能互相覆盖 class_id，但最终都指向目标班，风险低）。
- **一致性风险**：班级软删（status=archived）与 users.class_id 无 FK；删除要求无成员，但并发「加成员/删班」之间无锁保护 → 可能出现用户指向 archived 班（低概率，待核实）。
- **测试**：class_admin_integration_test.go 覆盖 CRUD/改名跟随/有学生禁删/合并迁移/归档恢复。

### 2.6 后台用户管理（改班/禁用/重置密码/改学号/删号）

- **触发者/入口**：管理员 → /v1/user/admin/user/{list,update-org,reset-password}（handler user/server/http.go:577-621）→ AdminService。
- **调用链**：UpdateOrg（admin.go:212-351）：自改/管理员保护（:224-229）→ 学号归一+唯一预检（:234-259）→ 班级存在性+类型校验（:262-281）→ 状态/角色/测试号（:282-305）→ 事务更新 + 状态/角色变化时 token_version+1（:311-326）→ 提交后 RevokeUserSessions（:331-333）→ 审计（:341）→ 学号变更后 **best-effort** syncRosterClaim（:343-349）。
- **重置密码**：ResetPassword（:366-397）生成一次性临时密码 → DAL 更新+tv+1 → 返回明文一次 → 审计。
- **删号**：ProfileService.DeleteUser（profile.go:212-272）：权限 canDeleteUser → user 模块事务内 MarkUserDeleted(tv=-1) + 软删 users + CoreBridge.PurgeUserDataTx(ctx,tx,uid)（:235-256）→ 提交后 Redis 吊销 + 清缓存。
- **读写**：users、roster_entries（syncRosterClaim）、core_data 7 张表（经 bridge 在同一 tx）；Redis auth:tv:*/缓存。
- **异步/外部**：无。
- **失败模式**：非管理员 403；改自己角色/状态 403；改其他管理员 403；重置其他管理员密码 403；学号冲突 409；删号事务失败整体回滚。
- **幂等/并发**：UpdateOrg 预检在事务外（并发改同一学号可能双写，靠 uq_users_student_id 兜底）；删号二次调用幂等（软删/删除返回影响行数）。
- **一致性风险**：**syncRosterClaim 在事务提交后执行且失败只记日志**（admin.go:343-348）→ 后台改学号后，名单占用与 users.student_id 可能永久不一致；删号把跨模块事务耦合进 user service（约定由 contracts 注释约束，见 contracts/bridge.go:93-96）。
- **测试**：集成测试覆盖 role 过滤/禁用/重置密码；删号与 PurgeUserDataTx 是否有专门集成测试**待核实**。

### 2.7 OJ 绑定 / 换绑 / 解绑（binding_version 守卫）

- **触发者/入口**：学生/管理员 → POST /v1/core/spider/update（proto SetSpiderReq）→ SpiderService.SetSpider（service/spider.go:719-828）；解绑走手写 POST /v1/core/spider/unbind（core/server/http.go:383-405 → Unbind :1017-1066）。
- **调用链**：权限 CanEditProfile+CanBindOJ（:721-731）→ 平台归一（:732-735）→ 洛谷用户名解析 UID（:741-749）→ 进程内限流（:753-756）→ CF 30 分钟限流（:760-765）→ 单事务原子 Upsert platforms + 重置 spider_sync_statuses（:907-941；SQL :837-867）→ 插件平台换号同事务清 5 张业务表 + 插件 3 表（:935-937, 949-971）→ 清缓存（:784, 1068-1098）→ 服务端平台入队合并 bind 任务（:801-823）；插件平台直接提示用插件（:786-797）。
- **读写**：写 platforms（binding_version+1）、spider_sync_statuses（pending_full_sync）、submit_logs/user_solved_problems/user_platform_stats/user_platform_daily_stats/contest_participations（插件平台换号）、client_sync_audits/client_sync_page_receipts/plugin_authorizations、operation_logs；解绑额外删 platforms 行（级联同步状态）。
- **异步/外部**：洛谷 UID 解析走外部 HTTP；入队 asynq spider:refresh。
- **失败模式**：重复绑定平台账号 409（唯一索引 uq_platforms_platform_username，migration :231）；入队失败只提示「绑定已保存」（:801-811，job 另由 cron 兜底）；事务失败整体回滚。
- **幂等/并发**：事务内 SELECT … FOR UPDATE 旧绑定（:912）后 Upsert，并发绑定不丢；同名保存保留 binding_version；换号 binding_version+1 使旧插件会话失效（:840-844）。
- **一致性风险**：清缓存有两份实现（三份清单）；插件平台换号清 5 表+3 表是跨域事务（core_data 删 user 模块表）；解绑删 platforms 行时若 core_data 事务回滚，Redis 侧尚未清（清缓存/会话在提交后 best-effort）。
- **测试**：spider_set_test.go（699 行）、spider_lifecycle_integration_test.go、task/spider_test.go 覆盖状态机；换绑并发/跨域清理有覆盖。

### 2.8 手动刷新 / 全部同步 / 重试 / 重建（spider job 生产）

- **触发者/入口**：学生/管理员 → proto spider.Update / Manual / All / Retry + 手写 POST /v1/core/spider/retry/rebuild-all（core/server/http.go:357-380）。
- **调用链**：SpiderService.Update（:168-238）→ 限流（:204）→ 平台归一 → task.SpiderTask.Do（task/spider.go:130-150）→ 建 spider_refresh_jobs（advisory lock + 部分唯一索引 uq_spider_jobs_active）+ 投 asynq（:216-260）→ 入队失败把 job 落 failed / 平台状态回滚 idle。
- **读写**：spider_refresh_jobs、spider_sync_statuses（queued）、operation_logs；Redis asynq。
- **异步/外部**：asynq（spider 队列，MaxRetry 3，Timeout 10min，TaskID=spider-job-id，event/tasks.go:49-75）。
- **失败模式**：已有活跃任务 409/空 jobId 提示；入队失败 failed + 可重试；CodeForce 30 分钟防重（:760, 147-166）。
- **幂等/并发**：部分唯一索引 + advisory lock（task/spider.go:84-87 注释）+ 建单冲突时先 expire 再重试一次（:217-241）；TaskID 去重。
- **一致性风险**：job 状态与 asynq 交付双写不是原子（先落库再入队，中间崩溃会留 queued 僵尸，靠 cron 2h expired 清理，cron.go:82）；平台 queued 状态同样可能卡住。
- **测试**：task/spider_test.go 668 行（建单/冲突/过期/补投）；spider service Update 单测。

### 2.9 asynq spider worker 消费 + 落库 + 状态机 + expired 清理

- **触发者/入口**：asynq worker → Consumer.HandleSpiderRefresh（biz/service/consumer.go:185-244）→ SpiderUseCase.LoadData（biz/service/spider.go:211-288）。
- **调用链**：解码 payload（非法 SkipRetry :186-191）→ 进程内 job 锁（:194）→ **以 job 行为准**读状态（:198）→ 跳过/重排队（:207-227）→ 按 kind 计算平台集合（bind 只跑 pending_full_sync；cron 全平台；手动单平台；跳过插件平台 :234-251）→ 逐平台抓取（:264-276）→ 每平台单事务写 submit_logs（upsert）+ 重建/增量 user_solved_problems + 复位 pending_full_sync（persistFetchedSubmitLogs :635-677）→ 力扣另写 2 张汇总表（:515-634）→ 比赛分别写 contests/contest_participations（:691-812）→ 状态机 spider_sync_statuses（:887-972）→ 清缓存（:998-1003）→ job 终态 + 补投 bind（consumer :233,294-306）。
- **读写**：submit_logs、user_solved_problems、user_platform_stats、user_platform_daily_stats、contests、contest_participations、spider_sync_statuses、spider_refresh_jobs；Redis 缓存。
- **异步/外部**：6 平台 HTTP（30s 超时，spider/http.go:21-25）；力扣限流器（platform/leetcode.go:95-103）。
- **失败模式**：payload 非法/permanent 错误（未绑定、未配置凭据）SkipRetry；多平台部分失败聚合 multiPlatformError 保留错误链（:278-284）；全量结果缩水拒绝覆盖（:679-689）；DB 错误让 asynq 退避重试。
- **幂等/并发**：upsert 唯一键 (user,platform,submit_id)、solved PK、job 中间态写回带 status IN ('queued','running')（:885-916）；进程内 jobLocks 串行（consumer.go:332-355）；出错时迟到写入不会覆盖终态。
- **一致性风险**：抓取事务与 spider_sync_statuses 更新**不在同一事务**（persist 事务只写数据，状态在事务外 :952-972）→ 数据已写但状态写失败时状态会滞后；力扣汇总表与明细的 GREATEST 口径在读取侧合并（AGENTS.md:92），写入侧不校验。
- **测试**：biz/spider_solved_test.go 716 行、task/spider_test.go 668、integration spider_lifecycle_integration_test.go。

### 2.10 插件授权（authorize-code / claim-code / token / revoke）

- **触发者/入口**：学生浏览器授权页 → 5 个手写接口（user/server/http.go:315-400）；脚本 claim-code 白名单（:389-400）。
- **调用链**：AuthorizeCode（plugin_authorization.go:476-525）生成一次性 code 写 Redis（2min TTL，:510）+ state→code 映射（:516）→ 脚本 ClaimAuthorizationCode（:530-551，per-state/per-IP 限流 :535）→ Token（:567-634）：消费 code（GET+DEL，:554-564）→ state 校验（:585）→ risk_version（:592-594）→ PKCE S256（:595-597）→ 用户存在/role3 拒绝（:598-605）→ 生成 90 天 device_token，只存 sha256（:606-627）→ 建 plugin_authorizations。
- **撤销**：Revoke（:728-752）写 revoked_at + Redis 撤销标记 + best-effort 终断同步会话（:753-769）。
- **读写**：plugin_authorizations（user 模块）；Redis luogu:plugin:authorize-code:*、authorize-code-by-state:*、authorization:revoked:<id>；operation_logs（失败/撤销）。
- **异步/外部**：无网络；依赖 Redis 原子性。
- **失败模式**：code 无效 401；scope/state/风险版本不一致 401/403；限流 429；Redis 故障 503（fail-closed）。
- **幂等/并发**：code GET+DEL 一次性；token_hash 唯一；revoke 幂等（DB revoked_at + Redis marker）。
- **一致性风险**：撤销「DB 先写、Redis 后写」；Redis 写失败仍能靠 DB revoked_at 兜底（ValidatePluginToken 先查 DB 撤销，user/bridge.go:93-101）；风险协议版本三处一致（后端/前端/脚本，AGENTS.md:101）是人工约定，无编译期保证。
- **测试**：plugin_authorization 单测 + bridge_test.go（状态判定）。

### 2.11 插件同步 start / page / status + 落库 / 断点 / 幂等回执

- **触发者/入口**：Tampermonkey 脚本 → POST /v1/core/spider/luogu-sync/start、GET …/status、POST …/page（handler core/server/http.go:497-534；无 Cookie、白名单 + CSRF 豁免）。
- **调用链**：start：ValidatePluginToken（user bridge，fail-closed）→ validateStartRequest（client_sync.go:1431）→ 平台/UID 解析（:645-675）→ ensureSyncBinding（QOJ 可自动建绑定；读 users 判 role3，:682-723）→ Redis Lua 状态机（:338-436；keys :115-135；Lua :145-231）→ 写 client_sync_audits（:862-877）。page：session token 鉴权（:1021-1048）→ Redis 分布式锁（:499-505）→ 参数/页序/digest/restart 校验（:1262-1366）→ ImportClientSyncPage 单事务（biz/service/client_sync_import.go:66-152：binding_version 守卫 :72-84、回执幂等 :86-109、submit_logs DO NOTHING :112-121、solved 增量 :124-128、完成时状态机 :133-146）→ 会话回写/审计。
- **读写**：client_sync_audits、client_sync_page_receipts、submit_logs、user_solved_problems、spider_sync_statuses、platforms；Redis luogu:sync:session/token/lock/issuance/active/cooldown/user-sessions/user-uids。
- **异步/外部**：无外部网络；Redis Lua 是核心依赖；单页服务端 sleep 500ms（:551-555）。
- **失败模式**：COOLDOWN 429 / BUSY 409 / REPLAY 返回同一会话 / 绑定变更 401 / 页序错 400 / 会话超时 401 / 写库失败 500 且审计 failed / 页数或条数上限终止并保留断点（:541-548, 1191-1197）。
- **幂等/并发**：会话 Lua 原子；page 用 SETNX 锁；同页同 digest 直接回放；回执 PK(session,restart,page) + digest；binding_version 失配即中断。
- **一致性风险**：Redis 会话状态 + DB 落库两边更新不是同一原子单元（先 DB 事务再写 session，写 session 失败会让客户端重放，但回执幂等兜底）；start 的 Lua 与 ensureSyncBinding 的 DB 写不在同一事务（QOJ 自动建绑定失败可能已消耗会话）。
- **测试**：client_sync 系列测试、导出类 Redis fake；是否有真实 Redis 集成测试**待核实**。

### 2.12 统计与排行榜（首页/平台详情/排行/班级）

- **触发者/入口**：登录用户 → GET /v1/core/statistic/{platform-period,team-period,platform-detail,ranking,class-detail,class-teams,explanation}、/achievement/global-snapshot（core/server/http.go:126-253）+ proto statistic。
- **调用链**：handler 解析参数 → StatisticService（statistic.go + statistic_ops.go + ranking.go + ranking_class.go + ranking_stats.go）→ DAL（dal/statistic.go）或直查 s.data.DB（ranking_stats.go）→ contracts.OrgBridge.ListRankingSnapshot 取组织快照（不 JOIN user 表）→ Go 侧分组求和 → 60s 缓存（ranking.go:256-277；statistic_ops.go:733-795）。
- **读写**：只读 submit_logs/user_solved_problems/user_platform_stats/user_platform_daily_stats + users/classes/teams/team_members（经 contracts）；Redis statistic:*。
- **异步/外部**：无；成就快照用 singleflight + 内存缓存（statistic_ops.go:253,1292-1351）。
- **失败模式**：参数非法 400；班级不存在 404；缓存回源失败返回 500（不写假 0）；全站视图 userId=-1。
- **幂等/并发**：只读；缓存 singleflight（common/data/dal.go:97-114）；排行榜全量算完内存分页（pageSize≤50）。
- **一致性风险**：同一「生涯 AC」在 4-5 处 SQL 重复实现（§0-5），且 statistic/ranking/team_stats 各自定义「本周」起点（§0-10）；教师/测试号/离校过滤在 ranking 与 team_stats 各写一遍（ranking.go:374-380 vs team_stats.go:76-158）。
- **测试**：ranking_test.go 1064 行 + ranking_integration_test.go + ranking_stats 单测；缓存 key/分页/过滤有断言。

### 2.13 任务系统（create/update/archive/manual-check/stats/export/badge/target-summary/admin）

- **触发者/入口**：学生/组长/助教/教师/管理员 → 12 条手写路由（core/server/http.go:559-805）。
- **调用链**：Create（task.go:468-491）：会话 → buildTaskDraft（:494-531）校验标题/时间窗/items/targets → validateCreateTargets（:538-612，按角色+OrgBridge）→ 事务写 tasks/task_items/task_targets → 清 target-summary 缓存。Update（:618-687）：先构建新任务 → 事务内 SELECT FOR UPDATE 旧任务（:633）→ 锁内重读 items/targets + 构建快照（:646-662）→ 归档旧+写快照+建新（:663-673）→ 清 3 类缓存。Archive（:694-755）同锁内快照。ManualCheck（:763-879）：staff 校验 → 锁任务行 → 目标成员校验 → 助教选班班校验 → upsert/delete task_item_checks → 清缓存 → 提交后再判一次（:855）。Stats/Export（task_stats.go:88-114/327-360）：staff 校验 → 全量 loadTaskScope + judgeUsers → 60s 缓存/CSV。Badge（task.go:1057-1099）无缓存逐任务判定。
- **读写**：写 tasks/task_items/task_targets/task_item_checks/task_snapshots；读 user_solved_problems/submit_logs（判定）+ task_item_checks；Redis task:progress/stats/target-summary/datasync。
- **异步/外部**：无；跨模块 OrgBridge 调 user（逐 target，最坏 ~100 次/请求，docs/19 §1.5）。
- **失败模式**：400 参数/403 权限/404 任务/409 已归档或并发；归档后 manual-check 409（:789-791）；分类错误映射到 HTTP（taskMappedError :1392）。
- **幂等/并发**：update/archive/manual-check 全部行锁串行；create 无幂等键/限流（双击可重复建，docs/19 P1-8）；archive 幂等（已归档直接成功）；manual-check upsert PK。
- **一致性风险**：**行锁内做跨模块调用 + 全量判定 + JSON 快照**（:655, :729 + task_stats.go:486-591）→ 大班归档持锁时间长；手动确认撤销会删除唯一记录且无审计（docs/19 P1-9）；invalidateProgressCache(taskID) 不传 userId 时为空操作（task_judge.go:255-272，docs/19 P1-10），进度缓存只靠 60s TTL。
- **测试**：task_integration_test.go 986 行、task_target_summary_integration_test.go、task 系列单测；并发归档/确认有专门测试。

### 2.14 团队（apply/review/transfer/disband/admin）

- **触发者/入口**：学生/组长/管理员 → 17 条手写路由（user/server/http.go:764-1059）。
- **调用链**：Create（team.go:639-695）：登录 → ensureCanParticipateTeams → 一人一队预检 → 事务建 teams+team_members。Apply（:698-758）：团队 active / 满员 / pending 唯一。Review（:762-872）：事务内锁 teams 行（:783）+ 锁申请行（:794）→ 组长校验（:801）→ 锁内数成员（:823-831）→ 加成员 + 取消其他 pending（:832-844）→ 唯一冲突/死锁兜底（:846-857）。Disband/AdminDisband（:1006/1147）→ disbandTeamTx（:1218-1226）。统计：buildMembersAndStats（:1263）走 CoreBridge.GetUserACStats。
- **读写**：teams/team_members/team_applications、operation_logs（后台治理）；只读 core 统计经 contracts。
- **异步/外部**：无。
- **失败模式**：满员 409、重复申请 409、申请人已入队自动取消、死锁提示重试（:852-856）、非组长 403、踢组长 400、解散需队名二次确认。
- **幂等/并发**：行锁 + 唯一索引 uq_team_members_one_team（migration :495）+ pending 部分唯一；审批并发不会超 10 人（设计与测试均有）。
- **一致性风险**：团队统计在 user 侧用 GetUserACStats（core 提供），口径依赖 core_data 实现；团队详情每次请求实时跨模块聚合（≤10 人，可接受）；teams.status=disbanded 与成员行删除同事务（可以）。
- **测试**：team_integration_test.go 746 行 + 单测；并发审批/超员/转让有覆盖。

### 2.15 文化板块（投稿/审核/互动/图片/荣誉墙）

- **触发者/入口**：学生/教师/助教/管理员 → 手写路由（culture_http.go:80-380）。
- **调用链**：Create/Update（culture_article.go:23-119/120-260）：权限/字段/状态机（学生 pending、staff 直发；学生改已发布→重新 pending 并清置顶）→ 事务写 culture_articles + 可选资产。Review（:290-335）：staff 校验 → 事务锁文章行 → 状态机（仅 pending 可审、驳回必填理由）→ 更新 reviewer/published_at。Like/Favorite（culture_interaction.go:39-95）：事务锁文章行 + INSERT ON CONFLICT/DELETE + 计数 ±1。置顶：PG advisory lock + 计数 ≤3（culture.go:34 常量）。Upload（handler culture_http.go:325-355 + service）：MaxBytesReader 2MB、服务端 mime 嗅探、落 UPLOAD_DIR/yyyy/mm/<uuid>；出图走 GET /culture/asset?id=（session 鉴权 + private cache）。
- **读写**：culture_articles/assets/likes/favorites/honors；只读 users（作者名经 UserBridge.GetUsersByIDs）。
- **异步/外部**：无；文件系统是外部依赖。
- **失败模式**：413 图片过大、400 mime 不允许、403 权限/助教不能置顶、409 状态不允许、404 文章/资产。
- **幂等/并发**：like/favorite toggle 幂等（PK + 事务计数）；置顶 advisory lock；审核行锁。
- **一致性风险**：冗余计数与明细表可能不一致（所有写入都走事务 +/-1，删除文章级联，风险低但无对账）；上传文件落盘与 DB 记录非事务（DB 失败会留孤儿文件；wipe 脚本不清 UPLOAD_DIR，AGENTS.md:283）。
- **测试**：culture_integration_test.go、culture_rules_test.go 661 行、单测覆盖状态机/权限/mime。

### 2.16 公告

- **触发者/入口**：staff → proto bulletin 路由 → BulletinService（bulletin.go:61-260）；读到 List/Get。
- **调用链**：Create/Update/Delete 先 bulletinSession + CanManageBulletin（:61-69；失败返回 Code:1,Message 且 HTTP 200）→ 参数校验 → HTML 清洗（:83-91）→ DAL 写 bulletins；写操作无 operation_logs（公告不在审计清单，待核实是否为有意）。
- **读写**：bulletins。
- **异步/外部**：无。
- **失败模式**：权限/参数失败 **HTTP 200 + 业务码**（:63-69, :88-97）→ v1 契约典型问题。
- **幂等/并发**：无幂等键；最后写覆盖。
- **一致性风险**：作者姓名冗余存 author_name（migration bulletin）→ 用户改名后公告作者名不跟随（展示口径问题）。
- **测试**：bulletin 单测（core service 内）。

### 2.17 私信

- **触发者/入口**：登录用户 → 5 条手写路由（user/server/http.go:208-293）。
- **调用链**：MessageService.Send/Thread/MarkRead/UnreadCount/Broadcast（message.go:172-330）→ DAL（dal/message.go:90-330）→ 事务写 direct_message_threads/direct_messages（pair_key 唯一，migration :725,745）；Broadcast 遍历 active 用户逐个发（:300-335）。
- **读写**：direct_message_threads/direct_messages。
- **异步/外部**：无。
- **失败模式**：内容空/长度 400；接收人不存在；自己发自己（待核实拦截点）；广播仅 staff（待核实）。
- **幂等/并发**：发消息非幂等；已读条件更新；pair_key 唯一保证会话唯一。
- **一致性风险**：Broadcast 在单请求内循环所有 active 用户，用户量大时请求超时（当前用户量小，P2）；消息无撤回/软删。
- **测试**：message DAL 单测（user/service 85 条测试中一部分）。

### 2.18 历史做题记录导出（同步单人 + 异步 ZIP + worker + 文件清理）

- **触发者/入口**：登录用户/助教/教师/管理员 → 5 条手写路由（export_http.go:52-190）+ 独立 writer（:187-213）。
- **调用链**：同步 ExportRecords（export.go:214-290）：鉴权/权限（:286-291）→ 限流（:59-105 的 limiter）→ 解析目标 → 读 submit_logs → export_writer.go 拼 6 列 + BOM/CRLF + 文件名清洗 → 审计。异步 CreateJob（:397-504）：权限 CanExportClassData → 限流 → 成员解析（OrgBridge）→ CountSubmitLogsByUser 预检 413 → 写 Redis job（:470，SETNX active 闸门）→ 投 asynq export 队列（:496，失败清 Redis）。Worker RunExportJob（:669-765）：幂等（success+文件在直接返回 :686-690）→ running → 重解析成员/重算行数（:707-742）→ writeAsyncZip 逐成员写 → Finish + 审计 + 清 active。下载 OpenJobFile（:551-584）；列表 ListJobs（:521-550）；文件清理 cron（export_job.go:466-498、task/cron.go:87-124）。
- **读写**：Redis export:job:v1:<id>（hash 24h）、export:user:v1:<uid>（zset 50）、export:user:v1:<uid>:active（SETNX）；文件 EXPORT_DIR；operation_logs；只读 submit_logs + user 组织数据（contracts）。
- **异步/外部**：独立 asynq server（export 队列并发 1、MaxRetry 1、Timeout 10min，event/tasks.go:99-160）；文件系统。
- **失败模式**：413 超限（创建 + worker 双预检）；409 已有进行中任务；503 异步不可用（消费者启动失败降级）；失败落 failed + 审计；非本人/过期统一 404。
- **幂等/并发**：jobId 32 hex；active SETNX 10min 闸门；asynq TaskID=jobId 去重；worker 幂等；中断重投有专门处理（:692-702）。
- **一致性风险**：任务状态真相在 Redis（无 PG 表），Redis 内存策略/重启会丢状态（noeviction 红线）；导出期间班级/团队变化按 worker 时点重新解析（有意设计）；JOB TTL 与文件 mtime 双 24h。
- **测试**：export_integration_test.go、export_job_integration_test.go、export_async_test.go 757 行；上限/幂等/中断有覆盖。

### 2.19 比赛数据与平台赛历

- **触发者/入口**：「我参加的」proto contest_log 路由（contest.go:32/61/231）；赛历 GET /v1/core/contest/calendar（core/server/http.go:815-846）；抓取 cron（task/contest_calendar.go:44-131 + CronTask.Do :98-105）。
- **调用链**：赛历 task 按固定 cron（CF/AtCoder 每小时 20 分、力扣每 6 小时 25 分）→ 各平台 Fetcher（spider/calendar/*，共享 30s http client + 浏览器 UA，每轮每平台 1 请求）→ upsert contest_calendar（只 upsert 不删）→ 查询服务 contest_calendar.go 计算 phase（不落库）→ 返回。
- **读写**：contest_calendar（写）；contests/contest_participations（reader，spider worker 写）；只读统计服务。
- **异步/外部**：3 平台 HTTP（CF API / AtCoder HTML / 力扣 GraphQL）；cron 单轮 45s、单平台 20s（:28-36）。
- **失败模式**：单平台失败只记日志保留旧数据；首轮 30s 延后（可由 stopCh 取消）。
- **幂等/并发**：唯一 (platform,platform_contest_id) upsert；first_seen_at 不变（有测试）。
- **一致性风险**：赛历与「我参加的比赛」两套模型/接口分离（有意，红线 §八-6）；过期赛程不清理（15 §7 可选不做）。
- **测试**：三平台 fixture 解析单测 + contest_calendar_integration_test.go + cron 注册/取消单测。

### 2.20 操作日志 / 缓存管理 / 成就快照

- **触发者/入口**：GET /v1/core/operation-logs、GET/POST /v1/core/statistic/cache-status|cache-clear、GET/POST /v1/core/snapshot（core/server/http.go:268-342）。
- **调用链**：OperationLogs（statistic_ops.go:929-990）：仅 IsCoachOrAdmin（:933-939）→ 只查 service=core_data。ClearCache（:852-885）：IsCoachOrAdmin → statisticCacheClearPlan（:885-916）精确 DEL + 有限前缀 UNLINK → 审计。Snapshot（:1363-1457）：读/写 feature_snapshots（唯一键 user+kind）+ 清理 >30 天（:263-311）→ 审计。
- **读写**：operation_logs（读）、feature_snapshots（读写删）、Redis 缓存前缀。
- **异步/外部**：无。
- **失败模式**：非 staff 403；非法 kind 400；缓存清理用 SCAN 有限前缀（:894-916）。
- **幂等/并发**：清缓存幂等；快照 upsert；清理任务用包级 mutex+时间节流（:260-261）。
- **一致性风险**：教师（role3）看不到操作日志/不能清缓存（与「教师只读全站」的边界需产品确认）；feature_snapshots 已无 AI 总结调用方（15 §3.2 S20 已下线），却保留读写接口，属于「僵尸能力」。
- **测试**：cache plan/日志单测。

---

## 3. 代码边界问题清单（P0~P3）

### P0

**CB-01 分层失守：service 同时是 usecase + repo**
- 现象：29 个 service/biz 文件直接使用 *gorm.DB/*redis.Client 共 185 处；GORM 事务 37 处中 31 处开在 service/biz（DAL 5、task 1）。
- 证据：app/core_data/internal/service/statistic_ops.go（32 处 DB/Redis）、client_sync.go（20）、service/spider.go（17）、biz/service/spider.go（13）、user/internal/service/auth.go（12）；ranking_stats.go 直接 s.data.DB.WithContext(ctx).Raw(...)；task_stats.go:486-591 直接收 *gorm.DB 构建快照。
- 影响：v2 目标架构要求「repo 是唯一 SQL 层」（总纲 §4.1 规则 3），现状 0 分起点；每搬一个 v2 域都要连带重写 service，工时估算会严重低估（总纲 P2~P6 合计 25~35 人日偏乐观）。
- 建议：域拆分第一步先为每个域冻结 repo 接口（只暴露查询/写方法），用现有单测做行为锁，再迁 v2 handler；不要先拆文件。

**CB-02 跨模块边界单向门（core_data → user 泄露）**
- 现象：boundary_test 只扫描 app/user 是否出现 core 表名（boundary_test.go:31-42,64-105），反向无守卫。
- 证据：core_data 直读 users：service/client_sync.go:685（Table("users") 判 role3）、biz/service/team_stats.go:109,141（原始 SQL FROM users u）；core_data 直接删 plugin_authorizations：biz/service/client_sync_import.go:179,188（注释 :154-160 自认「仅此一处」例外）。
- 影响：「组织数据归 user、OJ 数据归 core_data」的所有权在代码层不成立；v2 若按域拆服务/包，这些 SQL 会成为隐式跨域写。
- 建议：补 TestCoreDataDoesNotTouchUserTables（白名单仅保留 operation_logs + 经 contracts 的调用）；把 role3 判定加进 contracts.PluginTokenInfo（已有 RoleID，client_sync 直接用）；plugin_authorizations 的删除改为 contracts.UserBridge.PurgePluginAuthorizationsTx（由 user 实现、接受 tx）。

**CB-03 响应/错误写出 4+1 套并行**
- 现象：writeHTTPJSON（core http.go:465-486）58 次；ctx.Result(（user 50 次，proto 信封）；writeExportJSON/writeExportJSONError（export_http.go:187-213，业务码 40001 等）；platform-period 特例 {code:0,data}（http.go:142）；kratos 默认 codec 错误体（proto 路由）。
- 影响：v2 problem+json 无法「一处替换」；前端 3 套错误判断（api.ts:2565/2572/46，20 §2.2）来自后端 3 套错误 shape；同接口 401 也可能是 3 种体。
- 建议：P0 阶段先建 internal/server/respond（总纲 §4.2 httpkit）并**只用于 v2**，同时给 v1 加契约测试钉住现状；P7 前逐域切换，禁止新代码直接写 JSON。

**CB-04 全局可变状态/单例装配**
- 现象：boundCoreServices atomic.Pointer（core http.go:83）、boundServices（user http.go:36）必须「先 Bind 再 Register」，否则 panic（:98-100/:48-50）；包级 singleflight/内存缓存/限流：common/data/dal.go:24、statistic_ops.go:253,260、task_problem.go:36、luogu_resolver.go:74、platform/leetcode.go:67,103。
- 影响：单测无法并行构造两套模块；v2 并行期可能出现两套 handler 共用同一全局；缓存/限流在测试中互相污染。
- 建议：把 Bind*Services 改为 RegisterHTTP(s, services) 显式传参（v2 直接这样做）；包级缓存/限流改为依赖注入的实例字段（export/plugin 已是这个模式，可复制）。

### P1

**CB-05 god file 职责混杂**
- 证据：§1.3 Top20；典型：statistic_ops.go 混合平台详情/审计/缓存/成就快照/操作日志；client_sync.go 混合 Redis Lua/校验/落库/审计/错误码；task.go 混合建改归档/判定/统计/导出/快照；team.go 混合 CRUD/权限/统计/事务；user/server/http.go 混合 auth/roster/plugin/team/class 51 条路由。
- 影响：任何单点改动都要读 1000+ 行；测试难定位；v2 薄 handler 需要把这些职责重新切开。
- 建议：按「查询/命令/缓存/审计」四类抽，先抽 §3 CB-01 的 repo，再拆 transport。

**CB-06 重复实现：统计口径 SQL 4+ 份**
- 证据：dal/statistic.go:316-375,769（生涯 AC）、service/ranking_stats.go:156-260（AC/窗口聚合）、biz/service/team_stats.go:94-160（团队 AC）、dal/task.go:511-556（任务窗口 AC）、biz/service/spider.go:106-157（solved 重建）。周起点三份：ranking.go:157-167、team_stats.go:44-75、dal/statistic.go:42-60。
- 影响：口径漂移（metrics-auditor 独立报告应能对上）；v2 只读统计域搬迁时无法确定「唯一口径」。
- 建议：先抽 statisticsql 包（纯 SQL 构造 + 参数），4 处改调用；加「同数据两实现结果一致」的 golden test。

**CB-07 缓存 key/失效清单 4 套不一致**
- 证据：三份失效清单（§0-6）+ statisticCacheClearPlan（statistic_ops.go:885-916）与 statisticUser/Global/LegacyCachePrefixes（:766-795）；key 拼接散落 12 组命名空间（§1.5）。
- 影响：改一个统计缓存口径可能漏清 → 线上脏读 60s~48h；v2 引入统一缓存层时无法迁移。
- 建议：建 app/common/cachekey（命名 + version + 失效函数），三份实现收敛；删除「SCAN 前缀」路径或统一成 UNLINK 白名单。

**CB-08 权限判断分散（8 个 require* + 12 处能力方法）**
- 证据：user/server/http.go:631-640（handler 内管理员校验）、user/internal/service/admin.go:400-416、class.go:405-428、helpers.go:16-24、core/service/task.go:1378-1386、core/service/spider.go:266-273；能力方法 app/common/utils/auth/session.go:53-200。
- 影响：v2 统一 401/403 problem 映射时，需逐处判断「哪个 helper 先触发」；handler 层权限会让 v2 薄 handler 继续承载授权。
- 建议：统一为「transport 只做 authenticate，usecase 做 authorize」；handler 里的 requireAdminHTTPContext 移到 service（roster 4 条路由）。

**CB-09 事务边界跨模块/锁内重活**
- 证据：删号 profile.go:235-256（user tx → core PurgeUserDataTx）；任务归档 task.go:655,729（行锁内 bridge + 全量判定 + JSON）；插件同步落库事务（client_sync_import.go:71-147）；换绑清 8 表同事务（service/spider.go:909-939,949-971）。
- 影响：跨模块事务让「域服务化」无法直接拆库/拆服务；锁内跨模块调用放大慢查询阻塞（大班归档秒级）。
- 建议：跨模块清理改为「domain event + 补偿/核对任务」或保留同库但把 core 侧清理抽成 contracts 显式方法（已部分做）；快照构建移出锁（用版本号 CAS）。

**CB-10 请求体/并发保护缺失面**
- 证据：JSON body 无大小限制（除 problem/resolve http.go:796、culture upload、roster）；create 无幂等/限流（task.go:468-491）；限流 7 套进程内（§0-9）。
- 影响：v2 幂等键/429 需要从头建，且旧接口无保护会继续被刷。
- 建议：在 v2 httpkit 统一 MaxBytesReader + Idempotency-Key Redis 去重；旧接口先加 Nginx 限流兜底。

**CB-11 时间源/时区分散**
- 证据：66 处 time.Now()；9 处 LoadLocation("Asia/Shanghai") 各自 fallback（team_stats.go:31-35、dal/statistic.go:42-45、export_writer.go:185-188、ranking.go:149-152、spider/platform 各平台、cron.go:78）；只有 export/plugin/claim/contest_calendar/spider task 可注入 clock。
- 影响：跨时区/测试时无法冻结时间；「本周/当日/热力图」口径测试只能靠真实时钟；v2 时间字段改 RFC3339 时更易出错。
- 建议：统一 app/common/clock（Clock 接口 + Asia/Shanghai Location 单例），service 注入；SQL 侧 timezone 参数统一传参。

**CB-12 外部 HTTP 客户端/UA/超时分散**
- 证据：spider 共享 NewHTTPClient（spider/http.go:21-25，30s）；contest_matrix 每次 new client（contest_matrix.go:216,287,400，10/15s）；UA 两种（codeforces.go:146 WUST-ACM-Tracker vs :254/qoj.go:69 Mozilla）；力扣全局限流（leetcode.go:95-103）。
- 影响：超时/重试/UA/限流不可统一治理；v2 若把赛历迁到独立 job 会复制这些差异。
- 建议：抽 httpclient.New(platform) 统一 Timeout/UA/重试；cron 任务用同一 client。

**CB-13 异步 payload 契约无版本、双真相**
- 证据：event/tasks.go:36-46（spider payload 5 字段）、:108-119（export payload 9 字段）无 schema_version；consumer 读 job 行覆盖 payload（consumer.go:197）；导出状态 Redis hash（export_job.go:289-300,558-566）无 PG 备份。
- 影响：字段演进/回滚只能靠兼容注释；Redis 重启/误清导致 job 永久丢失（noeviction 红线只是缓解）。
- 建议：payload 加 version:int + 解码器分支；导出 job 增加 PG 审计行（或至少 24h 内可重建）；v2 202 轮询契约以此为真相。

**CB-14 task stats/export 越权面 & target-summary 枚举**
- 证据：task_stats.go:88-99（只验 staff，不验班级范围），且 export 同行（:327-339）；task_target_summary.go:68-99（只验登录，任意 class/team ID 可查完成任务数/成员数）。
- 影响：助教可导出任意班学号 CSV；任意学生可枚举班级任务完成率（IDOR 低敏感但违反最小权限）。
- 建议：v2 统一 authz 表（角色 × 资源归属），target-summary 校验「本人班/队或 staff」。

### P2

**CB-15 handler 承载业务/IO**
- 证据：roster preview 在 handler 读 multipart/限大小/取 session（user/server/http.go:460-490）；文化上传 handler 做 MaxBytesReader+multipart（culture_http.go:325-355）；task export handler 写 CSV+BOM（core/server/http.go:674-723）；culture asset handler 设置响应头（culture_http.go:357-380）；解析参数在 handler 内逐条 parseQueryInt64（core http.go:420-456）。
- 影响：v2 薄 handler 目标（≤80 行/文件）与现状相反；上传/导出逻辑无法被 usecase 测试直接覆盖。
- 建议：抽 multipartkit/csvkit 到 httpkit，handler 只做 decode→call→write。

**CB-16 命名/契约双轨**
- 证据：手写 operation 常量与路由路径双份（core http.go:28-65 vs user http.go:96-125）；JSON camelCase 手写 DTO（如 TaskCreateRequest json tag）与 DB snake_case 映射在 service（AGENTS.md:90）；openapi 132 path 与实现无自动校验（20 §2.3）。
- 影响：v2 生成类型会与手写 DTO 冲突；须先决定 DTO 迁移顺序。
- 建议：v2 域内 DTO 全部生成；v1 保留手写但冻结字段。

**CB-17 包结构命名混乱**
- 证据：core_data/internal/biz 仅 1 个 25 行 usecase（user 侧）；core_data 有两套「service」：internal/service（15,839 行）与 internal/biz/service（2,224 行）；Dal 构造参数不一致（dal.NewStatisticDal(db, rdb) vs dal.NewTaskDal(d)，module.go:68-77）。
- 影响：新人/代码生成规则无法统一；v2 目录规则（总纲 §4.1）需要明确落点。
- 建议：明确「transport / usecase / repo / domain」四层映射到现有包，一次性重命名（可分批 alias）。

### P3

**CB-18 错误/日志文案与响应细节**
- 证据：公告权限失败 HTTP 200+Code 1（bulletin.go:63-69）；登录失败 HTTP 200（auth.go:130-151，docs/02 API-12）；platform-period 响应无 message（core http.go:142）。
- 建议：v2 统一 problem；v1 标 Deprecation 时在文档列明这些例外。

**CB-19 指标/缓存监控零散**
- 证据：/spider/health（spider.go:437-475）、/statistic/cache-status（statistic_ops.go:796-851）各自实现；无统一 metrics/trace（总纲 §3.6 要求 X-Request-ID，目前无）。
- 建议：v2 在 httpkit 统一 trace_id + 基础 metrics。

**CB-20 注释与实现的「真相分裂」风险点（已核对，暂列观察）**
- 例：ranking_stats.go:1-11 注释称「不 JOIN users/classes/teams」，但 team_stats.go 同类统计却 FROM users；service/spider.go:784 注释「无服务端凭据平台……不再入队」，实际之后仍有入队分支（:801，按 platform 分支，行为正确但易误读）。
- 建议：文档化「跨模块直接 SQL」白名单，避免口头约定。

---

## 4. 业务边界问题

### 4.1 数据表所有权矩阵（36 表 × 写入口 × 现状模块 × 实际越界）

图例：✅ 主写；R 只读；⚠ 有越界/例外；— 无。

| # | 表 | 业务域 | 写入口（15 §3） | 代码主写模块 | 实际越界/例外 | 证据 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | users | 身份 | S1~S5 | user | core_data 只读（role3 判定）⚠ | client_sync.go:685；team_stats.go:109,141 |
| 2 | plugin_authorizations | 身份 | S16 | user | core_data 直接 DELETE ⚠ | client_sync_import.go:179,188 |
| 3 | operation_logs | 审计 | S2~S18 | user + core_data（共用，service 列区分） | 双方写；boundary 白名单 | model/operation_log.go:8-12；audit.go:14-38；user dal/operation_log.go:10 |
| 4 | system_configs | 配置 | S3/管理 | user（教师邀请码） | — | auth.go:423-461 |
| 5 | classes | 组织 | S7/S8 | user | core_data 经 contracts 只读 | contracts/org.go:41-46 |
| 6 | roster_batches | 组织 | S6/S7 | user | — | roster.go:235-248,311-416 |
| 7 | roster_entries | 组织 | S2/S6/S7 | user | — | claim_register.go:216-250 |
| 8 | platforms | 同步控制 | S14 | core_data | user 经 CoreBridge 只读 | contracts/bridge.go:91-92 |
| 9 | spider_sync_statuses | 同步控制 | S14/S15/S17/S18 | core_data | — | service/spider.go:852；biz/spider.go:919 |
| 10 | spider_refresh_jobs | 同步控制 | S15/S18 | core_data | — | task/spider.go:130-260 |
| 11 | client_sync_audits | 同步控制 | S17 | core_data | — | client_sync.go:862 |
| 12 | client_sync_page_receipts | 同步控制 | S17 | core_data（biz import） | — | client_sync_import.go:100 |
| 13 | contests | OJ 数据 | S18 | core_data | — | biz/spider.go:691-812 |
| 14 | contest_participations | OJ 数据 | S18/S22 | core_data | — | 同上 |
| 15 | contest_calendar | OJ 数据 | S19 | core_data | — | task/contest_calendar.go |
| 16 | submit_logs | OJ 数据 | S17/S18/S22 | core_data | — | biz/spider.go:635；client_sync_import.go:112 |
| 17 | user_solved_problems | OJ 数据 | S17/S18 | core_data | — | biz/spider.go:106-157 |
| 18 | user_platform_stats | OJ 数据 | S18 | core_data | — | biz/spider.go:515-634 |
| 19 | user_platform_daily_stats | OJ 数据 | S18 | core_data | — | 同上 |
| 20 | teams | 团队 | S9 | user | core_data 经 contracts 只读 | contracts/org.go:48-54 |
| 21 | team_members | 团队 | S9 | user | 同上 | 同上 |
| 22 | team_applications | 团队 | S9 | user | — | team.go:743-756 |
| 23 | tasks | 任务 | S10 | core_data | — | task.go:480 |
| 24 | task_items | 任务 | S10 | core_data | — | 同上 |
| 25 | task_targets | 任务 | S10 | core_data | — | 同上 |
| 26 | task_item_checks | 任务 | S10 | core_data | — | task.go:781-847 |
| 27 | task_snapshots | 任务 | S10/S21 | core_data | — | task_stats.go:486-591 |
| 28 | culture_articles | 文化 | S11 | core_data | — | culture_article.go |
| 29 | culture_assets | 文化 | S11 | core_data | — | culture.go upload |
| 30 | culture_likes | 文化 | S11 | core_data | — | culture_interaction.go:39 |
| 31 | culture_favorites | 文化 | S11 | core_data | — | culture_interaction.go:72 |
| 32 | culture_honors | 文化 | S11 | core_data | — | culture 荣誉接口 |
| 33 | bulletins | 公告 | S12 | core_data | — | bulletin.go:61-220 |
| 34 | direct_message_threads | 私信 | S13 | user | — | dal/message.go:90-145 |
| 35 | direct_messages | 私信 | S13 | user | — | 同上 |
| 36 | feature_snapshots | 快照 | S21（S20 已删） | core_data | 已无业务调用方（僵尸接口） | statistic_ops.go:1363-1457；docs/15 §3.2 S20 |

**平台/同步/授权的跨表一致性链**：platforms（binding_version）↔ spider_sync_statuses（PK user+platform，唯一状态行）↔ plugin_authorizations（token_hash、revoked_at）；三方无 DB 外键，靠代码：
- 绑定 upsert 事务同时重置同步状态（service/spider.go:922-937）；
- 同步导入时校验 binding_version（client_sync_import.go:72-84）；
- 扫码/撤销时同时写 DB revoked_at + Redis marker（plugin_authorization.go:728-752）；
- 删号/换绑在同事务清三表（client_sync_import.go:161-189）。
风险：任何新写入口（如管理端手动建绑定）必须复制这 3 步，否则会漏。

### 4.2 隐式状态机清单（15 条）

| # | 对象 | 状态 | 迁移点 | 并发保护 | 备注 |
| --- | --- | --- | --- | --- | --- |
| 1 | spider_refresh_jobs | queued→running→success/failed/expired | task/spider.go:130-260；biz/service/spider.go:887-916 | 部分唯一索引 + 行锁/advisory；中间态写回带 status IN | expired 由 cron 每 10 分钟清理（cron.go:82） |
| 2 | spider_sync_statuses | idle/queued/running/success/failed + mode + pending_full_sync | service/spider.go:852-867；biz/spider.go:919-972；client_sync_import.go:136-146 | PK(user,platform)；调用方事务 | 无 DB 层 CHECK 约束迁移顺序 |
| 3 | platforms.binding_version | 同名不变、换号+1 | service/spider.go:837-844 | 事务内 SELECT FOR UPDATE + Upsert | 守卫在同步导入（client_sync_import.go:72-84） |
| 4 | plugin_authorizations | active→revoked/expired | plugin_authorization.go:567-752；user/bridge.go:93-101 | token_hash 唯一；Redis 撤销标记 fail-closed | 风险协议版本三处人工一致 |
| 5 | 插件同步会话（Redis） | issuing→active→cooldown/done/expired/terminated | client_sync.go:115-231,338-436,467-624 | Lua 原子 + SETNX 锁 + cooldown | 状态与 DB 审计双写 |
| 6 | roster_batches | previewed→committed/aborted/failed | roster.go:311-324 | CAS WHERE status=previewed | DB CHECK 无状态迁移约束 |
| 7 | roster_entries.claim_status | pending→claimed（left/absent 预留） | claim_register.go:228；roster.go:351 | 同事务 + 唯一索引 | left/absent 当前无写入口（手动改 users.status） |
| 8 | tasks | active→archived（不可逆） | task.go:663-673,737-746 | 行锁 + 快照 | 修改=归档+新建；手动确认 409 后禁止 |
| 9 | task_item_checks | 存在=manual 完成 / 删除=回自动 | task.go:834-846 | PK(item,user) + 任务行锁 | 撤销无审计 |
| 10 | team_applications | pending→approved/rejected/cancelled | team.go:782-845 | 行锁 + pending 部分唯一 | 申请人入他队自动取消 |
| 11 | teams | active→disbanded | team.go:1006-1034,1147-1174 | 行锁 + disbandTeamTx | 解散删成员行（不做软删） |
| 12 | culture_articles | draft/pending/published/rejected/archived | culture_article.go:23-335 | 行锁 + 状态机函数 | 学生改已发布→pending；置顶≤3 advisory lock |
| 13 | users.status + token_version | active/left/graduated/disabled + 吊销 | admin.go:282-333；profile.go:245；dal/profile.go:122-166 | 事务 + Redis TV | 状态/角色变更强制重登 |
| 14 | export job（Redis hash） | queued→running→success/failed | export_job.go:200-300；export.go:669-765 | SETNX active 闸门 + asynq TaskID | 无 PG 状态表 |
| 15 | 教师邀请码（system_configs） | 无状态，键值覆盖 | auth.go:423-461 | 无 | 只影响注册 |

### 4.3 跨域不变量（现状与风险）

| 不变量 | 维护点 | 风险 |
| --- | --- | --- |
| users.class_id/elective_class_id ≡ 该学生最近 committed roster 条目的班级 | 认领（claim_register.go:208-213）、commit（roster.go:358-382） | **后台 UpdateOrg 改班不写名单**（admin.go:262-281）；改学号后 syncRosterClaim 在事务外 best-effort（:343-349）→ 可永久不一致 |
| 一人一队：team_members.user_id UNIQUE | migration :495 + 审批（team.go:812-831） | 无跨表不变量；解散/踢人删行，靠行锁 |
| task_targets 成员实时解析（不落成员快照） | resolveMembers（task.go:334-426，每次请求 OrgBridge） | 转班/离校即时生效；归档快照是唯一历史（task_snapshots） |
| platforms ↔ spider_sync_statuses 1:1 | 绑定 upsert 同事务；PK 约束 | 插件自动建 QOJ 绑定也走 ensurePluginSyncStatus（client_sync.go:727-738） |
| submit_logs 零假行 / 力扣汇总只写 2 表 | 抓取/导入路径（biz/spider.go:635-677；client_sync_import.go:112-128） | 新平台接入若实现 AggregateFetcher 需遵守（AGENTS.md:88） |
| contests/contest_participations vs contest_calendar 分离 | 不同写入路径与接口（task/contest_calendar.go；biz/spider.go:691） | 解绑/清库不影响赛历；无交叉约束 |
| users.deleted_at ↔ 所有用户数据 | DeleteUser 同事务 Purge（profile.go:235-256） | core_data 表无 FK 到 users；若未来新增表忘记加进 Purge 列表（purge.go:36-52）会留孤儿数据 |
| operation_logs.service 归属 | 写入方显式设置（core audit.go:30；user dal/operation_log.go:10） | 查询方必须按 service 过滤；新增审计点容易漏 |

### 4.4 只在前端实现的业务规则

| 规则 | 前端证据 | 后端是否也有 | 风险 |
| --- | --- | --- | --- |
| 密码先做无盐 SHA-256 再提交 | src/utils/hash.ts:8；src/utils/api.ts:2704,2773-2779,2935,3027-3028；src/views/Login.vue:114 | 后端只按「收到的串」bcrypt（auth.go:142）；无协议说明 | **v2 认证契约若直接改 JSON 密码语义，会把全端登录打挂**；docs/02 FE-07 在账 |
| 角色落地页（教师/助教→/coach/overview，管理员→/dashboard） | src/utils/role.ts:31-38 | 后端无 | 纯 UX，可接受；v2 需在契约外文档化 |
| 团队展示「x / 10 人」与满员禁用 | src/utils/team.ts:11；src/views/Dashboard/Teams.vue:119 | 后端有 isTeamFull（team.go:740,827） | 双实现，改上限需同步两处 |
| 任务时间窗 ≤366 天/必填 | src/utils/taskDraft.ts:182-185 | 后端 normalizeTaskWindow（task.go:503） | 双实现，口径要一致 |
| 排行/详情时间格式化（Asia/Shanghai） | 前端 format 函数（多处） | 后端返回 unix 秒 | v2 改 RFC3339 时前端展示层要同步 |
| /problem、/star 占位假数据 | docs/02 BIZ-19 | 无（已知遗留） | P2 遗留，需隐藏入口或做空页 |

> 结论：**没有发现「后端完全缺失的关键业务规则」**；主要风险是密码预哈希这种「协议层规则只在前端」。其余均为双实现，需要 v2 契约统一。

---

## 5. 可测试性障碍与现有测试盘点

### 5.1 现有测试资产

| 类型 | 数量 | 覆盖重心 | 缺口 |
| --- | --- | --- | --- |
| 纯单测（无 tag） | 624 个 Test | 爬虫解析/判题归一/任务规则/权限矩阵/缓存 key/参数归一/状态机纯函数 | service 与 handler 的编排层覆盖低 |
| 集成测试（-tags=integration） | 17 文件 | 真实 PG：班级/名单/团队/任务/文化/排行/导出/迁移/生命周期 | **CI 不跑**；需共享 PG 串行 |
| handler 测试 | 13 个 Test（core/server 11、user/server 2） | 少量路由参数/响应 | 110 个手写 handler 基本无 HTTP 级测试 |
| 契约测试 | 0 | — | 无 openapi↔路由/响应校验（20 §8 第 2 条） |
| 前端 | — | — | 由前端审计员覆盖 |

### 5.2 可测试性障碍（按影响排序）

1. **DB/Redis 直接耦合在 service**：测一个用例要构造 *gorm.DB/*redis.Client（26 文件 185 处）；现有做法是 sqlmock/内存 fake + 集成测试，职责边界不清。
2. **事务开在 service**：想测「失败回滚」必须真 DB；跨模块事务（删号）要求 core_data 的 Purge 与 user 事务一起测。
3. **全局单例/包级缓存**：boundServices、cacheFlights、成就缓存、限流 Map 无法在测试间隔离，测试必须串行/清理。
4. **时间不可注入**：ranking/team_stats/statistic SQL 用真实 time.Now；周/日窗口测试依赖运行时钟（部分用固定 now 参数，但 service 层多处仍直接取）。
5. **Redis Lua 状态机**：插件同步核心逻辑在 Lua 里（client_sync.go:145-231），Go 单测只能通过 fake/真 Redis；是否有 miniredis 依赖**待核实**。
6. **asynq 时序**：consumer 的 retried/requeue/SkipRetry 依赖 asynq 上下文（consumer.go:269-286），单测用注入 retryCountFn；真实重试语义只能集成验证。
7. **外部 OJ**：平台抓取靠 testdata fixture 离线测试（好），但 contest_matrix/官方排名是真实 HTTP（contest_matrix.go:216,287,400），无 fixture 注入点，单测不可跑（待核实是否有 httptest 覆盖）。
8. **bcrypt cost=12**：认证类测试慢；无「低成本模式」开关（待核实）。
9. **文件系统**：文化上传、名单解析、导出写盘都依赖文件系统，无统一 fstest 抽象。
10. **测试数据构造**：36 表 + 大量 CHECK/唯一约束，集成测试需按顺序建全套数据（roster→class→users→team→task），openIntegrationDB 每次 DROP schema 重建，单测慢且只能串行（-p 1）。

### 5.3 v2 拆分后测试形态建议（给 test-strategist 的输入）

- 每个域拆出 repo 接口后，usecase 可用内存 fake 测（不需要 PG/Redis）。
- 缓存 key/时间/限流抽成依赖注入后，可用固定 clock / fake limiter 断言。
- 为 110 条 v1 路由补「路由→handler→HTTP 状态/错误体」快照测试（可用现有 v1 行为做 golden，P7 下线时删除）。
- v2 从第一天起加 kin-openapi 契约测试 + 路由覆盖测试（总纲 §8.1 第 4/5 条）。

---

## 6. 优先级问题表（建议修复顺序）

| 序 | ID | 级别 | 问题 | 建议归属域 | 与三合一计划的关系 |
| --- | --- | --- | --- | --- | --- |
| 1 | CB-01 | P0 | service 直连 DB/Redis，repo 层缺失 | 全局/后端架构 | 业务拆分第 0 步：定义 repo 边界（不写代码也要先出接口清单） |
| 2 | CB-02 | P0 | 跨模块反向泄漏（users/plugin_authorizations） | 身份/组织域 + 同步域 | 先补 boundary 双向守卫，再谈拆域 |
| 3 | CB-03 | P0 | 响应/错误 4+1 套 | transport/契约 | v2 P0 阶段做 httpkit；v1 只冻结不改 |
| 4 | CB-04 | P0 | 全局单例/包级状态 | 全局 | 与 P0 骨架一起把 v2 装配改成显式注入 |
| 5 | CB-05 | P1 | god file 职责混杂 | 各域 | 在 repo 抽取时顺带拆文件（不是先拆后抽） |
| 6 | CB-06 | P1 | 统计口径 SQL 4+ 份 | 统计域 | 统计域搬 v2 前先收口 SQL；与 metrics-auditor 对账 |
| 7 | CB-07 | P1 | 缓存 key/失效清单不一致 | 统计/同步域 | 先建 key 注册表，再迁 v2 缓存层 |
| 8 | CB-08 | P1 | 权限 helper 分散 | 身份域 | v2 authz 统一 + 错误映射前置 |
| 9 | CB-09 | P1 | 跨模块事务/锁内重活 | 身份+任务+同步 | 拆域前必须决定「同库跨域事务」是否保留 |
| 10 | CB-10 | P1 | body/幂等/限流缺失 | 全局 | v2 httpkit 统一；旧接口 Nginx 兜底 |
| 11 | CB-11 | P1 | 时间源/时区分散 | 全局 | 抽 Clock 后再搬统计/任务接口 |
| 12 | CB-12 | P1 | 外部 HTTP 分散 | 同步/赛历 | 抽 httpclient 后接平台 job |
| 13 | CB-13 | P1 | asynq payload 无版本/双真相 | 同步/导出 | 导出域 v2（P1 试点）必须先定 job 契约 |
| 14 | CB-14 | P1 | task stats/export 范围越权、target-summary 枚举 | 任务/统计域 | v2 任务接口 authz 表先定 |
| 15 | CB-15 | P2 | handler 承载业务/IO | transport | v2 薄 handler 时按域改 |
| 16 | CB-16 | P2 | 契约双轨/命名 | 契约 | v2 生成类型 + v1 冻结 |
| 17 | CB-17 | P2 | 包结构命名混乱 | 全局 | 与 CB-01 同批处理 |
| 18 | CB-18 | P3 | 200+业务码/无 message 等 | 契约 | v2 修；v1 记录 |
| 19 | CB-19 | P3 | 健康检查/监控零散 | 全局 | v2 httpkit 顺带 |
| 20 | CB-20 | P3 | 注释与实现不一致 | 全局 | 文档化白名单 |

**建议顺序（对应总纲 P0~P7）**：
1. 先做 **CB-01/CB-02/CB-04** 的「边界冻结」（repo 接口清单 + 双向 boundary test + v2 显式装配），不写业务代码；
2. **CB-03/CB-10/CB-11** 进 httpkit（v2 P0 骨架），旧 v1 不动；
3. 导出域试点（P1）时顺带 **CB-13**；
4. 统计/排行（P3）前做 **CB-06/CB-07**；
5. 任务/团队/身份（P2/P4/P5）前做 **CB-08/CB-09/CB-14**；
6. **CB-05/CB-15/CB-17** 在每域搬迁时随域拆，不单独立项。

---

## 7. 未覆盖 / 待核实

1. **未逐行读**：contest_matrix.go（950 行）、contest_official_rank.go、各平台 spider 实现细节（1056 行 leetcode 只读结构）、cmd/roster-import CLI、25 个 pb.go、部署脚本（只看了 CI/Makefile）。
2. **待核实（需运行/线上）**：
   - 教师（role3）视角：target-summary/task stats 是否有额外隐藏限制；
   - 删号路径的集成测试文件是否存在（17 个 integration 文件中未见 profile/delete 专属）；
   - 前端密码 SHA-256 的兜底口径（后端是否接受明文/哈希双形态——从 Login 代码看只按提交串 bcrypt，应只接受哈希口径）；
   - 并发「班级删除 vs 用户入班」是否可能留下指向 archived 班的用户；
   - client sync 的 Redis 测试是否用 miniredis（未查 go.mod 依赖）。
3. **未量化**：SQL 级慢查询分布、真实 QPS/缓存命中率、Redis 内存占用、请求体最大值分布；需 metrics-auditor/线上数据补充。
4. **与其它成员交叉点**：业务域拆分映射（domain-architect）、测试策略（test-strategist）、统计口径（metrics-auditor）、残余风险与标准核对（risk-researcher）——本附录只负责「后端事实与边界」，拆分结论以 Lead 汇总稿为准。

---

> 附：本文件生成时间 2026-12-06 22:20（Asia/Shanghai），审查基线 backend 46e3289 / frontend ff574ef；所有数字均可用文中命令复现。
