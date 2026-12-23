# ADR-033：OJ 同步统一平台目录、总览读模型与按平台解绑

- 状态：已采纳
- 范围：OJI 绑定、插件授权、插件同步会话、统一同步总览与解绑命令

## 背景

同一条「某个平台是否已绑定、最近同步怎样」的事实一度由三处数据拼出来：服务端账号与 `oj.sync_states` / `oj.sync_jobs`、插件授权 `oj.plugin_authorizations`、插件同步运行 `oj.plugin_sync_runs`。前端为了拼出 `/me/oj` 的行，又复制了后端的绑定判定（账号优先、生效授权兜底），于是 AtCoder 纯插件授权、Luogu 历史账号加授权、过期或撤销授权分别走出不同外观；插件平台仍可被直接写入账号行形成半绑定，纯插件授权没有正规的解绑入口；平台渠道、用户名规则与插件配额在前后端多处各写一份。

## 选项

1. 在各调用方各自补齐判定（继续多套事实与映射），代价是每加一个平台或改一次规则要同步多处，继续出现「统计 bound 与页面不一致」。
2. 新增汇总表或缓存存「统一状态」，代价是迁移、双写与一致性维护，且撤销/过期边界仍需实时判定。
3. 保留现有表与写入方，后端只增加统一平台目录、统一派生规则与只读总览，把读时归一与解绑收进一个领域/用例。

## 决定

- 采用选项 3。新增纯包 `internal/ojcatalog`，作为六个平台的唯一目录（规范顺序、渠道 SERVER/PLUGIN、用户名规则、插件配额）。领域的 `ValidatePlatform` / `ValidateUsername` / `NormalizeUsername` / `ServerSyncEnabled` / `SyncModeFor` / `LimitsFor` 与插件平台校验都委托它；OJD 的平台枚举映射也从它派生。
- 新增只读总览 `GET /api/oj/sync-overview`（additive），一次返回规范顺序的六个平台统一视图：渠道、`bound`、`binding_state`、账号/授权摘要、归一后的同步摘要与失败信息、当前提交数、后端算好的 `actions`。读模型只读既有 `oj.*` 表，并在 OJD 增加消费者拥有的只读提交计数端口（`ojdata.submissions` 一条 GROUP BY），不新增表、列、索引或迁移。
- 「有效绑定」唯一定义为 `domain.EffectiveBound`：SERVER 渠道有 `platform_accounts` 行；PLUGIN 渠道有 `EffectiveAuthorizationStatus == ACTIVE` 的插件授权。插件渠道的历史账号行只作为 `LEGACY_ACCOUNT` / 历史账号展示，不再产生 bound。总览、`ListBoundPlatforms`（平台统计）共用它。
- 插件授权的 `effective_status`（ACTIVE / PENDING / EXPIRED / REVOKED）由服务端时钟派生并作为 `PluginAuthorization` 的必填响应字段；`Syncable`、令牌认证、会话授权与总览都用同一个纯函数。
- 新增统一按平台解绑 `DELETE /api/oj/bindings/{platform}`：单事务内取 `(user, platform)` advisory slot 锁、经既有 OJD `DataPurger` 清理事实数据、删除插件四表与同步状态/账号、提交后写一条 `oj.binding.unbind` 审计。旧 `DELETE /api/oj-accounts/{id}` 保留为同一事务 helper 的薄壳。`POST/PATCH /api/oj-accounts` 对 PLUGIN 渠道返回 422 且不落库；插件渠道唯一有效绑定是插件授权。
- 授权失效即同步失效：撤销授权在同一事务终止该授权的 ACTIVE 会话与 RUNNING 运行（`completion_reason=revoked`）；分页/状态会话鉴权在锁内重读所属授权并要求仍生效；总览对「RUNNING 但授权已不 live」的旧行在读取时投影为 FAILED（`revoked` / `expired`），不会悬挂进行中状态。
- 旧接口保留兼容：`GET /api/oj-accounts`、`GET /api/oj-accounts/{id}/sync-state`、`GET/POST /api/plugin-authorizations`、`DELETE /api/plugin-authorizations/{id}`、`/api/sync-jobs*` 的请求/响应语义与状态码不变；仅新增 `effective_status`、对插件渠道账号绑定返回 422、以及撤销时终止在途会话。

## 后果

- 页面与统计不再各自复制绑定规则；新增或调整平台能力只改 `ojcatalog`（跨语言呈现目录与契约枚举由测试对齐）。
- 插件渠道不再产生新的「有账号行却没有授权」的半绑定；历史行仍可读、可解绑、可由总览诚实显示为不可用。
- 纯插件授权的解绑与数据清理有了单一入口：清 OJD 数据只走新平台命令；`DELETE /api/plugin-authorizations/{id}` 只撤销一条授权，不删提交数据。
- 总览每次请求是常量条数的批量只读查询（无逐平台 N+1），`generated_at` 与所有过期判定使用注入时钟。
