# JUFE Algo Backend — 开发者与 AI 必读

> ⚠️ **旧实现已删除（2026-12-08 合并）**：`app/user`、`app/core_data`、`api/core|user`、`third_party/`、根 `openapi.yaml`
> 与旧的 Kratos/Redis/asynq 技术栈**已从仓库移除**，仅保留在 git 历史（tag `legacy-before-greenfield`）。
>
> **当前代码是新架构**：Go 1.26 标准库 `net/http` + OpenAPI 生成（strict-server）· PostgreSQL 16（pgx/v5 + sqlc + goose）· 作业队列 River · 会话 scs + 自研 PG Store · 无 Redis。
> 权威设计见 [docs/架构重构/README.md](./docs/架构重构/README.md)（00 总纲 / 03 架构 / 06 清单 / 07 数据库 / 08 业务规格 / 附录 H 执行手册 / 附录 I 复杂度与测试规范）。
>
> 本文档第二~七章仍描述**旧 v1 的业务知识与历史机制**（爬虫口径、力扣例外、插件同步、导出等），可作为业务知识来源，
> 但**其中的路径、技术栈、命令、部署方式均已过时**；全文重写排在 W7-07。

> **这是后端仓库对 AI 和协作者的唯一权威说明。** 动手改代码前先读完这篇；其他文档各管各的事，别在别处重复抄一份导致内容打架。

## 一、项目一句话介绍

校队算法训练数据平台（JUFE Algo / 枫零社）的 Go 后端。服务端定时抓取 CodeForces、AtCoder、NowCoder 与力扣中国站（`leetcode.cn`）的公开提交和比赛记录；洛谷/QOJ 的浏览器同步插件规划在**阶段 2**，阶段 1 只完成底座（用户名解析 UID、34 种语言映射、无服务端凭据时跳过定时重爬）。给网页提供刷题统计、排行、团队、公告和后台管理，数据全部存在自己的服务器上。

