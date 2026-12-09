# I · 复杂度预算与测试独立化规范

> 状态：新增（2026-12-07）。目标：业务逻辑保持简单可读；测试由独立测试子代理按规范与边界编写，避免“实现者自写测试/自证正确”；空库不背旧结构包袱。
> 适用：所有 Go/Vue 业务代码、测试代码、数据库设计与 W0~W7 验收。

## 0. 五条原则

1. **显式优先**：平铺直叙 > 抽象分层；表驱动 > 分支爆炸；纯函数 > 副作用；一种写法 > 多种聪明写法。
2. **复杂度预算**：函数/分支/嵌套/参数有硬上限（§1）；超限必须拆分，不得用注释糊过去。
3. **测试独立**：实现者不写最终测试、不签测试通过；测试由独立测试子代理从规范/边界出发编写（§3）。
4. **测试边界**：测试 API/DB/并发/权限/状态机/文件/停机等边界，不只测“业务函数返回值符合预期”（§4）。
5. **空库自由**：不为旧数据/旧代码/假想未来留表、留列、留兼容；W0-05 只允许“减表/减列/减约束”（§5）。

## 1. 生产代码复杂度预算（硬上限）

| 指标 | 上限 | 检查方式 |
| --- | --- | --- |
| 单函数行数 | ≤60 行 | AST 检查（W1-B22 扩展）+ review |
| 圈复杂度 | ≤10 | gocyclo（可选）或 review |
| 嵌套深度 | ≤3 层 | review + AST |
| 参数个数 | ≤5 个 | review；多参数用结构体 |
| 单文件行数 | ≤400 行（已有） | AST 检查 |
| handler 行数 | ≤80 行（已有） | AST 检查 |
| 跨域 app 接口方法数 | ≤3；HTTP/strict-server 组合接口不受此限（生成委托） | review |
| 包级可变状态 | 0 | 禁止 init/全局单例/注册表 |

**禁止清单**（出现即 review 拒绝）：

- 通用 Repository / UnitOfWork / 事件总线 / outbox / 事件溯源 / 动态 DSL / 反射路由。
- 为“未来可能”加的第二套抽象、泛型框架、插件系统、规则引擎。
- 单实现接口（除非是测试 seam 或跨域 app 边界）；超过 3 个方法的 app 接口。
- 函数内多层闭包/回调/链式调用；`interface{}`/`any` 传业务数据。
- 生产代码中 `if testing` / build tag 分支 / 仅测试用导出函数。
- 手写 SQL 散落在 handler/usecase（只允许 repo 的 sqlc 查询）。

**强制做法**：

- 业务规则放纯函数（无 DB/HTTP/clock 全局），表驱动枚举/状态映射。
- 每个域一个 http 适配层、一个 repo 适配层；不额外套 usecase 抽象层。
- 错误只在边界映射一次（domain.Error → problem+json）；不层层包装自定义错误类型。
- 注释只写“为什么”，不写“做了什么”；命名完整可读。

> 例外：超过预算必须有 PR 说明、拆分计划、reviewer 签字；不得以“逻辑复杂”为由保留。

## 2. 已识别的复杂热点与裁决

| # | 热点 | 复杂度来源 | 裁决 |
| --- | --- | --- | --- |
| 1 | strict-server 多域装配 | 生成的请求/响应对象 + 组合结构体 | **保留**，但每域只做薄适配；禁止在 cmd/server 写业务；生成代码不手改 |
| 2 | 幂等 | 指纹/在途/响应缓存 | **仅导出创建写幂等表**（插件 claim 靠 claim_code 一次性）；只存 result_id、不缓存 response_body；不做全站通用中间件 |
| 3 | 任务判定 | 3 类型 × 人工覆盖 × 动态成员 | **纯函数 + 判定矩阵**；唯一入口 Judge()；**删除 TASK 60s 缓存/OJD LRU/CacheInvalidator**（500 人规模不值） |
| 4 | 排行榜快照 | 多 scope/period 聚合 | **单 River 作业 + SQL + 快照表**；不引入缓存层 |
| 5 | 成就 48 条 | 规则多、阈值多 | **规则表数据驱动 + 纯函数**；禁止 48 个 if/else 或前端二次计算 |
| 6 | 插件同步状态机 | 页/断点/重放/过期 | **PG 状态 + 纯转移函数 + CAS**；不引入 Redis/Lua/第二套状态 |
| 7 | 分域 sqlc | 12 个配置条目 | **统一模板**，每域一份 schema 列表；禁止动态拼接 SQL |
| 8 | River 作业 | 重试/事务/周期 | **InsertTx 同事务 + 幂等**；JobCompleteTx 默认关闭（降低心智负担） |
| 9 | 导出 ZIP/大文件 | 流式/内存/临时文件 | **流式写 + 临时文件 + rename**；禁止内存拼 ZIP |
| 10 | scs PG Store | 自定义 Store | **窄实现（Delete/Find/Commit）+ 每分钟清理**；不扩展成通用会话框架 |
| 11 | 前端成就计算 | 旧 v11Features 1080 行/48 条二次实现 | **删除**；前端只渲染后端结果；CI grep 禁止阈值/规则 |
| 12 | 迁移装配 | 13 目录/13 版本表 | **单目录全局递增编号 + 单版本表**（简化） |

