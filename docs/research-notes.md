# 技术选型核查笔记（research-notes）

> 记录时间：2026-12-02。这份笔记保留了重构前去官方源码和文档核实过的关键结论，方便以后回顾**“当初为什么选这几个库、避开了哪些坑”**。
>
> **用法**：本文件是**一行一条**的结论索引，供下次调研先查、避免重搜。完整报告目前只保留数据库 v1 定稿与落地记录（`docs/调研-2026-12-05/15`、`18`；历史调研稿已删）；检索流程/证据规则见 skill `jufe-algo-research`。新增结论按轮次加 §，格式：`URL 或 file:line | 一句话结论 | 官方/实测/源码/社区`。

---

## 一、Go 标准库防跨站（CSRF）
- **核实结果**：Go 1.25 起标准库 `net/http` 自带 `http.NewCrossOriginProtection()`（含 `Handler`、`AddTrustedOrigin`、`Check`、`SetDenyHandler`），我们用的是 Go 1.26，直接就能用，不用额外找第三方 CSRF 库。
- **来源**：[golang/go api/go1.25.txt](https://github.com/golang/go/blob/master/api/go1.25.txt)、[pkg.go.dev/net/http](https://pkg.go.dev/net/http#NewCrossOriginProtection)

## 二、登录会话库 `alexedwards/scs`（v2）
- **核实结果**：
  - `scs` v2.9.0 稳定成熟；官方仓库里**自带 `goredisstore` 子包**，直接基于 `go-redis/v9`，支持自定义前缀 `goredisstore.NewWithPrefix(client, "auth:sess:")`——根本不用自己手写 Redis 适配器，也不用引入老旧的 `redigo`。
  - 开启 `IdleTimeout = 7 天` + `Lifetime = 30 天` 后，每次已登录请求都会刷新滑动过期时间（代价是每个已登录请求多一次轻量 Redis 写入，小站完全无压力）。
- **来源**：[alexedwards/scs](https://github.com/alexedwards/scs)、[goredisstore.go](https://github.com/alexedwards/scs/blob/master/goredisstore/goredisstore.go)、[data.go](https://github.com/alexedwards/scs/blob/master/data.go)

## 三、异步任务队列 `hibiken/asynq`
- **核实结果**：
  - `v0.26.0`（MIT），基于 Redis，支持 Go 1.26。
  - **已知限制（我们明确接受并在代码里做好防护）**：① 目前还在 `v0.x`，`go.mod` 必须锁死具体版本别乱升；② 部分 Lua 脚本不支持 Redis Cluster，只跑在单机 Redis 上；③ 任务是“至少执行一次（at-least-once）”，所以抓取和写库代码必须保证重复跑也不坏数据。
- **来源**：[hibiken/asynq](https://github.com/hibiken/asynq)、[pkg.go.dev/github.com/hibiken/asynq](https://pkg.go.dev/github.com/hibiken/asynq)

## 四、数据库迁移工具 `pressly/goose/v3`
- **核实结果**：
  - `v3.30.2`（MIT），支持 `goose.NewProvider(goose.DialectPostgres, sqlDB, fsys, goose.WithSessionLocker(lock.NewPostgresSessionLocker()))`，自带 PostgreSQL 会话锁防止并发迁移撞车。
  - **防坑点**：SQL 里如果有 PostgreSQL 的 `DO $$ ... END $$;` 块，外面必须包 `-- +goose StatementBegin` 和 `-- +goose StatementEnd`，不然 goose 会按分号错误切分 SQL。
- **来源**：[pressly/goose](https://github.com/pressly/goose)、[migration_sql.go](https://github.com/pressly/goose/blob/master/migration_sql.go)

## 五、Kratos 单进程装配与中间件顺序
- **核实结果**：
  - Kratos 的 `FilterChain` 是从后往前包，所以排在列表第一个的 filter 在最外层——`http.Filter(csrfProt.Handler, sm.LoadAndSave)` 确实能保证“先拦跨站 CSRF，再读会话”。
  - 自动生成的 `RegisterXxxHTTPServer(s, srv)` 支持把多个模块注册到同一个 HTTP Server 上，这让“合并为单进程模块化单体”零阻力落地。
- **来源**：[go-kratos/kratos filter.go](https://github.com/go-kratos/kratos/blob/main/transport/http/filter.go)

## 六、模块边界自动检查（`boundary_test.go`）
- **为什么不用 `grep` 或新装 `golangci-lint`**：`grep` 会被注释误报；新引 lint 工具又会拉高全仓维护成本。
- **最终做法**：在 `juxfe-algo-backend/app/common/contracts/boundary_test.go` 里用 Go 自带的 `go/parser` + `go/ast` 扫描 `app/user/**` 里的**字符串字面量**（自动跳过注释），只要有人在 `user` 模块里直接写 SQL 碰 `submit_logs` 等 `core_data` 表，`go test ./...` 就会立刻报错并指出具体文件行号。

## 七、域名、未备案与 IP 证书
- **核实结果**：
  - 大陆服务器没做 ICP 备案时，拦截的是**未备案域名**，直接用 IP 访问 80/443 完全正常。
  - Let's Encrypt 的 IP 证书只走 HTTP-01 验证，校验文件走 **80 端口** 的 `/.well-known/acme-challenge/`，有效期 160 小时（`shortlived`），所以 80 端口必须一直开着。

## 八、开源许可证核实
- 核对过上游 [WUST-Algo-tracker](https://github.com/WUSTACM/WUST-Algo-tracker/blob/main/LICENSE) 与 [WUST-Algo-Frontend](https://github.com/WUSTACM/WUST-Algo-Frontend/blob/main/LICENSE)：两仓 `LICENSE` 都是 MIT 且写着 `Copyright (c) 2020 go-kratos`。所以我们完整保留原版权行、追加 `Copyright (c) 2026 JUXFE Algo Contributors`，并在 README 里写清上游来源和全部依赖的 SPDX 协议。

## 九、顺手对照过的其他开源项目
- **[Gitea](https://github.com/go-gitea/gitea)**：同样走“单二进制 + 单数据库 + 可选 Redis + 模块划分”路线，非常适合小团队自部署。
- **[River](https://github.com/riverqueue/river)**：基于 PostgreSQL 的 Go 任务队列（MPL-2.0），以后如果不想要 Redis 队列可以当备选，目前没必要换。
- 搜遍 GitHub 也没找到能直接套用的多 OJ 刷题统计成品，说明“5 平台爬虫 + 判题状态归一 + 去重统计”这部分自研是对的，而登录、迁移、队列这些通用能力借现成库最划算。

## 十、阶段 1 修复方案外部技术核查（2026-12-03）

- `https://leetcode.cn/graphql/` | 实测 `recentSubmissions(userSlug:"sanenchen-o")` 免登返回 30 条，字段含 `id/status/lang/submitTime/question{titleSlug,translatedTitle,questionFrontendId,title}`；与 `userProfilePublicProfile` 可在同一个 POST 里同时查询 | 实测
- `https://leetcode.cn/graphql/` | 实测 `submissionProgress` 含 `acSubmissions`（sanenchen-o=698）、`acTotal=394`、`totalSubmissions=1362`；`acSubmissions` 是 AC 提交次数，可用于真实 AC 率 | 实测
- `https://leetcode.cn/graphql/` | 实测 `languageList` 返回 26 种语言（id 0=cpp、1=java、10=golang、11=python3、20=typescript 等），可用于校验语言映射，但不覆盖全部历史语言 | 实测
- [codewithsathya/leetcode-api leetcode.schema.graphql](https://github.com/codewithsathya/leetcode-api/blob/main/leetcode.schema.graphql) | 社区抓取的 GraphQL schema 确认 `recentSubmissions(userSlug:String!): [FeedSubmissionNode!]!`，`FeedSubmissionNode` 含 id/lang/status/submitTime/question | 源码
- 同 schema | `SubmissionStatus` 枚举含 A_10=AC、A_11=WA、A_12=MLE、A_13=OLE、A_14=TLE、A_15=RE、A_16=Internal Error、A_20=CE、A_30=Timeout；现有修改方案漏了 A_16/A_30 | 源码
- 同 schema | `SubmissionLang` 枚举含 A_0=cpp、A_1=java、A_2=python、A_4=c、A_10=golang、A_11=python3、A_12=scala、A_13=kotlin、A_16=html、A_17=pythonml、A_18=rust；`languageList` 缺 A_16/A_17，不能只靠它反查 | 源码
- [PostgreSQL ALTER TABLE](https://www.postgresql.org/docs/current/sql-altertable.html) | 官方确认 `ADD CONSTRAINT ... NOT VALID` 不扫描表、可立即提交；`VALIDATE CONSTRAINT` 只取 SHARE UPDATE EXCLUSIVE 锁，不阻塞并发读写 | 官方
- [PostgreSQL pg_constraint](https://www.postgresql.org/docs/current/catalog-pg-constraint.html) | 官方确认 `conkey` 是约束列 attnum 数组，可 join `pg_attribute` 精确定位单列 CHECK 约束 | 官方
- [hibiken/asynq processor.go](https://github.com/hibiken/asynq/blob/master/processor.go) | 官方源码用 `errors.Is(err, SkipRetry)` 判定；用 `%w` 包装（包括多个 `%w`）可让任务跳过重试直接归档 | 官方源码
- [Go fmt.Errorf](https://pkg.go.dev/fmt#Errorf) | Go 官方文档：多个 `%w` 会返回 `[]error` 的 Unwrap，`errors.Is` 可以同时命中原始错误和 `asynq.SkipRetry` | 官方
- [LeetCode 中国站](https://leetcode.cn/) | 没有公开的官方 GraphQL API 文档，`recentSubmissions` 属于公开但未承诺稳定的内部字段；实现时仍应保留 `recentACSubmissions` 兜底并记录抓取失败原因 | 实测/社区

## 十一、追加技术核查（2026-12-03 下午；原施工单已删除，仅留结论）

- [Go 源码 net/http/csrf.go](https://github.com/golang/go/blob/master/src/net/http/csrf.go) | CrossOriginProtection 用 Sec-Fetch-Site 头或比较 Origin 与 Host 判定跨源；GET/HEAD/OPTIONS 安全方法一律放行；两个头都缺失时按同源/非浏览器请求放行（GM_xmlhttpRequest 若不发这两个头可能本就不会被拦） | 官方源码
- [pkg.go.dev net/http#CrossOriginProtection](https://pkg.go.dev/net/http#CrossOriginProtection) | NewCrossOriginProtection 为 Go 1.25 新增；AddTrustedOrigin 精确匹配 scheme://host[:port]，AddInsecureBypassPattern 按 ServeMux 路径模式放行（可精确到单个 POST 路径）；故 plan 的“只放行 3 个 token 鉴权 POST”可用 bypass pattern 实现，但必须写后端真实路径（Nginx 会拼 /v1 前缀） | 官方
- [Tampermonkey 官方文档 @updateURL/@downloadURL](https://www.tampermonkey.net/documentation.php) | @updateURL 拉元数据文件比对 @version（必须有 version），更高才按 @downloadURL 下载；因此 .meta.js 单一版本号真相源可行，但安装与自动更新仍需 @downloadURL 指向 .user.js，且两者内容需成对维护 | 官方
- [RFC 7636 PKCE](https://datatracker.ietf.org/doc/html/rfc7636) | 公共客户端授权码流程用 43~128 字符 code_verifier + S256 challenge；授权码/令牌不应长期暴露在 URL，回调换取 access token 后存 GM 存储，有效期由服务端 token 控制 | 官方

## 十二、登录 Cookie 可用性检测与登录后跳转调研（2026-12-03）

- [MDN Navigator.cookieEnabled](https://developer.mozilla.org/en-US/docs/Web/API/Navigator/cookieEnabled) | 只表示浏览器总体是否启用 Cookie；浏览器仍可能因 SameSite/Secure 策略拦截具体 Cookie，单靠它不足以判断登录态能否保存 | 官方
- [StackOverflow cookiesEnabled 实现（revision 62252）](https://stackoverflow.com/revisions/62252cfa-7cbd-493e-95e5-52fb5b735d4c/view-source) | `navigator.cookieEnabled` 不可靠，经典做法是写入 `testcookiesenabled=1` 再读回并清理测试 Cookie | 社区
- [Volcengine 如何判断 Cookie 可用](https://www.volcengine.com/article/783632) | 同样推荐写入+读回 test_cookie；并指出 HttpOnly Cookie 前端不可见，所以测试 Cookie 只能证明非 HttpOnly 可写 | 社区
- [Chrome DevTools Protocol SetCookieBlockedReason](https://chromium.googlesource.com/devtools/devtools-frontend/+/5a88658fd2d9c9c3443f8f57a60c4093ec5491b4/node_modules/devtools-protocol/pdl/browser_protocol.pdl) | 官方枚举了 Cookie 被拒原因：SecureOnly（Secure 但非安全连接）、SameSiteLax/Strict、SameSiteNoneInsecure 等，可作为排查依据 | 官方源码
- [OmniRoute commit 47147e0](https://github.com/cheaper-inference/OmniRoute/commit/47147e0bcd5aa1d4f42df04c5b4e9e9a1f792ac4) | 真实项目把登录后的 `router.push` 改为 `window.location.href` 整页导航，确保 auth_token Cookie 先提交，避免 307 弹回登录页（cookie race） | 源码
- [Keycloak 错误文案](https://stackoverflow.com/questions/76760999) | 成熟产品在 Cookie 缺失时会明确提示“Cookie not found. Please make sure cookies are enabled in your browser”，而不是静默跳回登录页 | 社区
- [oidc-client-ts / Auth0 SPA 文档](https://auth0.com/docs/libraries/auth0-spa-js) | SPA 登录标准做法：独立回调路由完成会话交换后整页跳转，不在同一页面里假设 Cookie 已即时生效 | 官方
- 结论：本项目采用「写测试 Cookie 读回（判 disabled/blocked/insecure）+ 登录成功后立即 `/auth/me` 校验会话 + 校验通过后 `window.location.replace` 整页跳转」三段式；测试 Cookie 用 `Secure; SameSite=Lax; Path=/` 并清理，避免残留。 | 综合

## 十三、五个线上问题与技术栈/数据库调研（2026-12-05）

> 2026-12-05 的六份调研报告已删除（文档清理）；以下只留仍有效的结论级链接，定稿见 15/18。

- [golang.org/x/time/rate](https://pkg.go.dev/golang.org/x/time/rate) | `NewLimiter(rate.Every(30s),1)` 即 30 秒 1 次、突发 1；`SetSpider` 用 `user:<id>` 做 key（跨 6 平台共享）是「一口气绑 6 个必 429」的直接原因，同文件 `Update` 已按 `user+platform` 分桶可对照 | 官方
- [WAI-ARIA APG Tabs](https://www.w3.org/WAI/ARIA/apg/patterns/tabs/) | 若用 tabs 必须 tablist/tab/tabpanel + aria-selected + 方向键 + 互斥 panel；「我的资料」是长文锚点导航，正确模式是锚点+scrollspy 或子路由 | 官方
- [MDN scroll-margin-top](https://developer.mozilla.org/en-US/docs/Web/CSS/scroll-margin-top) | `scrollIntoView({block:"start"})` 必被 64px sticky 顶栏遮挡，`scroll-margin-top` 是标准解法；全仓 0 处使用是目前「点左边难受」最直接的来源 | 官方
- [Vue Router scrollBehavior](https://router.vuejs.org/guide/advanced/scroll-behavior.html) | 当前 `scrollBehavior` 只看 savedPosition/回顶、不处理 hash；配合 `router.replace({hash})` 才能让设置页分区可分享可后退 | 官方
- [Vue Router 导航守卫](https://router.vuejs.org/guide/advanced/navigation-guards.html) | 全仓 0 处 `onBeforeRouteLeave`，多步导入/上传中途离开无确认；导入向导应路由化 + 离开确认 | 官方
- [Codeforces API methods](https://codeforces.com/apiHelp/methods) | `contest.list` 返回全部比赛（含 BEFORE），API 限流 1 req/2s；是「比赛赛程」最低成本数据源（一次请求全量） | 官方
- [AtCoder contests](https://atcoder.jp/contests/) | 官方只有 HTML（Upcoming/Recent 表自带 Duration，时间在 `fixtime-full`）；服务端抓取需容错页面改版 | 官方页面
- [LeetCode CN GraphQL](https://leetcode.cn/graphql/) | `contestUpcomingContests` 匿名可读但无 contest id（需 title+startTime 组键），非公开契约，失败要有降级开关 | 实测
- [牛客竞赛中心](https://ac.nowcoder.com/acm/contest/vip-index?topCategoryFilter=13) | 无公开 JSON，赛程在 HTML `data-json`；解析最脆，需告警 | 实测
- [QOJ contests](https://qoj.ac/contests) | 公开 HTML 735KB、无「即将开始」保证，每天 1 次即可；洛谷 `contest/list` 实测 302 WAF，不建议服务端抓 | 实测
- [Kratos](https://github.com/go-kratos/kratos) | 官方定位 cloud-native microservices；本项目 proto 路由 34 条 vs 手写 103 条、gRPC 注册 0、pb.go 10997 行 → 实际是「Kratos mux + 手写 handler」，建议保留并冻结 proto，不迁 chi/Gin | 官方/源码
- [Chi](https://go-chi.io/) | 若某天真要摘 Kratos，chi 是唯一最佳落点（100% net/http 兼容、中间件可原样搬）；Gin/Echo 污染 handler 签名、Fiber 不兼容 scs | 官方
- [goose](https://github.com/pressly/goose) | 11.9k stars / 2026-12 仍活跃，已有咨询锁串行化；atlas 的声明式漂移检测对 11 迁移/单库/单人维护是净增复杂度，不换 | 官方
- [asynq](https://github.com/hibiken/asynq) | 13.9k stars / 2026-11 活跃，纯 Redis 无独立进程，2 核机器 2 队列×concurrency 2 合理，不换 | 官方
- [GORM](https://gorm.io/docs/) | 已被 118 处 `.Model(`/307 处 `.Where(` 深度使用、DAL 已隔离；迁 sqlc/ent 是纯重写零功能收益 | 官方
- ~~ECharts 入口预加载~~（已修，2026-12-05 C5）：源码已按需，但当时产物 `dist/index.html` 仍 `modulepreload` echarts；修法是收敛 `vite.config.ts` 手写 `manualChunks`，修后首屏 gzip 383,469→152,445、echarts 预加载 0（见 18 §7.2 C5） | 综合

## 十四、导入管道（文件→校验→落库→生效名单）最佳实践调研（2026-12-05）

> 原设计稿已删除；最终落定口径见 15 §2/§4.2/§5 与 18 §4.3/§4.4（逐人对比、不自动移除、不建 membership/事件表）。

- [Pipes and Filters（Azure Architecture Center）](https://learn.microsoft.com/en-us/azure/architecture/patterns/pipes-and-filters) | 把处理任务拆成可独立测试/替换的 filter，用 pipe 串起来；可同进程也可分离部署 | 官方
- [Load staging tables（Microsoft Learn）](https://learn.microsoft.com/en-us/training/modules/load-optimize-data-into-relational-data-warehouse/2-load-staging-tables) | 批量装载最常见模式是「文件→staging 表→SQL 合并到目标表」；本项目已有 staging，方向正确 | 官方
- [Transactional outbox（microservices.io）](https://microservices.io/patterns/data/transactional-outbox.html) | 同一 DB 事务写业务行+事件行，再由 relay 投递，避免 2PC 与不一致 | 官方
- [Idempotent Consumer（microservices.io）](https://microservices.io/patterns/communication-style/idempotent-consumer.html) | 至少一次投递下消费者必须幂等，用 (consumer,event_id) 去重 | 官方
- [Domain Event（Martin Fowler）](https://martinfowler.com/eaaDev/DomainEvent.html) | 领域事件是「捕获领域内发生了什么」的通知/集成手段，不等于事件溯源 | 权威
- [Specifications（Martin Fowler）](https://www.martinfowler.com/apsupp/spec.pdf) | 把业务规则封装成可 and/or 组合的规格对象，避免规则散在 if 里 | 权威
- [Parse, don't validate](https://lexi-lambda.github.io/blog/2019/11/05/parse-don-t-validate/) | 边界处把原始数据解析成类型，让非法状态不可表示；本项目应从 RawCell→RowV1 | 文章
- [Event Sourcing（Azure Architecture Center）](https://learn.microsoft.com/en-us/azure/architecture/patterns/event-sourcing) | 事件溯源适合审计/回放要求高的复杂领域；本项目导入是 CRUD 型、量小，不建议 | 官方
- [CQRS（Azure Architecture Center）](https://learn.microsoft.com/en-us/azure/architecture/patterns/cqrs) | 读写模型分离，读侧可建投影；本项目用「生效名单投影表」即可，不必拆服务 | 官方
- [Materialized View（Azure Architecture Center）](https://learn.microsoft.com/en-us/azure/architecture/patterns/materialized-view) | 数据形态不适合直接查时，可预计算读模型 | 官方
- [PostgreSQL Partial Indexes](https://www.postgresql.org/docs/current/indexes-partial.html) | 部分索引只索引谓词子集，适合 `WHERE valid_to IS NULL` 这类「当前有效」查询 | 官方
- [PostgreSQL INSERT](https://www.postgresql.org/docs/current/sql-insert.html) | `INSERT ... ON CONFLICT` 是幂等 upsert 的基础工具 | 官方
- [Kimball Type 2](https://www.kimballgroup.com/data-warehouse-business-intelligence-resources/kimball-techniques/dimensional-modeling-techniques/type-2/) | SCD2 用「新增行 + 生效/失效时间」保留历史，而非覆盖旧值 | 权威
- 结论（2026-12-05 定稿修正）：采用「staging 批次 + 逐人对比 + 行级错误/原始单元格」；**不建 membership 投影、不建事件表/outbox**，文件不要求全量、不自动推断移除（15 决策 3/5/8）。以下外部资料仅作模式参考。 | 综合

## 十五、数据库 v1 上线（2026-12-06）

- [18 §7.5/§7.6](./调研-2026-12-05/18-v1基线落地决策记录.md) | 2026-12-06 数据库 v1 已上线（后端 main `c90b124` / 前端 main `298d93b`；旧库 `algo_pre_v1` 保留，回滚=切回旧库+恢复 release 备份）；上线后基础测试通过（4 平台绑定、`submit_logs` 472 / `user_solved_problems` 218 / `contest_calendar` 96，公告已发布）| 实测
## 十六、任务系统与题目链接解析（2026-12-06）

> 完整报告：[19-任务系统运行机制与链接解析设计.md](./调研-2026-12-05/19-任务系统运行机制与链接解析设计.md)（机制 + 问题 + f(link) 设计 + 优化清单）。

- `app/core_data/internal/spider/platform/codeforces.go:81-110,203` + `platform/nowcoder.go:46-56,201,304` | 入库 `problem_key` 不是统一题号：CF = `[problemsetName-]contestId-index + " " + 题名`（如 `1-A Game`），牛客 = `problemId + " " + 题名`；AtCoder=taskId、洛谷/QOJ=插件 PID | 源码
- `app/core_data/internal/data/dal/task.go:485-514` + `service/task_rules.go:136-142` | 任务指定题判定按 `(user_id,platform,problem_key)` 精确等值，建任务只 trim 不归一 → 教师手填 `1850A`/`213897` 对 CF/牛客大概率永不判定；修复方案推荐 canonical key + 判定侧两阶段反查旧 key（零迁移） | 源码
- 洛谷题目页 2026-12-06 实测 | 无 Cookie 首次 302；带 CookieJar（C3VK）后 200 / 约 43KB，页面 `<script id="lentille-context" type="application/json">` 含 `pid/name/difficulty/tags`；`?_contentOnly=1` 仍返回 HTML，不是 JSON 接口 | 实测
- CodeForces 2026-12-06 实测 | 题目页 200 / 约 63KB，`div.title` 有题名；**不存在的题返回 200 首页**（内容校验必需）；`problemset.problems` 全量 200 / 2.29MB / 11,555 题（name/rating/tags），只适合后台每日快照；Gym standings 匿名 400 | 实测
- AtCoder/牛客/QOJ/力扣 2026-12-06 实测 | AtCoder 题目页 200 / 约 22KB 且 404 可判；牛客题目页可能返回「没有查看题目的权限」页（必须内容校验），比赛题链接不能直接换算 DB key；QOJ 无浏览器 UA 403、有 UA 200；力扣 CN GraphQL 匿名可用但力扣不能做指定题 | 实测
- 设计结论 | f(link)=解析层(纯函数,零网络) + DB 反查层(本站 `user_solved_problems`) + 可选联网元数据层；推荐接口 `POST /v1/core/task/problem/resolve`（批量 ≤20 行、逐行错误码、失败不阻塞任务保存）；v1 先零联网、洛谷抓题面元数据待合规拍板 | 设计
- 落地（2026-12-06） | Phase 1 清理 PR #45 已合并（后端 -5794 行 / 前端 -2265 行：AI 模块、假页面、旧 group、任务防御代码）；Phase 2 解析器+粘贴 PR #46 已合并（后端 +1725 行 / 前端 +1075 行：`internal/problem`、`POST /v1/core/problem/resolve`、canonical 判定对齐、TaskItemPasteModal） | 实测/源码




## 十七、前后端契约审查（2026-12-06）

> 完整报告：[20-前后端契约审查与整改方案.md](./调研-2026-12-05/20-前后端契约审查与整改方案.md)（问题 P0×5/P1×8/P2×6 + 整改方案 A/B/C + 导出整改清单 + 后端石山治理清单）。

- @@juxfe-algo-backend/openapi.yaml@@ | 7038 行/132 paths/257 schemas；**redocly lint = 20 errors + 72 warnings**（无 servers、19 个 operation 缺 summary、40+ 缺 4xx）；**0 个可复用错误 schema**、0 处 problem+json | 实测（redocly v2）
- 成功响应体盘点 | 4 类：①@@{code,message,data}@@ 信封（89 个 Reply 方法/71 Reply struct，主流；task.go:930、culture.go:390、ranking_class.go:72-76）②user proto 扁平 @@{success,message}@@（api.ts:115、openapi:5429）③**导出裸 JSON**（export_http.go:187-191、export.go:356）④孤儿 @@{code:0,data}@@（http.go:142） | 源码
- 错误体盘点 | 3 类：kratos 默认 @@{code:HTTP状态,reason,message}@@（kratos v2.9.2 transport/http/codec.go:107-118 + errors.pb.go:24-33）、手写 @@{code:HTTP状态,message}@@（http.go:482）、导出业务码 @@{code:40001..,message}@@（export_http.go:206、export_params.go:51-57）；同一导出接口 401→code=401、参数错→40001 | 源码+依赖源码
- openapi 类型漂移 | @@api.core.v1.bulletin.ListBulletinRes.code/total/page/pageSize@@ 声明 string（openapi:4914-4933），Go 实为 int32/int64（bulletin.go:66 起 Code:1/2/3）；命名三套 Jufe*/Reply/proto 点号名 | 源码
- 分页语义 | 参数混用 page(20)/pageSize(22)/limit(6)/offset(3)/cursor(2)；导出 jobs 的 @@total=len(list)@@（export.go:546）与 task/culture 的 total=总数（task.go:930）相反，openapi:6998-7004 还把「条数」写成规范 | 源码
- 异步 202 | 导出 202 仅返回 @@{jobId,status}@@，无 Location/statusUrl（export_http.go:119）；RFC 9110 §15.3.3 要求 202 表示「描述当前状态并指向/内嵌状态监视器」；AIP-151 用 Operation 的 name 作轮询标识 | 官方
- 错误规范 | RFC 9457 Problem Details（application/problem+json）、AIP-193 标准化错误；项目 0 处 problem+json | 官方
- 分页规范 | AIP-158：page_size 可选 + next_page_token；total_size = 集合总数（可估） | 官方
- 下载文件名 | 导出 Content-Disposition 用 filename + filename*（UTF-8 白名单编码），符合 RFC 6266 §4.1 | 官方+源码
- 后端石山量化 | 107 手写路由 + 8 proto 服务双轨、17 注册函数；statistic_ops 1460 / client_sync 1447 / task 1404 / team 1388 / spider 1107 / http.go 847；export.go 907 混合同步/异步/worker、export_job.go 568 捆绑 repo+Redis+文件；响应写出 4 套 helper；前端 api.ts 5910 行/113 apiCall/45 any 逃生舱 | 源码
- 整改路线 | A 导出契约止血（1~2 人日）→ B 契约单源化（respond 层 + openapi 门禁 + 前端分域/类型，3~5 人日）→ C 热点渐进；需负责人拍板成功体/错误体/分页/时间/双轨 5 个分叉 | 设计

## 十六、架构重构（业务/架构/契约三线）调研结论（2026-12-07）

> 完整报告：docs/架构重构/00~05 + 附录 A/B/C。以下为一行一条结论，供后续复用，避免重搜。

- docs/架构重构/00-契约与架构重构总纲.md | v2 契约只改接口形状，不解决口径重复/god service/权限散落；必须业务+架构+契约按域垂直切片 | 源码审查
- docs/架构重构/01-业务主流程与边界审查.md §5.2 | 生涯 AC 至少 6 处独立实现、本周 AC 至少 4 处；当前数值一致，但已证实 7 处口径不一致（热力图 AC=提交次数、力扣 count 采样、团队成员集合、成就过滤、前端成就 1000 条、力扣时间窗、班级 365 天） | 源码+附录 C
- docs/架构重构/附录/A §3 | 29 个 service/biz 文件 185 处直连 DB/Redis；37 事务 31 在 service；boundary_test 只守 user→core 单向 | 源码审查
- docs/架构重构/03-业务域拆分与目标架构.md | 拆 10 域（IAM/ORG/TEAM/OJI/OJD/TASK/CUL/CNT/EXP/ADM）+ PLT 内核；依赖链 PLT→IAM→ORG→TEAM→OJD→OJI，旁路 CUL/CNT/TASK/EXP；ADM 反向实现内核接口 | 设计稿
- docs/架构重构/04-测试策略与可测性.md | 后端 112 测试文件/624 Test/9 秒；集成 17 文件/54 Test 但 CI 不跑；契约测试 0；前端 42 文件/368 case 无组件测试 | 实测
- docs/架构重构/02-风险清单.md §4 | Zalando rule 115（MUST NOT URL versioning）/104（MUST bearer/oauth2）与 /v2+Cookie 方案冲突；「100% 零例外」不可验收，改「默认 Zalando + 例外 ADR」 | 官方规则
- docs/架构重构/02-风险清单.md R-02 | problem+json 覆盖不到中间件（401/403）与 Nginx（429/413/502/504）；需 Kratos ErrorEncoder + Nginx error_page | RFC 9110/9457 + 源码
- docs/架构重构/02-风险清单.md R-08 | openapi-typescript/openapi-fetch 2026-11 起 maintenance mode；Scalar 要 Node≥22；Redocly 2.87 要 Node≥22.12/20.19<21；工具链必须 Node 22 + 锁版本 + P0 实测 | 官方仓库
- docs/架构重构/02-风险清单.md R-06 | Redis 512MB noeviction + auth fail-closed：v2 幂等/限流键增长可导致全站 401；P0 必须做 keyspace 预算与 70% 告警 | 源码+运维文档
- docs/架构重构/附录/B §8 | 前端 v2 四个硬阻断：string ID 路由正则、unix 秒→RFC3339、page/total→cursor、无 CSRF；api.ts 5910 行/7 种解包/3 套错误判定需先拆 | 源码审查
- docs/架构重构/附录/B §3 | 全站动态 AllActivities 每条提交串行 getById（每页最多 50 次 N+1）；无服务端状态缓存，首页 7 并发请求 | 源码审查
- RFC 9110 §15.3.3 | 202 只要求「状态监视器线索」，不强制 Location；Location 正式定义在 201/3xx，Retry-After 在 503/3xx/429；项目保留 202+Location+Retry-After 为实现约定 | 官方
- RFC 9110 §15.5.14/§15.5.21 | 413 是请求内容过大；业务上限应用 422（导出超限改 422 EXPORT_TOO_LARGE） | 官方
- draft-ietf-httpapi-ratelimit-headers-12 | 限流头是 RateLimit/RateLimit-Policy 结构化字段，不是旧的三头 RateLimit-Limit/Remaining/Reset | 草案
- draft-ietf-httpapi-idempotency-key-header-09 | Idempotency-Key 为 Structured Field String；在途 409、同 key 不同 payload 422；需定义作用域/指纹/保留期 | 草案

## 十七、预发布 greenfield 全量重构决策（2026-12-07）

> 前提：系统尚未正式发布；负责人明确无过渡期、无旧数据兼容、无旧版回滚；旧代码仅作业务知识来源。

- docs/架构重构/00-总纲 | 全量重建为 Go + PostgreSQL + Nginx 三组件；10 域 + PLT；W0~W7 约 103~134 人日 | 设计定稿
- docs/架构重构/decisions/ADR-003 | Redis 全部移除：会话（scs PG Store）、作业（River）、临时状态（PG 表）、限流（进程内） | 决策
- docs/架构重构/decisions/ADR-004 | River v0.45 支持 Go 1.26，PostgreSQL 作业队列/周期作业/InsertTx 同事务入队 | 官方 release
- docs/架构重构/decisions/ADR-005 | 去 Kratos/proto，Go 1.22+ net/http ServeMux + oapi-codegen std-http-server + OpenAPI 3.1.2 | 官方文档
- docs/架构重构/decisions/ADR-006 | pgx/v5 + sqlc 替代 GORM；sqlc >=1.30 支持 pgx/v5 | 官方文档
- docs/架构重构/decisions/ADR-007 | 每域一个 PG schema（13 schema / 45 表）；跨域只逻辑引用，跨域写同事务经 context 传 pgx.Tx | 设计定稿
- docs/架构重构/decisions/ADR-008 | UUIDv7 主键（google/uuid NewV7），JSON/路径 string | 官方源码
- docs/架构重构/decisions/ADR-002 | 无 URL 版本化（/api），符合 Zalando rule 115；唯一标准例外是 Cookie 认证（ADR-001） | 标准
- docs/架构重构/decisions/ADR-012 | 排行榜 60s 快照 + keyset 游标（snapshot_id + score/user_id），不再用 offset-cursor 例外 | 设计定稿
- docs/架构重构/decisions/ADR-017 | 密码 Argon2id，服务端哈希；去掉前端 SHA-256 预哈希 | 设计定稿
- docs/架构重构/decisions/ADR-018 | problem_key 入库归一（CF contestId+index、AT contest+task、牛客数字、洛谷 P/B、QOJ 数字、力扣 slug）；题名单独存；力扣时间窗/任务 count 排除 | 设计定稿
- docs/架构重构/06-全量重构清单 | W0~W7 可勾选任务清单（契约/内核/域/前端/测试/部署），每项带验收 | 执行清单
- docs/架构重构/07-数据库设计-v2 | 13 schema / 45 表；空库重建；不兼容旧 36 表 | 设计定稿
- docs/架构重构/08-业务规则与流程规格 | 4 角色权限矩阵、18 条流程、指标目录（career/week/heatmap/ranking/task 等）、状态机、API 资源 | 设计定稿
- juxfe-algo-backend/docs | 已复制 docs 并 git add 跟踪（52 个文件）；后端 AGENTS 已加 greenfield 横幅；本地 docs 为工作副本 | 已执行