- 上游来源：[WUSTACM/WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker)（MIT）
- 配套前端：[Mrldr184/jufe-algo-frontend](https://github.com/Mrldr184/jufe-algo-frontend)
- 支持的 OJ：CodeForces、AtCoder、NowCoder、LuoGu、QOJ、LeetCode。**力扣仅支持中国站 `leetcode.cn`，不支持国际站 `leetcode.com`**；**洛谷/QOJ 的服务端抓取已硬禁用（D9），只能通过阶段 2 浏览器插件同步**，`conf/oj.env` 禁止配置这两个平台的账号。

## 二、核心技术栈

Go 1.26 · 标准库 `net/http` + `oapi-codegen` 生成的 strict-server · PostgreSQL 16 单库（pgx/v5 + sqlc + goose）
· River（PostgreSQL 作业队列，替代 Redis/asynq）· `scs` + 自研 PG 会话存储 · 单二进制（`cmd/server`，serve/migrate/seed 子命令）

> 精确版本矩阵见 [docs/架构重构/工具链版本.md](./docs/架构重构/工具链版本.md)；**不再使用 Kratos / GORM / Redis / asynq**。

## 三、代码目录怎么分的

```text
cmd/server/                  # 唯一组合根：main / serve / migrate / river / river_client / health / seed
migrations/                  # goose 单目录、全局递增编号（真相源；数据库 schema 由此而来）
db/schema/                   # 由迁移后的空库 pg_dump 生成，供 sqlc 消费（分域 schema 门禁的输入）
api/openapi/                 # OpenAPI 3.1 契约：root / public / private + components/
api/gen/go/{public,private}/ # oapi-codegen 生成的 strict-server（禁止手改）
internal/platform/           # 共享内核：config db tx session authz httpapi httpkit problem ids clock log metrics ratelimit storage
internal/ojkit/              # 纯函数：平台枚举 / 题目 key 归一 / 链接解析（多域共用）
internal/<domain>/           # 业务域（当前已落地 IAM；其余按清单推进）
  app/ module.go            # 跨域可见的窄接口 + 组合入口
  internal/{domain,repo,http,worker}  # 纯规则 / sqlc 仓储 / 薄 handler / 作业
internal/adm/                # 审计与系统配置（横切）
test/                        # 独立测试层：contract contractkit router security unit integration arch hygiene server seed cli
scripts/                     # 生成链与门禁：gen / verify-gen / tools-check / check-arch / check-error-codes / strip-extensible-enums
deploy/                      # Nginx 模板 + problem 错误页、systemd、部署脚本、环境变量清单
docs/                        # 设计文档受控副本（00~08 + ADR + 附录），先看 docs/README.md
```

**分层与边界铁律**：
- 业务域内部：`internal/<domain>/internal/domain`（纯规则，无 pgx/http）→ `repo`（sqlc 生成 + 适配）→ `http`（薄 handler，不写 SQL）→ `worker`（可选作业）；跨域只允许 import 对方的 `app` 包。
- **跨域读写边界由机器保证**：分域 sqlc 配置让「非本域 schema 的查询」在代码生成期就失败；架构测试再校验依赖方向、事务参数、复杂度与单一组合根。
- 时间统一走 `platform/clock`，ID 统一走 `platform/ids`；事务用 `platform/db.WithTx`（可重入），提交后副作用用 `AfterCommit`（仅最外层、禁止 goroutine 继承）。

## 四、平时常用的命令

```bash
# 构建与本地门禁（与 CI 同一套脚本）
make build            # 编译到 ./bin/jufe-algo
make test             # go test ./...（不需要数据库）
make vet              # go vet ./...
make gen              # 重新生成：OpenAPI bundle → sqlc → oapi-codegen（+ 前端类型）
make verify           # 生成物确定性 + 已提交性校验

# 运行：三个子命令
go run ./cmd/server migrate -migrations migrations   # 执行迁移（goose + River），须在仓库根执行
go run ./cmd/server seed                             # 幂等创建初始管理员（密码从 env 读一次）
go run ./cmd/server serve                            # 起服务（启动不迁移，只校验状态）

# 集成测试：显式提供测试库 DSN 才会执行，否则跳过（PR 档不依赖数据库）
JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:5432/algo_test?sslmode=disable" \
  go test -p 1 -tags=integration ./...
```

集成测试（`-tags=integration`）使用**共享一次性 PostgreSQL 容器**（`jufe-pg-v1-rehearsal`，`127.0.0.1:15433`）：
`openIntegrationDB` 会先 DROP/CREATE public schema 再跑 v1 基线迁移，所以整套 integration **必须串行执行**：

```bash
JUFE_TEST_POSTGRES_DSN="postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable" \
  go test -p 1 -tags=integration ./...
```

DSN 的 host:port 必须是 `127.0.0.1:15433` 或 `localhost:15433`，否则测试入口直接失败（硬护栏，防止把真库/生产 DSN 传进来后被清库）；测试内不要重复 DROP schema。

提 PR 后 GitHub CI（`.github/workflows/ci.yml`）会自动跑：gitleaks 密钥扫描 → shellcheck → 文档检查（`.github/scripts/check-docs.sh`）→ `make test` → `make vet` → `govulncheck` → 编译 `cmd/server`。

## 五、爬虫是怎么工作的

```text
点刷新 / 绑定新号 / 定时任务
  → 写入 spider_refresh_jobs 单一任务状态机（kind=cron|manual|bind|plugin|rebuild；
     platform='' 表示全平台；活跃唯一 (user_id, platform, kind) WHERE queued/running）
  → 扔进 Redis 的 asynq「spider」队列
  → 后端 worker 取出任务（以 job 行 kind/platform 为准，不信 payload）去对应 OJ 抓数据
  → 清洗去重 + 统一判题结果（verdict 归一化为 AC/WA 等）
  → 同一个数据库事务里更新 submit_logs、user_solved_problems；力扣这类外部平台再写 user_platform_stats
    与 user_platform_daily_stats 两张汇总表（零假行，不往流水表塞合成记录）
  → 同事务写 spider_sync_statuses（running→success/failed、last_*、consecutive_failure）
  → 精准清掉这个学生的统计缓存（不做全库 SCAN）
```

- **重复跑也不能坏数据**：asynq 保证“至少执行一次”，所以写库一律走幂等 `ON CONFLICT`，更新任务状态必须带 `WHERE status IN ('queued','running')`。
- **绑定与同步已解耦（v1）**：`platforms` 只存绑定（user/platform/username/binding_version/bound_at），同步进度、断点、待补全量标记都在 `spider_sync_statuses`（PK user_id+platform，mode=server|plugin，status=idle|queued|running|success|failed，head_submit_id、pending_full_sync、last_fetched_count、consecutive_failure）。
- **换绑期间正好在抓怎么办**：换绑把该平台 `spider_sync_statuses.pending_full_sync` 置 `TRUE`（同名保存保留进度；换号清 head_submit_id 并重置 last_*），在跑任务按 `platforms.binding_version` 守卫，收尾后自动补投 **1 个 kind=bind/platform='' 的合并任务**（每用户最多 1 个活跃 bind；60s 防自激，更早的留给 cron 兜底）。**只有服务端可抓取的平台才会挂这个标记**：`spider.IsServerSyncEnabled(platform)` 是唯一判断入口，洛谷/QOJ 恒为 false，所以不会每小时误触发全平台全量重爬；解绑/换绑时 5 张业务表（submit_logs、user_solved_problems、user_platform_stats、user_platform_daily_stats、contest_participations）在同一事务里清理。
- **任务状态机与过期清理**：queued→running→success/failed/expired；所有中间态写回都带 `WHERE status IN ('queued','running')`；cron 每 10 分钟把超过 2 小时未推进的 queued/running 置 `expired`（error_code=expired）释放活跃唯一键，expired 对外映射为 failed。单平台任务建单时把该平台同步状态写 queued，入队失败回滚 idle。
- **以后要加新 OJ 平台怎么写**：在 `app/core_data/internal/spider/platform/` 实现 `SubmitLogFetcher` 和 `Provider`，在 `init()` 里调 `spider.Register()`，并在 `app/core_data/internal/spider/registry.go` 加上标准平台名与 `CanonicalPlatform` 映射；HTTP 客户端必须设 30 秒超时，记得补上 `NormalizeVerdict` 单元测试。
- **只提供生涯汇总、没有全历史流水的平台（参考力扣）**：额外实现 `PlatformAggregateFetcher.FetchPlatformAggregate`，返回 `PlatformAggregate`（生涯总数 + 本次抓回的真实明细及 `IncludesRecentLogs`/`RecentLogsSource`）；`biz/service/spider.go` 会优先直接使用聚合结果、不再二次抓流水。若平台没有服务端公共账号，再实现 `CredentialsChecker` 让 `IsServerSyncEnabled` 返回 false，收口跳过定时重爬与手动刷新。
- **零假行红线**：拿不到全历史流水的平台，汇总数字只能写 `user_platform_stats` / `user_platform_daily_stats`，`submit_logs` 只允许写真实抓到的提交明细，**绝不允许为凑数生成合成行或占位假题**。
- **v1 daily 口径**：`user_platform_daily_stats` 只服务无提交流水平台（当前仅力扣）的每日提交数；有完整流水的平台热力图/时段统计直接聚合 `submit_logs`。力扣公开接口没有当日 AC 明细，`ac_submits/ac_count` 两列预留并恒写 0（不新增回填链路）。
- **v1 submit_logs 列名**：DB 是 `contest_id/problem_name/language/raw_status/created_at`；对外 JSON/proto 仍是 `contest/problem/lang`，映射只在 service 层（`submitLogToPB` / `statisticDetailRecord`）。
- **统计口径**：过题数按 `user_id + platform + problem_key` 去重（题名为空时拿 `submit_id` 兜底），时区统一 `Asia/Shanghai`；和各 OJ 官网主页数字不保证一模一样。
  - **力扣是例外**：生涯总 AC 以 `user_platform_stats.total_ac` 为准（与已抓明细取 `GREATEST` 防双计），生涯总提交/AC 提交取 `total_submits`/`ac_submits`；深夜/时段分布/当日欧皇/独享 AC 分钟等时序成就只统计有完整流水的平台，显式排除力扣。
  - **力扣数据源边界**：每次公开最近 30 条全状态提交（含 WA/TLE/RE/CE，接口降级时只有最近 15 条 AC，`user_platform_stats.recent_logs_source` 记录实际来源）；日历年增量窗口 90 天、全量按接口返回抓（老号约 365~700 个活跃日）。
  - **力扣周赛口径**：公开接口只有官方排名/积分、不公开单场过题数，所以 `contest_participations.AcCount` 一律存 0（保留官方 Rank 与 TotalCount），前端「通过」列显示 `-`，绝不用积分冒充过题数。

### 阶段 2 浏览器插件授权与同步（B2 授权 + B3 同步已实现）

- 5 个手写接口：`POST /v1/user/plugin/luogu/authorize-code`、`POST /v1/user/plugin/luogu/token`、`GET /v1/user/plugin/luogu/authorizations`、`GET /v1/user/admin/plugins/authorizations`、`POST /v1/user/plugin/luogu/revoke`；数据表 `plugin_authorizations`（迁移 0005），只存 `sha256:`+hex 的 device_token，明文只发放一次。
- 授权码：Redis `luogu:plugin:authorize-code:` + sha256(code)，2 分钟 TTL，Lua 原子 GET+DEL 一次性消费；PKCE 固定 S256（challenge 43 字符 base64url、verifier 43~128）。
- device_token 有效期 90 天；撤销 = DB `revoked_at` + Redis `luogu:plugin:authorization:revoked:<id>`（TTL = max(剩余有效期, 30 分钟)）；`contracts.UserBridge.ValidatePluginToken` 在同步热路径 fail-closed 校验并更新 `last_used_at`。
- 风险协议版本 `PluginRiskVersion`（`app/user/internal/service/plugin_authorization.go`，当前 `2026-12-04-v1`）必须与前端授权页 `risk_version`、油猴脚本 `RISK_VERSION` **三处一致**；scope 固定 `oj.sync`。
- 三重鉴权（v5 §6.10）：`token`、claim-code 兜底与 3 个同步 operation（ClientSyncStart/Status/Page）进登录白名单（无 Cookie；二期 B1 后白名单为 9 项，新增学生认领注册）；`cmd/server/app.go` 对 3 条插件 POST 做 CSRF 精确豁免（必须写后端真实 `/v1/...` 路径）；被豁免接口只认 Header Token / Session，不回落 Cookie 身份。
- 同步 3 接口（B3，`app/core_data/internal/service/client_sync.go`）：`POST /v1/core/spider/luogu-sync/start`（Header `X-Jufe-Plugin-Token`）、`GET .../status`、`POST .../page`（Header `X-Jufe-Sync-Session`）。Redis Lua 状态机：issuance 重放（同 authorization+request_id 返回同一会话）、active 忙判定（2 分钟无进展视为 abandoned 可被替换）、5 分钟 cooldown、30 分钟会话（status 续期）、restart≤3、分页回执 `client_sync_page_receipts` 幂等 + digest、断点 `checkpoint`/远端 `remote_end` 完成判定。
- 页大小硬校验：洛谷 per_page≤20 且 records≤20、remote_count≤10,000,000、页内条数必须与远端总数一致；QOJ per_page≤100 且 has_next 时满页。单会话≤500 页 / ≤20000 条，超出终止并保留断点。
- 落库红线：只写 `submit_logs` + `user_solved_problems`（复用 `persistFetchedSubmitLogs` 事务骨架），绝不写 goalgo 的 daily_user_stats 等 4 张表，也不写 `user_platform_stats` / `user_platform_daily_stats`；v1 起断点/成功状态写 `spider_sync_statuses.head_submit_id/status=success/last_success_at/last_fetched_count`（绑定表不再存断点）。每次 start 写 `client_sync_audits`（保留 7 天），终态写 operation_logs 摘要（禁止 token/Cookie/HTML）。
- 换绑/解绑/删号：同一事务清插件授权 + 审计 + 分页回执 + 5 张业务表，事务提交后 best-effort 清 Redis 活跃会话（`SpiderService.BindClientSyncPurger`）。

### C3 平台赛历 contest_calendar（已实现）

- 表已在 v1 基线（`contest_calendar`，UNIQUE(platform,platform_contest_id)）；与「我参加的」`contests`/`contest_participations`
  **分表分接口**，解绑/换绑/清库不影响赛历；`end_at` 由写入方按 start+duration 显式计算（不用生成列）。
- 抓取器 `app/core_data/internal/spider/calendar/`：`Fetcher{Platform/Interval/Fetch}` + `Register/Fetchers`（各平台 init 注册）；
  共享 httpclient 30s 超时 + 浏览器 UA，**每平台每轮只 1 个请求、不并发、失败不原地重试**。
  - CodeForces 官方 `contest.list`（source=api）：BEFORE/CODING 全留 + FINISHED 且 start>=now-180d（按 startTimeSeconds 过滤）；
    kind=other、rule_type=type（CF/ICPC/IOI）；
  - AtCoder `/contests/` HTML（goquery，source=html）：Ongoing(action)+Upcoming+Recent(90d)，跳过 Permanent/Daily；
    同场在 action/upcoming 重复按 platform_contest_id 去重；duration 按 HH:MM 转秒（支持 240:00）；rule_type=contest id 前缀；
  - 力扣 CN GraphQL `contestUpcomingContests`（source=graphql）：无官方 id → `lc-`+sha256(titleCn|startTime)[:16] 稳定键；
    rule_type=Weekly/Biweekly；url 由 titleCn 推导，推不出回退 `https://leetcode.cn/contest/`。
- cron（`task/contest_calendar.go`，`task.NewCronTask` 注入）：CF+AtCoder 每小时第 20 分、力扣每 6 小时第 25 分；
  启动后 30s 首轮（可被停机 stopCh 取消）；**单轮 45s、单平台 20s**；单平台失败只记日志并保留旧数据；
  **只 upsert 不删，过期赛程行保留**（15 §7 的 2 年清理属可选，不做）。
- 查询 `GET /v1/core/contest/calendar`（登录态、不进白名单，service 层 requireSession 兜底）：
  from/to 缺省 now-7d/now+30d、platform CSV、phase（upcoming/ongoing/finished/all 缺省 all）、limit 1~200 缺省 50、offset；
  phase 查询时算不落库；排序 upcoming=start_at ASC / ongoing=end_at ASC / finished=start_at DESC / all=start_at ASC，
  并列 platform,platform_contest_id；lastSyncedAt=筛选平台集合 MAX(last_seen_at)（无数据 0、不受 from/to 影响）。
- 测试：三平台 testdata fixture 解析单测（完全离线）、DAL 真实 PG 集成（upsert 幂等/first_seen_at 不变/过滤/phase/排序/分页/lastSyncedAt）、
  service 参数校验/401、cron 注册不重复/首轮可取消/失败隔离；不改 migrations 与 go.mod。

### 二期 B1 身份与组织（已实现；C1 起按 v1 基线：无学期 / 单学号）

- 角色扩展为 0 学生 / 1 助教 / 2 管理员 / 3 教师：`app/common/permission` 与 `app/common/utils/auth/session.go` 的能力方法；
  判断权限一律用能力方法（如 `IsTeacher` / `CanManageUsers` / `CanBindOJ`），禁止数字比较。
- 组织模型（v1 基线）：`classes`（type=admin/elective，**无 term/grade/head_teacher_id**；唯一口径
  `UNIQUE(type, LOWER(name)) WHERE status='active'`）与 `roster_batches` / `roster_entries`（名单批次行快照）；
  `users` 只存当前 `class_id` / `elective_class_id` 两个外键，学号只有单列 `student_id VARCHAR(10)`（可空），
  `student_id_7` 是 DB 生成列（只读派生；应用层只写单列，7 位输入先归一成 10 位）。
  **当前名单 = 该学生最近一条 committed 记录**（无学期/无历史/无 membership 表）；旧 `groups` / `group_invites` / `users.group_id` 已下线。
- 注册：学生走公开接口 `POST /v1/user/auth/claim-register`（10 位学号找该学生最近一条 committed 名单条目、姓名精确匹配、per-IP 5r/m）；
  教师走原 `POST /v1/user/auth/register`（只认 `system_configs.register.invite_code.teacher`，创建 role3）。
  两者都在登录白名单里（白名单恰好 9 项），`cmd/server/app_test.go` 有断言。
- 初始管理员：启动时 `BOOTSTRAP_ADMIN_USERNAME` / `BOOTSTRAP_ADMIN_PASSWORD` 幂等创建 role2，日志不打印密码；**env 里填网页上要输入的明文密码，服务端先 SHA-256 再 bcrypt**（与前端登录链路口径一致，2026-12-05 热修）。
- 名单导入：后台 5 接口 `/v1/user/admin/roster/{preview,commit,batches,template,batch}` + CLI `cmd/roster-import`；
  xlsx/csv（BOM/GBK 兼容）、≤5MB、≤2000 行、重复学号或异常行整批拒绝（错误带文件+行号）。
  preview **逐人对比「该学生自己最近一条 committed 记录」**，新增/变更行与计数写入 `roster_batches.diff_json`（source_row 保留原始单元格）；
  commit 单事务 CAS previewed→committed、按班级名建缺失班级、更新 users 班级外键、**重算 diff 覆盖 diff_json** 并写 committed_at；
  **不自动推断移除**：文件可以只有 1 行，没出现的学生保持原状（离校/退学由后台手动改 `users.status`）。
  `GET /v1/user/admin/roster/batch?batchId=` 回读批次详情（无 diff_json 返回 `diff:null` 并提示重新上传）。
- 教师没有 OJ：`SetSpider`、插件 `AuthorizeCode`、首次同步自动建绑定三处都判 role3 拒绝，`contracts.ValidatePluginToken` 兜底。

### 二期 B2 团队（已实现）

- 模型（迁移 0008）：`teams` / `team_members`（联合主键 + `user_id` 唯一 = 一人一队）/ `team_applications`
  （pending 部分唯一、`viewed_by_applicant` 红点、reviewer/reviewed_at）；队名 `LOWER(name)` 仅 active 唯一，
  `idx_teams_leader` 只覆盖 active；解散只改状态，成员行同事务删除（不做软删），被解散/被移出者立即可入新队。
- 申请制：无邀请、无黑名单；含队长共 10 人，申请中不占名额；审批在事务内对 `teams` 行 `SELECT FOR UPDATE`
  后再数人数（并发双审批不会超员），审批通过时取消该用户其余 pending 申请。
- 接口：`GET /v1/user/team/{list,detail,my,applications,badge}`、
  `POST /v1/user/team/{create,apply,apply/review,member/remove,leave,owner/transfer,disband,update,applications/viewed}`；
  解散二次确认 `confirmName`；组长必须先转让才能退出；教师（role3）只读。
- 红点：组长=该队待审批申请数；其他人=我的申请已处理未读数；`applications/viewed` 清未读。
- 统计：团队详情/我的团队返回 `stats.{weekAc,avgAc,activeMembers,totalAc,members}`，成员行带 `totalAc/weekAc`；
  跨模块走 `contracts.CoreBridge.GetUserACStats`（SQL 在 core_data，口径与排行榜一致；未改 ranking，团队榜仍由 B5 重写）。
- 后台治理（B6 包装）：`GET /v1/user/admin/team/list`、`POST /v1/user/admin/team/{disband,member/remove}`
  （仅管理员；踢人不能踢组长，组长问题走强制解散）。

### 二期 B3 任务（已实现）

- 模型（migrations/0001_v1_baseline.sql）：`tasks`（active/archived，只能归档不物理删除）、`task_items`（problem/count/manual
  三类，DB CHECK 锁死字段形态；problem 只允许 CodeForces/AtCoder/NowCoder/LuoGu/QOJ，力扣只能做 count/manual）、
  `task_targets`（class/team/user 混选，唯一约束）、`task_item_checks`（**只存人工确认/覆盖**，PK(item_id,user_id)）、
  `task_snapshots`（归档快照 JSONB）。自动判定结果实时算、不落库（R20-A）。
- 判定口径（定死）：problem 查 `user_solved_problems` 是否存在 (user,platform,problem_key)（布置前 AC 也算）；
  count 查 `submit_logs` verdict='AC' 且 time∈[start_at,due_at) 的 `COUNT(DISTINCT (platform,problem_key))`；
  manual 只看 checks；**人工确认优先**，撤销确认后回自动判定。
- 接口（手写 handler，全部登录态）：`GET /v1/core/task/{list,detail,stats,export,badge,archive/detail}`、
  `POST /v1/core/task/{create,update,archive,manual-check}`、`GET /v1/core/admin/task/list`（管理员）。
  修改 = 旧任务归档 + 新建；归档写快照且不进列表/红点；CSV 为 UTF-8 BOM 流式；任务页返回 `dataSyncedAt`。
- 缓存 60s：个人进度 key 必须含 userId（`task:progress:v1:<taskId>:<userId>`），聚合统计 key 用
  taskId+target（`task:stats:v1:<taskId>:<targetType>:<targetId>`）；手动确认/归档后精确删除对应 key（不做 SCAN）。
- 权限：学生仅个人任务；组长（学生）仅本队；助教仅自己选班班（且不能建团队对象、不能确认别班学生）；
  管理员/教师全部对象；手动项只能教师/助教/管理员创建；手动确认教师/助教(限本班)/管理员；统计/导出三种管理角色。
- 跨模块：`contracts.OrgBridge`（GetUserOrg/GetUserOrgs/ListClassMembers/ListTeamMembers/GetClassBrief/GetTeamBrief）
  由 user 模块实现，core_data 不 JOIN users/classes/teams；任务对象成员按当前班级/团队**实时解析**。
- 并发安全（P0 复核修复）：归档/修改/人工确认入口都在事务内先对 `tasks` 行 `SELECT ... FOR UPDATE`，
  锁内重读 items/targets、构建快照并写 checks；归档前提交的确认一定进快照，归档后到达的确认 409。

### 二期 B4 文化板块（已实现）

- 模型（迁移 0010）：`culture_articles`（5 栏目 news/note/gallery/honor/club、状态
  draft|pending|published|rejected|archived、pinned、author/published_at/reviewer/reject_reason、
  view/like/favorite 冗余计数、tags TEXT[]）、`culture_likes` / `culture_favorites`
  （PK(article_id,user_id)，toggle 幂等，删除文章级联）、`culture_honors`（比赛/奖项/成员 BIGINT[]/
  获奖时间/证书图/关联文章/链接）、`culture_assets`（stored_name 唯一、mime 白名单、≤2MB）。
- 审核状态机：学生投稿 pending；教师/助教/管理员直接 published；审核仅教师/助教/管理员
  （2026-12-05 补录），仅 pending 可审，驳回必填理由；学生编辑已发布/被驳回文章会重新进入 pending 复核
  （防先审后改）并清掉置顶。
- 权限：作者可改删自己的；教师/管理员可改删所有；助教不能置顶、不能改删别人的、不能管荣誉墙；
  置顶仅教师/管理员且最多 3 篇（service 用 PG advisory lock + 计数校验，DB 不强制）。
- 接口（全部登录态，手写 handler，不进登录白名单）：
  `GET /v1/core/culture/{list,article,favorites,my-articles,review/list,badge,honors}`、
  `POST /v1/core/culture/article/{create,update,delete,review,like,favorite}`、
  `POST /v1/core/culture/honors/{create,update,delete}`、
  `POST /v1/core/culture/asset/upload`（multipart 字段 file）、
  `GET /v1/core/culture/asset?id=`（出图，query 传参避免与 upload 路由冲突；session 鉴权 +
  `Cache-Control: private, max-age=86400`）。
- 互动：点赞/收藏 toggle 幂等，计数在事务内 ±1（锁文章行 + INSERT ON CONFLICT / DELETE 按影响行数）；
  只有已发布文章可互动；阅读数 +1 best-effort。
- 图片：`UPLOAD_DIR`（默认 ./data/uploads）下 `yyyy/mm/<UUID v4>.<ext>`；后端上限 2MB；
  服务端二次 mime 嗅探（jpeg/png/webp），扩展名由服务端决定、不落用户文件名；出图前校验 stored_name 防穿越。
- Markdown 只存源不渲染；`category='honor'` 只作为荣誉长文载体，普通文章列表不返回；
  荣誉墙成员展示名经 `contracts.UserBridge.GetUsersByIDs` 批量补全（core_data 不 JOIN users）。

### 二期 B5 统计与排行榜（已实现）

- 迁移 `0011_ranking_indexes.sql`：`idx_submit_logs_user_time_ac`（submit_logs 的 AC 部分索引，
  服务本周 AC 与近 365 天每日 AC 的 Index Only Scan）、`idx_users_ranking_eligible`
  （users 的榜单参与者部分覆盖索引：未删除 + role_id<>3 + is_test=false + status='active'）；
  Up/Down 成对、幂等、StatementBegin/End + post-check DO；migrations_test 增加 0011 清单断言。
- `app/core_data/internal/service/ranking.go` 重写（spec §10 / R4/R5/R19）：
  - 删除旧 `username='admin'` 硬排除（R19 要求管理员参与）；统一过滤 **教师（role3）、测试号（is_test）、
    非 active 账号、已删除用户**；零贡献成员/班级/团队照常上榜；
  - `mode=user|class|team`；user 模式支持 `classId`（班级内用户榜）/ `teamId`（团队内用户榜），
    二者不能同时指定；mode=class/team 时对应 id 作为单对象过滤；
  - `mode=team` 改读 `teams`/`team_members`（B2 模型；旧 groups 已下线，不再静默全空）；
  - 行字段：user 行保留 userId/username/name/avatar/period/lastSubmitTime；class 行 classId/className/
    classType/members/totalAc/avgAc/weekAc（**v1 无学期，不再返回 term**）；team 行 teamId/teamName + 同组聚合字段；
  - 排序（C2）：`sort=life|week`（缺省 life，白名单校验，非法 400）。life：user 榜生涯 AC 降序，
    class/team 榜人均 AC 降序；week：user 榜 `period.ac.thisWeek` 降序（并列生涯 AC、userId），
    class/team 榜本周人均 AC 降序（并列本周合计、ID）。排序在后端全量榜单上完成，服务端分页仍全局正确；
  - 缓存 key 收敛为 `statistic:ranking:v3:<mode>:<sort>:<scope>`（含 sort，不含 page/pageSize），全量行缓存 TTL 60s、
    请求侧内存分页（pageSize≤50），避免按页重复聚合；管理端清缓存前缀已登记 v1/v2/v3。
- 新增手写接口（全部登录态，不进白名单；学生可看所有班级，不返回学号/邮箱）：
  `GET /v1/core/statistic/class-detail?classId=`（汇总条 + 成员表/班内榜 + 近 365 天每日 AC 合计与
  活跃人数序列，60s 缓存；不存在 404，已归档班级仍可查历史）、
  `GET /v1/core/statistic/class-teams?classId=`（队长当前属于该班的 active 团队 + 团队统计，60s 缓存）。
- 聚合口径（与首页/团队统计一致）：生涯 AC = 非力扣 `user_solved_problems` 行数 +
  力扣 `GREATEST(user_platform_stats.total_ac, 明细行数)`；本周 AC = `submit_logs` 中 verdict='AC' 的
  `(platform, problem_key)` 去重数；时区统一 Asia/Shanghai。班级/团队合计在 Go 侧按成员求和，
  同一成员集合只查一次 SQL，不逐班/逐用户 N+1。
- 跨模块：`contracts.OrgBridge` 新增 `ListRankingSnapshot`（班级 + active 团队 + 参与榜单用户）与
  `ListTeamsByLeaderClass`（class-teams 用），`OrgUser` 增加 `IsTest`；B5 新查询全部走 contracts，
  不 JOIN users/classes/teams。成员 user_id 集合先下推到每个 CTE 的 `WHERE user_id IN (...)`。
- 全组状态班级筛选不再新增页面接口：教师/助教/管理员直接调 ranking `mode=user&classId=` +
  period/lastSubmitTime（与 v11 全组页字段一致）。
- 单测：模式/范围/分页/缓存 key、SQL 占位符与下推过滤、教师/测试号/离校过滤、班级/团队/用户榜口径、
  班内榜 rank、内存分页、空班/404、class-detail 零填充 365 天、class-teams 队长班匹配；
  集成测试（-tags=integration）用真实 PG 覆盖教师/测试号排除、合计/人均/本周、每日 AC/活跃序列与团队榜。

### 二期 B6 后台管理（已实现）

- 班级（v1：无学期 / 无年级 / 无班主任）：
  - `GET /v1/user/classes`：登录态 **staff（教师/助教/管理员）** 可读，供任务 targets 下拉与后台班级页；
    只按 `type` 过滤（**不再有 term 参数/当前学期**），只返回 `status=active`；
    `members` = 当前引用该班的未删除用户数（含离校/毕业，用于「有学生禁删」保护）。
    学生调用 403（R4 的班级统计走 ranking/class-detail，不走本接口）。
  - 管理员写接口：`POST /v1/user/admin/classes/{create,update,delete,merge}`
    —— create 支持字段建班；同类型同名（大小写不敏感）已归档班级会被**恢复为 active**（避免唯一约束把重建路径堵死）；
    update 改名/学院/专业（class_id 不变、用户自动跟随；**类型不可改，v1 无学期/年级/班主任字段**）；
    delete 只能软删（status=archived），**有成员引用时 409**，需先转班或合并；
    merge 把源班成员外键迁到目标班后归档源班，仅同类型、目标必须 active，重复合并 409。
  - **已删除** `POST /v1/user/admin/org/term` 与 `system_configs(org.current_term)`（v1 无学期维度）。
  - 权限走 `auth.Session` 能力方法（列表 `IsStaff`、写 `CanManageUsers`），班级操作写 `operation_logs`
    （`admin.class.create/update/delete/merge/restore`，detail 列 v1 起为 JSONB，写入统一 json.Marshal）。
- 团队：`GET /v1/user/team/of-user?userId=`（登录态）返回用户当前团队只读映射
  （仅 `teamId/teamName`，未加入 `team=null`，用户不存在 404）；**不返回成员/学号/邮箱**，供他人主页展示。
- 教师账号：B1 的 `GET /v1/user/admin/user/list` 已支持 `roleId`（如 3=教师）/`classId`/`status`/`keyword`
  过滤且响应不含密码；禁用走 `update-org(status=disabled)`（token_version+1 强制重登）、
  重置密码走 `admin/user/reset-password`（一次性临时密码，仅本次返回）；B6 补齐回归测试。
- 后台待办：不新增跨模块聚合接口；前端用「`GET /v1/core/culture/badge` 待审数 + 失败导入批次数」组合：
  `GET /v1/user/admin/roster/batches?kind=admin&status=failed&pageSize=1` 支持 `kind=admin|elective` 与 `status=previewed|committed|failed` 过滤（同时传取交集，total 为过滤后总数）。
- 清库脚本 `deploy/scripts/wipe-user-data.sh`（spec §13.2 / §15.2 / R24、R25）：
  - `bash deploy/scripts/wipe-user-data.sh --dry-run` 只打印将清空的表/行数与 Redis 键数；
    真正执行需**手工输入 CONFIRM**，并提示先跑 `backup-db.sh`（不代跑备份）。
  - 表清单覆盖用户体系 + 二期新表（classes/roster_*/teams/team_*/tasks/task_*/culture_*），
    按 `pg_tables` 实际存在性裁剪，**兼容旧库结构（goose=6，尚无二期表）**；单条 `TRUNCATE` 不
    `RESTART IDENTITY`（用户 ID 序列保留，公告作者不撞号）；保留 `bulletins/contests/system_configs/goose_db_version`。
  - Redis 只对会话/统计缓存前缀（`scs:session:*`、`statistic:*`、`core:submit_log:user:*`、
    `core:contest_log:user:*`、`user:*:lastSubmitTime`）做有限 SCAN + DEL，**禁止 FLUSHDB**（asynq 队列不动）。
  - DB/Redis 连接方式与 `lib.sh/deploy/.env/backup-db.sh/status.sh` 一致：优先 `docker exec`
    现有 `wust-algo-postgres`/`wust-algo-redis` 容器，否则回退宿主机 psql/redis-cli；密码走 0600 临时 .pgpass
    或 `redis-cli --no-auth-warning`，不写日志；脚本过 shellcheck。
  - `UPLOAD_DIR` 文化图片文件不在脚本范围（DB 清空后为孤儿文件，按需人工清理）。
- 单测：班级类型/名称校验、身份字段长度校验（username/name/email 超长 400）、成员外键列、
  staff 读/管理员写权限矩阵、roster 状态归一化、名单解析（单学号归一/source_row/文件+行号错误）、
  team/of-user 隐私字段；真实 PG 集成测试覆盖班级 CRUD/改名跟随/有学生禁删/合并迁移/归档恢复（无 term）、
  名单 preview 逐人对比（新增/变更/未变）与不自动移除、diff_json 落库/commit 重算/批次详情回读（含 diff:null）、
  认领按最近 committed、system_configs 以 key 为主键读写、operation_logs detail JSONB、
  of-user 隐私与 404、教师账号 role 过滤/禁用/重置密码、roster failed 过滤；
  `wipe-user-data.sh` 通过 `bash -n` + shellcheck，并在真实 PG/Redis 容器上验证 dry-run、CONFIRM 执行、
  保留表与 asynq 键不受影响、旧结构（缺二期表）可运行。

### 二期 B7 小补丁：排行榜组织字段 + 班级任务汇总（已实现）

- 排行榜 user 行补齐展示用组织字段（R17：排行榜/班级页显示姓名+班级+团队，**不显示学号**）：
  `classId/className`（当前行政班）、`electiveClassId/electiveClassName`（当前选班班）、
  `teamId/teamName`（当前团队）。数据来自 `contracts.OrgBridge.ListRankingSnapshot` 一次性构建的
  class/team 名称映射，**不逐行反查**；管理员/助教/学生行同样填充，无班级/无团队时字段省略。
  class/team 榜行的原有字段语义不变（同名 JSON 字段按 mode 解释，openapi 已注明）。
- 新增 `GET /v1/core/task/target-summary?targetType=class|team&targetId=&status=active`
  （spec §10.4 班级详情「任务完成情况」缺口的后端补齐）：
  - 登录态可读（学生也能看本班/本队任务汇总，R17 班级页可见；不再要求教师/助教/管理员）；
  - 返回布置到该对象的任务：`taskId/title/dueAt/itemCount/totalMembers/doneMembers/completionRate`，
    **只返回计数、不返回成员明细**；`status` 缺省 active，支持 active/archived/all；
  - 目标成员按当前实时解析（仅 status=active，B3 口径）；完成判定复用 B3 判定引擎 `judgeUsers`
    按任务批量计算（problem/count/manual + 人工覆盖优先），不逐用户 N+1；
  - 60s 缓存：key `task:target-summary:v1:<targetType>:<targetId>:<active|archived|all>`；
    任务创建/修改/归档/人工确认后精确删除相关对象的缓存 key（不做 SCAN）；
  - 对象不存在返回 404（已归档班级/已解散团队仍视为存在，成员按实时解析可能为 0）。
- 单测：ranking 行组织字段映射（含无班级/无团队/教师过滤/无学号隐私断言）、target-summary 参数归一化/
  缓存 key/失效清单/登录与参数校验；集成测试（-tags=integration）覆盖班级/团队汇总口径、完成人数与
  完成率、人工确认后计数更新、status 过滤、登录 401/参数 400/对象 404、ranking 行班级/团队名称。

### 历史做题记录导出（PR1 同步单人 + PR2 异步 ZIP，已实现）

- 数据源只有 `submit_logs`（真实流水，不补假行）；6 列固定：提交时间（Asia/Shanghai，升序）/平台/题号/题名/题目链接/状态；
  题目链接由 `app/core_data/internal/problem/url.go` 按 6 平台规则现拼（拼不出留空；力扣 slug 故意拼接），
  CSV/TXT 都写 UTF-8 BOM + CRLF，文件名 `学号-姓名.csv`（清洗 + RFC 5987 + ASCII 兜底）。
- 接口（全部登录态、不进白名单；手写 handler 在 `internal/server/export_http.go`）：
  `GET /v1/core/export/records`（同步单人 self/user）；`POST /v1/core/export/job`（班级/队伍异步 ZIP，202+jobId）；
  `GET /v1/core/export/job?id=` / `GET /v1/core/export/job/file?id=` / `GET /v1/core/export/jobs?limit=`
  （任务状态/下载/我的导出，仅发起人；非本人/不存在/过期统一 404「导出文件不存在或已过期」）。
- 异步**零迁移**：Redis `export:job:v1:<jobId>`（hash，24h TTL）+ `export:user:v1:<uid>`（zset 最近 50 条）+
  `export:user:v1:<uid>:active`（SETNX 10min 并发闸门）；ZIP 文件落 `EXPORT_DIR`（默认 `./data/exports`，
  0600、`.tmp` → fsync → rename），cron 每 10 分钟清理 mtime>24h 的 `*.zip/*.tmp`；jobId=32 位小写 hex。
- 独立 `asynq.Server`（queue=export、并发 1、MaxRetry=1、Timeout=10min、不支持取消）；消费者启动失败不 fatal，
  异步接口降级 503（`EXPORT_ENABLED=false` 同效）；worker 重查成员/行数（创建时 + worker 双预检），
  超限 `failed(too_large)`，幂等（success+文件存在直接返回）。
- 权限与限流：学生只能导自己；助教/管理员/教师可导任意学生/班级/队伍（`CanExportOwnData/CanOperateUser/CanExportClassData`），
  教师无 OJ 不能导自己；同步 6 次/分钟 + 全局并发 2、异步每用户 1 个进行中 + 10 次/小时；每次导出写
  `operation_logs`（`export.records` / `export.job`，detail 含 rows/students/bytes/durationMs，不记文件内容）。

## 六、配置和密钥都在哪

| 东西 | 在哪 | 注意事项 |
| --- | --- | --- |
| 服务配置 | 服务器 `deploy/.env` → 脚本渲染到 `/opt/wust-algo/conf/server/config.yaml`（`0600` 权限） | **不进 git**；生产只改服务器上的 `.env` |
| 单库名称 | `POSTGRES_DB`（默认 `algo`） | 发布时由 `./jufe-algo -migrate` 一次性迁移（`deploy/scripts/rebuild-db-v1.sh` 负责旧库改名重建）；启动只校验版本，不再自动升级 |
| 登录 Cookie | `SESSION_COOKIE_SECURE` | 线上 HTTPS 必须 `true`（Cookie 名 `jufe_sid`，HttpOnly + SameSite=Lax） |
| 教师邀请码 | `TEACHER_INVITE_CODE` + 库内 `system_configs.register.invite_code.teacher` | 只用于教师注册（role3）；学生改为学号+姓名认领，旧 `REGISTER_INVITE_CODE` 已作废；v1 起 `system_configs` 以 `key` 为主键（无 id），不再有 `org.current_term` |
| 初始管理员 | `BOOTSTRAP_ADMIN_USERNAME` / `BOOTSTRAP_ADMIN_PASSWORD` | 启动时幂等创建 role2；已有管理员则跳过；env 是网页明文密码，服务端 SHA-256 后 bcrypt；密码不写日志 |
| 图片上传目录 | `UPLOAD_DIR` | 二期 B4 文化板块图片上传目录（默认 `./data/uploads`，按 `yyyy/mm/<随机>.<ext>` 落盘；目录需对服务运行用户可写） |
| 导出落盘目录 | `EXPORT_DIR` | 历史做题记录异步 ZIP 目录（默认 `./data/exports`）；`render-configs.sh` 会 mkdir 0750 并 chown 运行用户，`preflight.sh` 校验可写 |
| 导出总开关 | `EXPORT_ENABLED` | 默认 `true`；`false` 时异步导出接口降级 503（同步单人导出不受影响） |
| 保留配置字段 | `server.jwt_secret`（`JWT_SECRET`） | `preflight.sh` 仍校验至少 32 位；目前登录走 Cookie 会话，该项仅作配置保留 |
| 洛谷 / QOJ 抓取账号 | **禁止配置**（D9） | 服务端抓取已下线：`conf/oj.env` 不得出现 `LUOGU_USERNAME/LUOGU_PASSWORD/QOJ_USERNAME/QOJ_PASSWORD`，`preflight.sh` 会拦截；这两个平台只走浏览器同步插件（v1 断点在 `spider_sync_statuses.head_submit_id`，绑定表不再存断点），其余四个（CodeForces/AtCoder/NowCoder/力扣）照常抓。洛谷用户名→UID 解析接口保留，开关 `LUOGU_RESOLVE_USER_ENABLED`（默认开） |
| 力扣抓取 | 公开免登接口（`leetcode.cn/graphql` + 提交日历） | 不需要账号密码；**仅中国站**，不支持 `leetcode.com`；受公开接口限流约束 |

### 发布时迁移与回滚（C0 / 15 决策 11）

- **迁移只在发布窗口执行一次**：`./jufe-algo -migrate -conf conf/server`（`deploy-release.sh` / `deploy-backend.sh` 自动调用；失败退出码非 0，发布中止）。服务正常启动只调用 `migrate.CheckV1Schema` 校验「goose_db_version 恰 2 行（0 哨兵 + version=1）+ v1 结构签名」，缺失/落后/结构与 v1 不符直接 fail-fast；**没有启动期自动迁移开关或环境变量后门**，本地开发也先跑 `-migrate`。
- **升级旧库（v1 前结构）**：`bash deploy/scripts/rebuild-db-v1.sh` 执行「停服 → `ALTER DATABASE algo RENAME TO algo_pre_v1` → `CREATE DATABASE algo` → `-migrate` → psql 复核」；已是 v1 时 no-op（不停服、不改库）。迁移失败自动把旧库名改回；非受管库/脏库/旧库名已存在时明确报错，绝不静默跳过。
- **回滚 = 库名切回旧库 + 回退上一 release**：`bash deploy/scripts/rebuild-db-v1.sh --rollback --state-file <状态文件>`（幂等；deploy-release 自动回滚会先切库再重启上一 release）。空库基线不备份、不导数据、生产不执行 Down；v1 新库保留为 `algo_v1_<时间戳>` 供排查。
- 相关：`rebuild-db-v1.sh --dry-run` 只看计划；`preflight.sh` 报告本次发布会走「no-op / 建空库迁移 / 旧库改名重建」哪条路径；状态文件 0600、不含密码。

## 七、协作和发版的 3 条死规矩

### 1. 千万别在服务器上直接改脚本或删目录
线上更新只允许拉代码后跑仓库脚本：

```bash
cd /opt/wust-algo/tracker
git pull
bash deploy/scripts/preflight.sh
bash deploy/scripts/deploy-release.sh
```

不许在服务器上用 `sed -i` / `cat >` 临时改脚本或配置，更**严禁 `rm -rf` 仓库目录**——`deploy/.env` 没进 git，删了会重新生成一套新随机密码，跟数据库原来的密码对不上，全站起不来。

### 2. 本地跑通了再 push，别把 CI 当调试器
每次推代码前，先在本地把检查跑一遍（CI 跑一次要 3~5 分钟）。**最省事的是一个命令**：

```bash
bash scripts/ci-local.sh            # 等价 CI PR 档：build/vet/test -race/verify-gen/arch/openapi/错误码/docs/shellcheck/nginx
bash scripts/ci-local.sh --with-integration   # 另跑 L3 集成测试（需先设 JUFE_TEST_POSTGRES_DSN）
# 等价 Makefile 入口：make ci-full（传参：make ci-full ARGS=--with-integration）
```

也可以按需逐项跑：

```bash
go build ./...
make test
make vet
govulncheck ./...
bash .github/scripts/check-docs.sh
bash deploy/scripts/preflight.sh   # 改了部署脚本或环境变量时
```

### 3. 走正规 PR 流程，合并完删干净分支
- 分支名按 `fix/xxx`、`feat/xxx`、`docs/xxx` 起。
- 推送 → 开 PR → 等 CI 全绿再 squash 合并。
- 合并完顺手确认远端只剩 `main`：

```bash
git ls-remote --heads origin   # 应该只看到 refs/heads/main
```

- 遇到 CI 或脚本本身有 bug，修好它再提 PR，不要删检查项或加 `|| true` 蒙混过关。

## 八、本仓库其他文档

| 文档 | 给谁看 | 写什么 |
| --- | --- | --- |
| `AGENTS.md`（本篇） | AI 和开发者 | 结构、命令、爬虫机制、协作红线 |
| `CLAUDE.md` | Claude Code | 短指针，指向本文 |
| `README.md` | 新人 / 开源访客 | 项目介绍、本地启动、环境变量、开源协议 |
| `deploy/QUICKSTART.md` | 运维 | 从零部署、HTTPS 巡检、备份恢复、排障 |
| `DEPLOYMENT.md` | 运维 | 部署一页速览 |
| `openapi.yaml` | 前后端开发 | 全部 HTTP 接口契约（旧 v1；新契约在 docs/架构重构 与 api/openapi） |
| `docs/` | 所有人 | 项目文档受控副本：架构重构 00~08、ADR-001~019、附录 F/G/H/I/J、工具链版本、调研/历史；先看 docs/README.md |
| `CHANGELOG.md` | 所有人 | 版本变更历史 |
