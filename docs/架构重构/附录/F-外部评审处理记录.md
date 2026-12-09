# F · 外部评审处理记录（2026-12-07）

> 状态：记录（2026-12-07 起，含 2026-12-09 补充）。记录三份外部评审的逐条裁定、采纳/不采纳理由、独立发现与最终决策。
> 方法：只读核验（本人 + 5 个只读子代理），以 docs/架构重构/ 00~08 + ADR + 两仓源码为证据；报告存档于 .tmp/audit-2026-12-07/。
> 规则：与 00/03/05/06/07/08 冲突时以本文决策为准（本文是新决策记录）；历史文档 01/A/B/C/D 不改结论。

## 0. 三份评审来源

| # | 来源 | 内容 | 处理结论 |
| --- | --- | --- | --- |
| 1 | 外部 AI 评审 A | 4 条结构性隐患 + 10 条跨文档硬伤 + 5 项标杆建议 | 3 条真 P0、1 条高估；10 条中 1 条 P0；建议部分采纳 |
| 2 | 外部 AI 评审 B | 两仓源码审计 8 组业务/工程主张 + 6 大架构方向 + 10 项 W0 修正 | 源码事实基本成立；业务缺口补入 08/06；架构方向取最小子集 |
| 3 | 外部 AI 评审 C | 组合方案复核 5 个暗坑 | 1/3/5 成立；2 是实现细节；4 的章节引用有误 |

## 1. 第一份评审逐条裁定（A）

| 编号 | 主张 | 裁定 | 落点 |
| --- | --- | --- | --- |
| I.1 | 跨 Schema 读边界未定义 | 部分成立 P1：G1 只禁写，ADR-007 已定 reporting/allowlist；缺 allowlist 与门禁落点。不采纳 v_* 视图（ADR-019） | 03:252、ADR-019、07 §2、06 W1-B22 |
| I.2(a) | oj_progress 放 OJD 统计形成反向依赖 | 成立 P0 | 08 §1、03 §0/§2、06 W3c/W3e |
| I.2(b) | IAM/ORG 所有权残留 | 成立 P0；另补 IAMReader.GetUsersByStudentIDs | 03/07、06 W2-12/13/14 |
| I.2(c) | TASK 60s 缓存无失效 | 部分成立 P2：区分自身写与跨域 ingest，不采纳组合根回调 | 06 W4-06、00 §3.6 |
| I.3 | 删号事务混文件 IO | 成立 P0 | 08 §2.18、03 §1.2、06 W2-07 |
| I.4 | ctx tx 三陷阱 | 部分成立 P1（可重入）/P2（WithoutTx/超时） | 00 §3.2、03 §1.2、06 W1-B05/04 |
| II.1 | GET claim 写状态 | 成立 P1 → 改 POST /api/plugin/claims | 08 §2.8/§4、00 §5.4、脚本 |
| II.2 | W1 seed 阶段倒序 | 成立 P0 | 06 W1-B19、05 §1 |
| II.3 | 幂等双轨 | 部分成立 P2：统一 platform.idempotency_keys | 07 §3.10、08 §2.15 |
| II.4 | 删号 6/8 域、快照名 | 成立 P1：8 域 + reporting；author_name/actor_name 补列；platform.sessions 不逐行删 | 08 §2.18、07 §3/§4 |
| II.5 | ARCHIVED 统计未只读快照 | 部分成立 P1 | 08 §2.11、07 task_archives、06 W4-05 |
| II.6 | task_checks 双 FK | 成立 P2 → 复合 FK | 07 §3.7 |
| II.7 | 2xx 未定死 | 部分成立 P1 | 08 §2.2/2.4/2.7/2.9、00 §5.1 |
| II.8 | hash 列 NULL vs 空串 | 部分成立 P2 | 07 §1/§3.5 |
| II.9 | pair_key 冗余 | 部分成立 P2 | 07 §3.9 |
| II.10 | 仓库名/旧路径 | 部分成立 P2：juxfe 是本地目录名（不成立）；08 旧名成立 | 08 §1、02:50、03:14 |

## 2. 第二份评审裁定（B）

### 2.1 源码级 8 组

