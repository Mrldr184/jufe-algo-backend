# E · greenfield 终审问题清单

> 历史记录（2026-12-07 首轮终审）：其后的三份外部评审处理与决策更新见 [附录 F](./F-外部评审处理记录.md)；本文中的数字（103~134 人日、13 schema（后并入 ojdata 改为 12）、10 域）、ADR 范围（001~018）与任务编号为当时快照，勿作为现行依据。

> 审查对象：`docs/架构重构/` 00~08 + decisions/ADR-001~018 + README（2026-12-07 快照）；并抽查 `juxfe-algo-backend/` 源码与 `juxfe-algo-backend/docs/` 受控副本。
> 审查方式：独立只读（run_code 读文件/脚本核对/链接检查；未改他人文件、未 git 写、未连生产、未跑集成测试）。
> 范围：按 Lead 限时要求做最小终审——数字/结构/陈旧内容/清单/链接/横幅 + 10~15 条事实抽核；不覆盖 01/A/B/C/D 历史文档正文。
> 说明：本清单只报**确定**问题；无法独立复核的外部事实列入 §4，不算缺陷。

---

## §0 结论：**有条件通过**

greenfield 骨架整体自洽：00/05 估算一致且加总 = 103~134 人日；13 schema / 45 表在 00/03/05/06/07 一致且 07 逐表实数为 45；10 域命名一致；ADR-001~018 齐全；两仓文档相对链接 0 broken；06 覆盖 W0~W7 与 10 域且任务 ID 无重复；00~08 无 v1→v2/双轨/P0~P7/Redis/asynq/GORM/Kratos 残留（仅“去掉 X/不做 X”的否定语境）；旧文档与两仓 AGENTS 横幅齐全。

但有 **4 条 P0 必须在动工（W0 定稿/W1）前收口**，否则会出现“两个定稿互相矛盾”或“路线图依赖倒序、按 W2 出口验收必然无法通过”：

1. 插件授权有效期 **150 天（05）vs 90 天（08，且旧实现=90 天）**。
2. 插件授权码 + PKCE challenge **在 07 无任何落点**（08 的流程无表可存）。
3. **W2 依赖 W5 的 ADM**（教师邀请码读 system_configs、W2 审计写 operation_logs），且 ops 表迁移在 W2/W5 重复。
4. `POST /api/plugin/authorizations` **需要登录 Cookie，但它被规划在“公开、豁免 Cookie/CSRF、只认 Header Token”的 /api/plugin 前缀**下，路由/鉴权契约自相矛盾。

另有 8 条 P1（低成本修正）。修完 P0 且逐条消解 P1 后可判“通过”。

---

## §1 P0 必改（4 条）

### P0-1 插件授权有效期：05 写 150 天，08 写 90 天（旧实现也是 90 天）
- **位置**：`05-分阶段整合路线图.md:127`（W3d 插件：「150 天有效期」）；`08-业务规则与流程规格.md:140`（§2.8：「90 天有效」）；`00-契约与架构重构总纲.md:64/70`（未写 TTL）。
- **问题**：同一安全参数在两份“定稿”中差 60 天，且直接进入 W3d 验收与契约测试（token expires_at/expires 响应）。按 05 写测试与 08 反向，必有一份返工。
- **证据**：旧实现常量 `pluginDeviceTokenTTL = 90 * 24 * time.Hour`（`juxfe-algo-backend/app/user/internal/service/plugin_authorization.go:47`），与 08 一致；05 的 150 天无来源。
- **建议**：定稿为 **90 天**；改 `05:127`；在 07 或 08 写明「authorization/device token TTL=90d，risk_version 变更强制重授权」；06 `W3d-02` 验收补 TTL 断言。