## 2.1 复核提案裁决（2026-12-07）

| 提案 | 裁决 | 理由 |
| --- | --- | --- |
| 删 AfterCommit/WithoutTx，改 WithTx 返回 []Effect | **不采纳** | 会污染所有 app 方法签名/跨域调用，复杂度更高；AfterCommit 是局部小机制，保留并限制“仅最外层、回调去 tx” |
| 删 TASK 60s 缓存 + OJD LRU + CacheInvalidator | **采纳** | 500 用户规模收益低、失效路径多；已改 00 §3.6/03 §1.5/08 §2.11/06 W4-06 |
| 删前端 v11Features 成就计算（1080 行） | **采纳** | 规则已迁后端/附录 G；W0-08 删除 + CI grep |
| G1 只留 sqlc schema 门禁，删 SQL 字符串扫描 | **采纳** | 字符串扫描可被 fmt.Sprintf/search_path 绕过；sqlc 分域是 codegen 期硬门禁 |
| cmd/server 显式字段+转发代替 embedding | **不采纳** | 会写上百个转发方法，样板更多；embedding + 每域窄接口更简单 |
| 幂等缩到导出+claim，不存 response_body | **采纳** | 降为两处小机制；07 改 result_id |
| 空库砍 1 表 + 11 列 | **部分采纳（只砍列）** | 砍列已采纳；砍表（plugin_sync_runs 等）会破坏审计/预览/计数，暂不砍 |
| 13 迁移目录改单目录 | **采纳** | 单版本表装配更简单；07/H/06 已改 |
| 覆盖率/数量门禁改规范覆盖矩阵 | **采纳** | 数量门禁会诱导凑数测试；改为规范条目 1 正 1 反 1 边界矩阵 |
| L4 用真实 Session/CSRF/ErrorEncoder | **采纳** | fake 中间件会漏契约漂移；04 §5 已改 |
| golden 期望值归测试代理、禁 -update、变异自检 | **采纳** | 04 §5 已加 |

## 3. 测试独立化协议（硬流程）

### 3.1 阶段

| 阶段 | 谁做 | 输入 | 输出 | 禁止 |
| --- | --- | --- | --- | --- |
| A 实现 | 实现子代理 | 04/08/OpenAPI/07 | 业务代码（不含最终测试） | 不写“最终测试”给自己签收；可做临时手工验证但不入库 |
| B 自检 | 实现子代理 | 代码 | build/vet/手工 smoke/复杂度 checklist | 不得以自写测试作为通过依据 |
| C 写测试 | **独立测试子代理** | 规范（04/08/OpenAPI/07）+ 只读代码 | 测试计划（需求→用例映射）+ `_test.go` | 不改生产代码；不照抄实现细节命名；不测私有实现 |
| D 验证 | **独立验证子代理** | 测试 + 规范 + 代码 | 通过/不通过 + 覆盖/边界审查 | 不是测试作者；不帮实现者改测试来“变绿” |

### 3.2 测试代码位置与解耦规则