| 组 | 主张 | 裁定 | 落点 |
| --- | --- | --- | --- |
| A | 比赛站内榜/官方名次无归属 | 成立 P1：归 OJI（外部拉取+缓存；站内聚合经 OJD Reader；不新增表） | 03 §2.4、08 §2.16、06 W3c-11 |
| B | 洛谷 UID 解析无规格 | 部分成立 P2：**保留需求已删除**（洛谷只走插件） | 08 §2.6/§4、00 §2 |
| C | SpiderAudit/PlatformDetail 归属 | 部分成立 P1：同步进度归 OJI；统计详情归 OJD | 08 §1、03 §2.4/§2.5 |
| D | CoachOverview/v11Features | 部分成立 P2：CoachOverview 入 pages；成就规则入附录 G | 03 §4、08 §1.3、附录 G |
| E | 油猴脚本硬编码/旧端点 | 成立 P1：源码收编 packages/userscript；W3d 更新 | 06 W0-08/W3d-08、00 §8 |
| F | problem 纯包三域复用 | 部分成立 P2：提升 internal/ojkit（不叫 problem，避免与 RFC9457 冲突） | 00 §3.1、03 §0/§2、06 W3a-02 |
| G | bluemonday/excelize 依赖缺失 | 成立 P2：公告 Markdown（删 bluemonday）；excelize 进 00 §2 | 00 §2、07 content_md、08 §2.14 |
| H | W0 清场/Nginx 复用 | 部分成立 P1：清场项补入；Nginx W1 重写；boundary_test/ci 仅参考 | 06 W0-07/08/W1-B27 |

### 2.2 六大架构方向

| 方向 | 裁定 | 理由 |
| --- | --- | --- |
| 1 Go internal/modules 双层 | 部分采纳：域内 internal 下沉 + app 公开 + cmd/server 组合根；不做完整 modules/api 双层 | 编译器边界成立，但双层与 app 契约重复 |
| 2 v_* 视图 + 分域 sqlc | 视图不采纳；分域 sqlc 采纳（codegen 期） | ADR-007 已有 reporting 读；500 用户规模 Reader/ANY(ids) 足够 |
| 3 WithTx/JobCompleteTx | 部分采纳：可重入/AfterCommit/WithoutTx/删号文件移出；JobCompleteTx 可选 | 官方存在但非必需；默认业务表为准 + 幂等 |
| 4 strict-server/3.1 子集/契约硬伤 | 采纳 | 低成本；W0 实测 + 锁精确版本 |
| 5 FSD 四层/油猴收编 | 部分采纳：app/pages/features/shared + 核心 ESLint 规则；不引插件；脚本收编 | 多域页面需 pages 层；完整 FSD 过度 |
| 6 golangci 必选/make verify/AGENTS 重写 | 部分采纳：make verify 采纳；golangci 可选（depguard+forbidigo）；AGENTS W7 重写 | depguard 禁不了 time.Now；W0 重写丢运维知识 |

### 2.3 十项 W0 修正

1 比赛榜/官方名次：部分成立（已采纳，归 OJI）。2 洛谷 UID：部分成立（需求删除）。3 SpiderAudit/PlatformDetail：部分成立。4 CoachOverview/v11Features：部分成立。5 公告/依赖：部分成立（Markdown + excelize）。6 W0 清场：成立（补 cmd/roster-import、123.pgsql、wust-*、migrations/Makefile）。7 Nginx 重写：部分成立（W1-B27）。8 W0 编号/顺序：部分成立（05/06 统一；顺序 tag→入口替换→smoke→全量清场→复跑）。9 10 模块/12 schema：**错误**（原表述正确；“sessions 属 platform”已记录）。10 juxfe→jufe：**错误**（AGENTS.md 已说明本地目录约定）。

## 3. 第三份评审裁定（C）

| 暗坑 | 裁定 | 落点 |
| --- | --- | --- |
| 1 contest_matrix 若 OJD 调 OJI 端口会成环 | 成立 P1：归 OJI，严禁 OJD import OJI | 03 §2.4、08 §2.16、06 W3c-11 |
| 2 strict-server 与多模块装配未定义 | 成立 P2：每域 module.go 暴露 app 窄接口，cmd/server 组合结构体嵌入满足 StrictServerInterface | 03 §1.1、ADR-005 修订、06 W0-03 |
| 3 03:65 AfterCommit 作业投递 vs InsertTx | 成立 P1：删作业投递，统一 InsertTx；AfterCommit 只做非事务副作用 | 03 §1.2、00 §3.2、06 W1-B05 |
| 4 五处残留 | 部分成立：export 幂等/GET claim/articles 快照成立；“03 §4 写 features/<domain>/views”引用错（实为 00:195），按 D8 统一；sqlc 视图随不建视图作废 | 07/08/00/06 |
| 5 3.1 子集 + make verify 分级 | 采纳：W0-02 锁子集；make verify / verify-integration 两档 | 06 W0-02/09、ADR-014 |