### P0-2 插件授权码 + PKCE 在 07 无存储落点（08 流程无表可用）
- **位置**：`08-业务规则与流程规格.md:137-138`（授权码 + PKCE challenge → `POST /api/plugin/tokens` 用 code+verifier 换 device_token）；`07-数据库设计-v2.md:197`（`oj.plugin_authorizations` 仅 token_hash/scope/client/risk/expires/revoked/last_used，无授权码、challenge、verifier、consumed 字段）；`07:199` `plugin_sync_sessions` 也无；`05:127` W3d-02 只有任务无载体。
- **问题**：07 是“新库唯一 schema 依据”，但按 08 实现无法存一次性授权码与 PKCE 校验材料；W0-05「13 schema/45 表逐表评审」会卡住，或实现者被迫私加字段（违反 07 定稿）。
- **建议**（二选一）：① 在 `oj.plugin_authorizations` 增列 `code_hash`（唯一）、`code_challenge`、`code_consumed_at`、`code_expires_at`（短 TTL，如 10 分钟）；或 ② 新增第 46 张表需改 00/07/README 的 45 表口径并补 ADR。推荐 ①，同时补 08 的 TTL/一次性语义与 06 W3d-02 验收。

### P0-3 W2 依赖 W5 的 ADM（审计 Writer / 配置 Reader），且 ops 表迁移重复归属
- **位置**：`05-...:107-112`（W2 建 `ops/operation_logs、system_configs`；W2 ORG commit「审计同事务」）；`05:155`（ADM 在 **W5** 才实现 operation_logs/system_configs/审计 Writer/配置 Reader）；`03-...:86`（每个管理写操作调用 `platform/audit.Writer`（**ADM 实现**））、`03:217-219`；`08-...:102`（教师注册校验 `ops.system_configs` 邀请码哈希）；`06-...:69`（W2-01「ops 部分表」）与 `06:165`（W5-01 又列「culture/content/export/**ops** 表」）。
- **问题**：W2 出口要求「教师邀请码注册 + 认领/名单 commit 审计」，但提供 config.Reader/audit.Writer 的 ADM 域排在 W5；按 05/06 执行，W2 必然卡在“依赖未实现的域”。ops 表迁移同时被 W2、W5 认领，也会造成两处迁移冲突。
- **建议**：把「ops.operation_logs/system_configs 表 + platform/audit.Writer + platform/config.Reader 的最小实现」前移到 **W1 内核或 W2**（ADM 仅“后台审计/系统页 + 查询接口”留在 W5）；06 中 ops 迁移只保留一处，W5-01 删除 ops；05 §3 的 W2 出口与 03 §1.6 同步。

### P0-4 `POST /api/plugin/authorizations` 的鉴权分组自相矛盾
- **位置**：`00-...:118-121`（`/api/auth/` 与 `/api/plugin/` 挂**公开**处理器；「插件路径按精确前缀豁免 CSRF 与 Cookie 身份；只认 Header Token」；公开 handler 仅“登录/注册”可用 Session）；`08-...:137`（学生**登录后** POST /api/plugin/authorizations，创建授权码）；`08:241` 又把 authorizations 与 tokens/sync-sessions 一并列为「公开 plugin … Header Token」。
- **问题**：创建授权是“已登录用户的 Cookie+CSRF 写操作”，但被放在豁免 Cookie/CSRF 的插件前缀且归入“公开”资源；若按 00 实现，该端点无法识别用户且无 CSRF 保护；若按 08 让它读 Cookie，又与 00 的“插件只认 Header Token”冲突。契约测试（G4：私有路由必须过 Session+CSRF）也会失败。
- **建议**：把创建/撤销授权移到私有命名空间（如 `/api/plugin-authorizations` 或 `/api/users/me/plugin-authorizations`，Session+CSRF），`/api/plugin/*` 只保留 code 换 token、sync-sessions、pages、status（Header Token）。同步改 00 §3.3、08 §2.8/§4、03 §2.4 HTTP 清单、06 W3d/契约任务。

---

## §2 P1 应改（8 条）

1. **错误码/状态码字典与实际使用不对齐**：`00:175` 状态码表与错误码字典无 **426**、无 **ALREADY_EXISTS**；但 `08:98` 认领失败用 `409 ALREADY_EXISTS`、`06:129` W3d-04 要求 `426`（协议版本过旧）；08 中 409（班级重名/合并/团队满员）也无对应 code。建议补 426/ALREADY_EXISTS/CONFLICT 语义到 00 §5.3（或统一改用 FAILED_PRECONDITION），并让 06/08 引用同一字典，供契约测试断言。
2. **导出「人数上限/包格式」口径不闭合**：`08:193` 写「上限 200000 行/**101 人**」；旧实现行上限 200000 一致（`export_params.go:32`），但**人数上限是 300**（`export_params.go:34`），101 无来源且疑似笔误。另 `05:154/217`、`06:169`、`02:99` 都按「CSV/TXT/**ZIP**」描述（旧实现确为“逐成员 CSV/TXT 打包 Deflate ZIP”，`export.go:3/8/780`），而 `07:273` 的 `export.export_jobs.format CHECK (CSV,TXT)` 与 `08 §2.15` 均未定义“单文件 vs ZIP 容器”。建议：明确 `format`=内层文件格式、新增 `package_format/entries` 语义（或写明单用户=单文件、班级/团队/任务=ZIP），并统一人数上限（建议 300）与 08 数字。
3. **学号位数口径冲突**：`04:56` 要求 L1「认领匹配：**7/10 位归一**」；但 `07:106/159` 约束 `student_id ~ '^[0-9]{10}$'`，`08:96` 写「归一 **10 位**学号」，旧 7 位学号无法“归一到 10 位”。建议统一为只收 10 位（删除 7 位表述），或定义 7→10 的补位规则并同步 07 CHECK/08。
4. **ADM 的域归属表述矛盾**：`03:14` 把 ADM 列在「业务域（10）」内，`03:214` 又说「ADM … 不是业务域，是横切基础设施 + 运维适配层」；00 采用「10 域 + PLT」。建议统一为「9 业务域 + ADM 横切 + PLT」，或保留 10 域清单但在 03 §0 注明“ADM 计名不计层”，避免读者/CI 域清单困惑。
5. **ops 表迁移重复归属**：见 P0-3；`06:69`（W2-01）与 `06:165`（W5-01）两处都含 ops 表，建议只留 W2，W5-01 改为「ADM 查询/后台接口」。
6. **sync_state 状态机未收口**：`08:225` 写「IDLE→QUEUED→RUNNING→SUCCEEDED/FAILED→**IDLE?**」，带问号；`07:193` 状态枚举含 IDLE，但未定义成功/失败后是否回 IDLE（影响 05 W3c-03 验收与重抓守卫）。建议定稿为「job 终态后 sync_state 回 IDLE（记录 last_success/last_error）」并删问号。
7. **CI 门禁任务无明确落点**：00 §1.2/§7.3 与 05 §10 要求 PR 阶段「Redocly 0 error、oasdiff 无未批准 breaking、生成物 diff 0」，但 06 只在 `W0-03` 做脚本、`W1-B24` 做契约基座，**没有任务把 Redocly/oasdiff/codegen-diff 接进 CI 并在 PR 失败即红**；W7-01 才“全量绿”。建议 W0-09 或 W1-B22 增明确验收（PR 上故意改坏 spec/生成物应失败）；否则 00 的「契约门禁」在 W1~W6 实际不生效。
8. **附录 D 自身无历史横幅**：`README:29` 已标 D 为「v2 迁移方案终审（历史，已被 greenfield 取代）」，但 `附录/D-终审问题清单.md:10-16` 仍写「有条件通过」并给出针对旧 413/工时/成就方案的三条 P0（其中 413/工时结论对 greenfield 已失效）。建议在 D（及 A/B/C）文件头加一行「历史文档，结论已被 2026-12-07 greenfield 设计取代，勿执行」，防止被当成现行 checklist。
   （附注：`decisions/ADR-010-...:13` 仍写「**过渡期**可同时返回 X-RateLimit-*」，与全局「无过渡期」措辞冲突，建议改为「可同时返回（可选，非过渡承诺）」；该条不单列 P1。）

---

## §3 已核实项（抽样通过）

**数字与结构**
1. **W0~W7 估算**：`00:259-266` 与 `05:22-29`、`05:212-219` 完全一致（4~5 / 12~16 / 14~18 / 24~32 / 15~19 / 20~26 / 6~8 / 8~10），逐项加总低 **103**、高 **134**，与 00:268、05:31/220 的「103~134 人日（21~27 周）」一致。✔
2. **13 schema / 45 表**：`00:19/145-146`、`03:15/150`、`05:15`、`06:15`、`07:13-14` 均为 13 schema、45 表；按 07 §2 逐 schema 实数 = platform 2 + iam 1 + org 4 + team 3 + oj 7 + ojdata 7 + task 5 + culture 5 + content 5 + export 1 + ops 2 + reporting 3 = **45**（river 库表不计），与「不含 river 库表」口径一致。✔
3. **10 域 + PLT 命名**：脚本核对 00/03/05/06 均出现 IAM/ORG/TEAM/OJI/OJD/TASK/CUL/CNT/EXP/ADM（06/08 未出现 PLT 属正常，PLT 是内核不是业务域）；03/05 的域职责、表、前端映射与 07 schema 一致。✔
4. **ADR 引用**：decisions/ 实有 **ADR-001~018 共 18 个文件**；全目录引用到的 ADR 编号集合 = 001~018，无缺号/悬空引用。✔
5. **06 清单完整性**：W0(12)/W1-B(24)+W1-F(9)/W2(20)/W3a(6)/W3b(9)/W3c(10)/W3d(7)/W3e(7)/W4(13)/W5(14)/W6(7)/W7(10) = **148 个任务 ID，全部唯一、组内无断号**；覆盖 10 域（W2~W5）、前端（W1-F/W3e/W4/W5/W6）、测试（W7/W3b golden）、部署（W7-05/06）、docs（W0-10/W7-07）。✔
6. **08 覆盖 00 的 10 域**：权限矩阵 §0.1 含 IAM/ORG/TEAM/OJI/OJD/TASK/CUL/CNT/EXP/ADM 全部资源动作；§2 有 18 个业务流程（含 ADM 后台/审计/配置、PAN）；§1 指标目录 13 项；§3 状态机 9 类；§4 API 资源清单按域逐条列出。✔
7. **链接**：脚本解析 `docs/架构重构/**/*.md` 33 文件 **77** 条相对链接 = **0 broken**；`juxfe-algo-backend/docs/**/*.md` 51 文件 **163** 条相对链接 = **0 broken**。✔
8. **陈旧内容**：00~08 + decisions + README 全文扫描 `Redis/asynq/GORM/Kratos/proto/gRPC/v1→v2/双轨/P0~P7/回滚旧版本` 等词，命中全部为“去掉/不做/已作废”的否定或历史说明语境（如 00:15/74、02:3、ADR-003/005/006），无仍按旧方案执行的残留；04 无 Gate-T/P0~P7 旧编号（已改 L1~L6）。✔

**旧文档横幅与同步**
9. `docs/01-系统说明.md:1-3`、`docs/03-环境与运维.md:1-3`、`docs/调研-2026-12-05/15-....md:1-3` 均有「旧 v1/历史/已被取代」横幅并指向新 00/07；`juxfe-algo-backend/AGENTS.md:3`、`juxfe-algo-frontend/AGENTS.md:3` 均有 greenfield 横幅；`docs/README.md:3-5` 已改为 greenfield 导航。✔

**事实抽核（源码/官方，本轮实测）**
10. **River v0.45 与 Go 1.26**：官方 tag `v0.45.0` 存在，其 `go.mod` 为 `go 1.26.0 / toolchain go1.26.6` → 00:64、02:141「River v0.45 支持 Go 1.26」成立（最新 tag 已到 v0.51.2，锁 v0.45.x 是“旧但有效”，非错误）。✔
11. **Vite 8 / Node 22**：npm registry 实测 `vite@latest = 8.4.1`（含包体/engines），00:70「Vite 8」存在；Node 22 为 LTS 线（ADR-014），未见冲突。✔
12. **UUIDv7**：`google/uuid` v1.6+ 提供 `NewV7`（ADR-008），与 00:67、07:15 一致（沿已核实记录）。✔
13. **oapi-codegen std-http / sqlc pgx**：00:60/62、ADR-005/006 描述与已核实的官方能力一致，本轮未发现反例（外部页面抓取失败，见 §4）。✔（部分）
14. **旧实现事实**：插件 device token TTL=90 天（P0-1 证据）、导出人数上限 300/行上限 200000（P1-2 证据）、旧异步导出为逐成员 CSV/TXT 打包 ZIP（P1-2 证据）均经源码确认。✔
15. **45 表 与 06 W0-05 验收**：06:15 的「13 schema/45 表/约束/索引逐表评审」与 07 内容量匹配（07 每表均有列定义/索引/唯一约束）。✔

---

## §4 未完成 / 无法核实（不算缺陷）

1. **Zalando 规则号/级别**：官方 guidelines 页面抓取未返回可检索正文，本轮未能独立复核 rule 104/110/114/115/118/169/235/240/244/253 的编号与 MUST 级别（附录 D §4 亦标未完成；02 §4 已有核对表且方向未见反例）。未发现确定错误，故不入 P0/P1。
2. **Go 1.26/1.27 发布日历**：go.dev 抓取超时，未独立确认“2026-12 时 Go 1.26 仍受支持”；不影响文档自洽。
3. **oapi-codegen / sqlc / Redocly / oasdiff 本轮官网复核**：抓取返回空/超时，沿用 02 §4 与附录 D 的已核实记录，未发现矛盾。
4. **未跑实现验证**：项目处于 greenfield 设计阶段，W0 的 OpenAPI 骨架/迁移尚未产出，无法跑 Redocly/oasdiff/migrate/seed 或 `go test`；§3 的“已核实”仅指文档自洽与源码事实，不代表可发布。
5. **01/A/B/C/D 历史正文未逐条复核**（按任务范围只作历史文档，仅核对横幅与索引状态）。
6. **未核 `juxfe-algo-backend/docs/` 与本地 `docs/` 的逐字节同步**：仅做了 33 vs 51 文件与链接 0 broken 检查；两仓副本是否完全同版建议 W0-10 验收时用 `diff -r` 固化。

---

## §5 Lead 修复状态（2026-12-07 23:58 复核）

| 条目 | 状态 | 修复落点 |
| --- | --- | --- |
| P0-1 插件有效期 150 vs 90 | ✅ 已修 | 05 W3d 改为 90 天；08 §2.8 已确认为 90 天 |
| P0-2 授权码/PKCE 无存储 | ✅ 已修（保持 45 表） | 07 oj.plugin_authorizations 增 code_hash/claim_code_hash/challenge/challenge_method/code_expires_at/claimed_at/consumed_at/status；08 §2.8 流程重写；06 W3d-02 验收更新 |
| P0-3 W2 依赖 W5 ADM | ✅ 已修 | ops 表 + audit.Writer/config.Reader 前移 W1（05 W1 新增行、06 W1-B25）；W2/W5 迁移与 ADM 描述同步 |
| P0-4 插件授权鉴权分组 | ✅ 已修 | 创建/撤销改私有 `/api/plugin-authorizations`（Session+CSRF）；公开 `/api/plugin/*` 只留 claim/token/sync（Header Token）；00 §5.4、03 OJI HTTP、08 §2.8/§4、06 W3d 同步 |
| P1-1 错误码缺 426/ALREADY_EXISTS | ✅ 已修 | 00 §5.3 增加 ALREADY_EXISTS(409) 与 UPGRADE_REQUIRED(426)；08 认领引用 ALREADY_EXISTS |
| P1-2 导出人数/ZIP 口径 | ✅ 已修 | 08 §2.15 改为 200000 行 / 300 人；07 export_jobs 增 package_format(SINGLE_FILE,ZIP) 定义 |
| P1-3 7/10 位学号冲突 | ✅ 已修 | 04 L1 改为 10 位学号（7 位输入归一为 10 位后入库） |
| P1-4 ADM 业务域表述 | ✅ 已修 | 03 改为「10 个模块（9 业务域 + ADM 横切）」，§2 标题同步 |
| P1-5 ops 迁移重复 | ✅ 已修 | 06 W2-01/W5-01 移除 ops；ops 仅在 W1 |
| P1-6 sync_state 状态机问号 | ✅ 已修 | 08 §3 改为 job 终态后回 IDLE（保留 last_success/last_error） |
| P1-7 CI 门禁无落点 | ✅ 已修 | W0-09 增加 Redocly/oasdiff/生成物 diff 违约即红；新增 W1-B26 CI 契约门禁 |
| P1-8 附录 D 无历史横幅 | ✅ 已修 | D 加历史横幅；A/B/C 同时加历史横幅；E 为本轮终审 |
| 附：ADR-010「过渡期」措辞 | ✅ 已修 | 改为「可同时返回（可选，不承诺过渡期）」 |

## §6 剩余未完成

- Zalando 规则号/级别独立抓取复核仍未完成（外部页面不可用）；不影响当前 P0/P1 结论。
- W0 骨架代码尚未产出，因此 Redocly/oasdiff/migrate/seed/go test 未实跑；W0 出口必须实跑。