- 单测文件仅 `_test.go`；app/http/repo 测试放**外部测试包**（`package foo_test`），只调公开接口/HTTP/DB。
- domain 纯函数可在同包测试（无副作用），但不得 import 其他域/DB/HTTP。
- 集成测试放 `test/integration`（独立包）；fixture 放 `test/golden/testdata`、`test/perfseed` 等测试包内（当前无独立 `test/fixture` 目录）；testkit 若引入放 `internal/platform/testkit` 或 `internal/<domain>/testkit`，**只允许测试 import**（当前测试基座为 `test/testutil` + `test/archsupport`）。
- 禁止生产代码 import testkit；禁止测试专用导出/hook/分支；禁止 sleep 等时间（用 fake clock/轮询上限）。
- CI 增加：生产包不得 import testkit；测试文件不得出现业务包私有符号（除 domain 纯函数）；测试不得改全局状态。

### 3.3 测试设计依据

- 测试从 **04 测试矩阵 + 08 业务规格 + 07 约束 + OpenAPI** 推导，不按实现函数名组织。
- 测试子代理先写“需求→用例”追溯表（每条规范至少 1 正 1 反 1 边界），再写代码；验证子代理检查追溯表完整性。
- 错误/边界优先：非法输入、权限、并发、超限、外部失败、时区、空值、重复请求。

## 4. 边界测试目录（必须覆盖，按域选用）

| 类别 | 示例（至少） |
| --- | --- |
| HTTP 契约 | 2xx/4xx 状态码、problem 字段、Content-Type、201 Location/202 Retry-After、404/405 |
| 认证/会话 | 未登录 401、CSRF 403、Cookie 属性、session_version 失效、登录轮换 |
| 权限矩阵 | 4 角色 × 关键资源 × 越权/IDOR |
| 参数/限制 | 空、超长、非法枚举、分页边界、上传大小/MIME、名单 5MB/2000 行 |
| DB 约束 | 唯一/CHECK/FK/CASCADE/复合 FK/可空唯一/软删过滤 |
| 并发/幂等 | 同 key 重放、并发审批、归档并发、重复页回执、至少一次执行 |
| 状态机 | 非法迁移 409、终态、过期、重启后状态 |
| 时间/时区 | 周边界、00:00、跨年、Asia/Shanghai、固定 clock |
| 外部失败 | OJ 403/限流/超时/降级、插件断点、力扣降级 |
| 文件/导出 | RFC 6266、ETag/Range、409/410、CSV BOM、ZIP 结构、过期清理 |
| 运维 | migrate 空库/重复、healthz 200/503、SIGTERM 顺序、备份恢复 smoke |
| 性能 | 500 用户/20 万提交 P95、导出 10 万行、无 N+1 |

## 5. 空库自由度（数据库只减不增）

- 空库重建（ADR-016）：无旧数据、无兼容、无回滚承诺；不保留旧列/旧表/旧命名。
- **45 表/12 schema 是当前设计值，不是目标**：W0-05 评审允许**减表/减列/减约束/合并 schema**，不允许为“未来可能”加表。
- 禁止：历史表/审计分区/软删（iam.users 除外）/版本表/多租户/分库分表/事件表/outbox。
- W0-05 已砍列（45 表不变）：iam.users.email_enabled、ojdata.contest_calendar.raw、ojdata.platform_daily_stats.ac_submits/ac_count、ojdata.achievement_unlocks.first_unlocked_at、platform.idempotency_keys.response_body（→result_id）。
- 迁移：单目录全局递增编号 + 单 goose 版本表（不再 13 目录/13 版本表）。
- 仅在确有并发/审计/恢复需求时保留：session_version、binding_version、operation_logs、快照表。
- **已拍板（2026-12-07）：reporting schema 并入 ojdata**（12 schema，45 表不变，读白名单不变）；ADR-007/019 与 00/03/07 计数已同步。
- **2026-12-08 W0-05 减项**：删除 4 个冗余索引（iam.users.deleted_at / team.team_members.user_id / org.roster_entries.batch_id / ojdata.solved_problems.user_id），补 8 列 platform CHECK（约束 128→136、索引 132→128）。`ojdata.ranking_entries.week_score` 列**保留**（P1 待 W3 裁决，W0-05 不删）。

## 6. 验收与门禁

1. **W0-01**：评审本附录（复杂度预算/测试协议/空库自由）。
2. **W0-05**：schema 评审需给出“可减项”清单；只减不增。
3. **每个 W 出口**：实现完成 → 自检 → 独立测试子代理 → 独立验证子代理；测试通过才算完成。
4. **W1-B22/04 CI**：复杂度 AST 检查、testkit import 检查、测试位置检查。
5. **W7-01/02**：测试总攻由独立测试/验证子代理执行；实现者只修 bug，不签测试通过。