## 4. 独立发现（三份评审未覆盖）

1. River 入队时机两处定稿矛盾：03:65「AfterCommit 作业投递」vs 00:132/08:131/ADR-004:13「InsertTx 同事务」——已按 D5 修正。
2. 删号域数 6 vs 8 矛盾（05:109/06:77/08:284/04:113 vs 08:215 实列 8 域）——已统一 8 域 + reporting。
3. IAMReader 缺 student_id→user_id 映射，ORG 名单 commit 会被迫跨 schema SELECT——已补 GetUsersByStudentIDs。
4. 02:50 仍写 7-10 位、03:14 仍写业务域（10）、platform 表 W1/W2 双归属——已修。
5. 07 §2 只读消费者矩阵与 ADR-007 白名单不一致——已改为「经 Reader；*=reporting 直读」。
6. 08 指标定义仍用旧表名 submit_logs/user_solved_problems/daily_stats、旧路径 app/ojdata——已全部改新名。

## 5. 最终决策（D1~D12）

见 00 §0/§3 与 03 §1。摘要：D1 域内 internal 下沉；D2 ADR-019 读白名单；D3 分域 sqlc；D4 可重入事务；D5 InsertTx；D6 DB-only Purger；D7 strict-server + 契约硬化；D8 app/pages/features/shared；D9 internal/ojkit；D10 组合根/停机；D11 站内榜归 OJI、删 UID 解析/改学号；D12 公告 Markdown + 成就目录。

## 6. 不采纳清单（含理由）

1. v_* 公开只读视图：新增第二套跨域契约面；与 ADR-007/03 的 app Reader 重复；500 用户规模不需要。
2. juxfe-algo-backend → jufe 改名：AGENTS.md 明确 juxfe 是本地目录名，GitHub 仓库才是 jufe-*。
3. golangci-lint 必选：与 PR≤5min/单人项目冲突；保留可选的最小 depguard+forbidigo。
4. depguard 禁 time.Now：技术错误（只查 import 前缀）；应 forbidigo/AST 边界测试。
5. 完整 FSD 四层：只取 app/pages/features/shared，不引入 boundaries 插件。
6. 强制 JobCompleteTx：官方存在但非必需；默认业务表为准 + 幂等，W0 实测后再决定是否启用。
7. W0-04 简单前置：真实顺序是 tag→入口替换→smoke→全量清场→复跑 smoke。

## 7. 遗留与未核实

- Zalando 规则号/级别仍未独立抓取复核（外部页面不可用）；不影响本轮结论。
- oapi-codegen 对 OpenAPI 3.1.2 的边缘特性需 W0 smoke 实测；失败退回 3.0.3 需新 ADR。
- 成就 48 条规则的阈值以旧 v11Features.ts 为 oracle 提取，见附录 G；实测旧实现 48 条（13 隐藏）、29 条只扫最近 1000 条、团队 2 条因数据恒 0 不可解锁；附录 C 的 A12/A14 计数偏低，以附录 G 为准。
- 比赛站内榜的平台差异（CF 题表 TTL 1m、AtCoder errgroup、NowCoder 无官方名次）来自旧实现审计，W3c-11 需 fake OJ 复核。

## 8. W0 交接评审处理（第三轮，B1~B10 / H1~H15 / S1~S15）

> 来源：只读子代理模拟「下一个执行 Agent」审查 22:17 快照；报告 .tmp/w0-doc-rework/HANDOFF-REVIEW.md。以下为 Lead 拍板与落点。

| 编号 | 问题 | Lead 决定 | 落点 |
| --- | --- | --- | --- |
| B1 | W0 无「新建骨架」任务 | 新增 W0-14 最小骨架（文件清单+职责），W1 在其上扩展 | 06 W0-14、05 W0 表、H §1.1/§12 |
| B2 | 45 表无 DDL，W0 无法评审 | 新增 W0-15 DDL 骨架；W0-05 签字对象=DDL+07 | 06 W0-15、07 §5、H §7 |
| B3 | userscript 只有 bundle、无源码 | W0-08 只保留 bundle+源码考古；找不到则 W3d-08 以 bundle 为 oracle 重写 | 06 W0-08/W3d-08、00 §6.8、H §10-25 |
| B4 | 版本矩阵缺失/00 不可改 | 新增 工具链版本.md 单一来源；W0-12 只维护它；00 §2 链接 | 00 §2、06 W0-12、ADR-014、工具链版本.md |
| B5 | H §11.2 任务数 113 vs 154 | 改为可复算命令（修复后 158），不写死；旧名检查写死范围 | H §11.2、06 W0-13、W0-ACCEPTANCE |
| B5-补 | 2026-12-09 删 W1-F09 后任务总数变化 | 期望值 158→**157**（复查即当前真值）；本条保留历史数字不改 | 06 W1 段备注、H §11.2 #3/#4 |
| B6 | docs 入 git 与 AGENTS 矛盾 | W0-10 只改入口指针段；删除「docs 不在 git」旧说法；全文重写仍 W7-07 | docs/README、根 AGENTS、backend AGENTS、06 W0-10 |
| B7 | goose 多目录共用版本表；W1 空库建齐早于各域迁移 | **改为单目录全局递增编号 + 单版本表**（比逐 schema 版本表更简单）；W1 只 platform/ops，全库 W5 后 | 07 §5、06 W1-B18、H §7 |
| B8 | W0-09 要业务门禁但依赖 W1 | 拆 W0-16 CI 骨架 / W0-17·W1-B28 门禁 | 06 W0-16/09b/W1-B28、H §8 |
| B9 | 6 个签字项无默认值 | 默认值表（module/npm/Argon2/env/3.1/48 成就），负责人可否决，不阻塞 W0-02 | H §11.1、06 W0-01 |
| B10 | 清场可能删新 Makefile/migrations | W0-07 改显式文件清单，禁止 rm -rf migrations | 06 W0-07、H §12 |
| H1 | TASK↔EXP 依赖环 | TASK 不依赖 EXP；导出由 EXP handler 读 TASK Reader | 03 §2.6/§3.1/依赖图 |
| H2 | Purger 构造顺序 | cmd/server 先建各域 Purger，最后构造 iam.DeleteService 注入；禁包级注册表 | 03 §1.7、06 W2-07、H §5 |
| H3 | 幂等 PK 与作用域不一致 | PK 改 (user_id, method, path, key_hash)；>64KB body 不缓存、重放 409 | 07 §3.1、00 §5.4 |
| H4 | claim 201 Location 指向私有资源 | 认领/教师注册 201 不带 Location（00 §5.1 例外） | 08 §2.2/§2.3、00 §5.1 |
| H5 | 创建接口未定 2xx | tasks/teams/articles/bulletins/OJ 账号 201+Location；教师注册 201 无 Location | 08 §2.6/§2.11/§2.12/§2.13/§2.14 |
| H6 | 文化状态机缺 DRAFT→PUBLISHED | 补 DRAFT→PUBLISHED（staff）、REJECTED→PENDING（重投） | 08 §3 |
| H7 | 成就路径 03/08 不一致 | 统一 GET /api/achievements | 08 §4、03 已一致 |
| H8 | ADR-013 仍写 views/composables | 原句加注 + 修订段以 app/pages/features/shared 为准 | ADR-013 |
| H9 | Node22 未收紧 | engines >=22.12 <23、packageManager、.nvmrc、node22 tsconfig | 06 W0-11、00 §2/§6.8 |
| H10 | Argon2/CSRF/token 哈希无规范 | Argon2id 64MiB/t=3/p=2；token SHA-256；CSRF 32B 随机存 session | ADR-017、00 §5.4、07 §3.5 |
| H11 | Nginx 精确 location 误伤 GET session | 用 map request_method 仅 POST 计入登录限流；限流表进 00/08 | 00 §3.6、08 §2.1、H §9 |
| H12 | PR L3 与 5 分钟冲突 | PR 不跑 L3；L3 全量 nightly | 00 §7.1/§7.3、04 §0/§6/§12 |
| H13 | 初始管理员三套创建 | seed 为唯一生产创建入口；serve 只校验至少一个 ADMIN | 06 W1-B19/W2-08、08 §2.3、H §6 |
| H14 | W0-02 未锁组件形状 | components 示例 + problem/Page 字段 + securitySchemes；逐组件签字 | 06 W0-02、H §4 |
| H15 | SESSION_SECRET 用途错 | 删除 SESSION_SECRET；Cookie 只含随机 token，不签名/加密；CSRF token 存 session | H §6、00 §5.4、ADR-001、07 §3.1 |
| S1 | e2e 12 vs E1~E13 | 改 13 | 04 §0/§6/§11 |
| S2 | 06 验收命令路径不可用 | 改 origin/main:、./bin/jufe-algo、npm exec redocly | 06 附录 |
| S3 | 测试库隔离三处不一致 | 每测试包一个 database（12 schema）、migrate once、TRUNCATE 限 schema | 00 §7.1、04 §4、H §7 |
| S4 | /healthz 无形状 | 200/503 JSON 形状写死；不另设 readyz | 08 §2.17 |
| S5 | Nginx problem 无 trace_id | 静态 problem 文件 + Go 日志 request_id 关联 | H §9 |
| S6 | Cookie 缺 Path/Domain/Max-Age/轮换 | 已补 ADR-001/00 §5.4 | ADR-001、00 §5.4 |
| S7 | sqlc 无 type overrides | H §3 补 uuid/timestamptz/jsonb/text[] overrides | H §3 |
| S8 | 生成前未 bundle | W0-03/H §3 加 redocly bundle | 06 W0-03、H §3 |
| S9 | W0-04 无 multipart | 加冒烟；不支持则手写 handler+ADR-005 修订 | 06 W0-04、H §4 |
| S10 | 缺 River driver/migrate 包 | 版本矩阵补 riverpgxv5/rivermigrate；W1-B21 写明 | 工具链版本、06 W1-B21 |
| S11 | JobCompleteTx 无承接 | W1-B21 评估（默认不启用），结论写 ADR-004 修订 | 06 W1-B21 |
| S12 | 00 §11 索引列数不一致 | 改为 3 列并补工具链版本 | 00 §11 |
| S13 | API 简写路径 | 08 §4 写全 heatmap/platforms/likes/favorites | 08 §4 |
| S14 | 插件页数/条数矛盾 | 按平台定死（洛谷 500 页×20=10000；QOJ 200 页×100=20000） | 08 §2.9 |
| S15 | 前端 proxy 仍 /v1 | W0-08 删除 rewrite，改 /api 直通 | 06 W0-08 |

## 10. 复杂度与测试独立化决策（本轮新增）

- 负责人要求：降低代码整体逻辑复杂度；避免测试耦合进业务代码；业务代码完成并自检后再派独立测试子代理写测试；测试测边界而非仅验证“按规范实现”；空库不受旧结构束缚。
- 落点：新增 [附录 I-复杂度预算与测试独立化.md](./I-复杂度预算与测试独立化.md)；同步 00 §1.1/§3.2/§4、04 §0/§12、05 §10、06 顶部与 W0-01/W1-B22/W7-01、07 §5、H §12、README/00 索引。
- 核心规则：函数 ≤60 行/圈复杂度 ≤10/嵌套 ≤3/参数 ≤5；禁通用 Repo/UoW/事件总线/反射路由/全局状态；测试由独立测试子代理从 04/08/OpenAPI/07 推导，独立验证子代理验收；testkit 只允许测试 import；W0-05 只减表不增表。
- 未做：没有修改任何代码；测试子代理/验证子代理在 W1 起按 W 执行。
- 复核提案裁决（2026-12-07）：采纳 TASK/OJD 缓存删除、前端成就删除、G1 只留 sqlc、幂等缩两处、单目录迁移、规范覆盖矩阵、真实中间件、golden 归测试代理；不采纳 AfterCommit→[]Effect、显式字段转发、砍表（只砍列）。明细见附录 I §2.1。

## 11. 本轮文档变更

README、00、02（R-15/工时）、03、04、05、06、07、08、ADR-001/005/007/013/014（追加修订段）、新增 ADR-019、附录 E 加历史横幅、新增附录 F/G/H；本地 docs/ 与 juxfe-algo-backend/docs/ 副本同步。
