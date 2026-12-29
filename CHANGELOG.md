# Changelog

> **路径说明（W0-07，2026-12-08）**：本文件是历史记录，下面各版本条目里的路径（`app/user`、
> `app/core_data`、`app/common`、`api/core|user`、`cmd/roster-import`、根 `openapi.yaml`、
> `third_party/` 等）描述的是 **greenfield 重构之前的旧布局**，这些文件已于 W0-07 删除
> （删除清单见 W0-07 清场记录，文件可从 tag `legacy-before-greenfield` 恢复）。
> 历史条目按原样保留、不回改；当前架构见 [docs/架构重构/README.md](./docs/架构重构/README.md)。

## 未发布（主页统计提交数据与排行榜我的名次）

主页统计卡可展示提交次数与较上期对比；排行榜可直接拿到当前登录用户在同一快照中的名次。

### 统计总览（OJD）

- **提交次数与上期对比**：`GET /api/users/{id}/statistics/overview` 新增必填 `submits`：`career` / `today` 为生涯与今日提交次数，`year` / `month` / `week` 各含 `submits`、`previous_submits`、`delta`、`delta_percent`（上期为 0 时为 `null`）、`direction`。生涯含力扣快照，窗口与上期不含力扣；与 AC 对比使用相同周期窗口与变化算法，既有 AC 字段、权限与上期语义不变。无迁移、无索引变更。

### 排行榜（OJD）

- **我的名次**：`GET /api/rankings` 的 `RankingsPage` 新增必填可空 `my_rank`（`RankingRow | null`），取当前登录用户在与 `items` 同一份响应快照中的完整榜单行；带 `cursor` 续页仍取游标钉住的快照，不随刷新跳变。教师、未激活 / 已删除 / 测试账号以及不在该 scope 成员集合中时为 `null`。`my_rank` 只按登录身份查询，不接收用户参数；既有 `self` 仍是本请求地址。旧客户端忽略新增字段，新后端无行时输出 `null`。

## 未发布（个人主页公开 OJ 账号）

用户主页要展示全部六个 OJ 当前可跳转的账号：插件平台（洛谷、QOJ、AtCoder）此前只有授权没有 handle。同步开始可带上当前登录的 OJ 账号，记录在插件授权上；用户详情公开投影在授权生效期间展示它，旧插件与既有接口保持兼容。

### OJ 绑定与同步（OJI，公开契约 + 迁移 00011）

- **同步开始上报 OJ 账号**：`POST /api/plugin/sync-sessions` 请求体新增可选 `account`（string，`maxLength` 64；洛谷 1..20 位数字 UID，QOJ / AtCoder 用户名）。缺省、`null`、空串不校验也不清空已记录值；授权尚未记录时与建会话同一事务写入首次上报值；同一账号重复上报幂等（QOJ / AtCoder 忽略大小写）；已记录不同账号返回 422 `UNPROCESSABLE` 且不覆盖、不建会话；格式非法返回 400 `INVALID_ARGUMENT`。分页、digest、响应体与状态机不变，旧插件不带该字段照常同步；更换已记录账号需先撤销或解除该平台授权再重新授权。
- **公开 OJ 账号投影**：`UserDetail.oj_accounts` 合并服务端绑定（`oj.platform_accounts` 的 SERVER 平台）与生效插件授权记录的 `account`（`ACTIVE` 且未过期未撤销、`account` 非空；每平台取代表授权，有效 ACTIVE 优先，否则取最新），按 `platform` 升序，每项仍只有 `platform` 与 `username`，无可见账号为 `[]`。待领取、过期、撤销、空 `account` 的授权以及 `platform_accounts` 的插件平台历史行不公开；撤销、过期、解绑、删号后下一次读取即消失。
- **迁移与兼容**：`00011_plugin_authorization_account.sql` 给 `oj.plugin_authorizations` 新增 `account`（默认空串，CHECK ≤64），可重入、无回填、不改表数量。旧 ACTIVE 授权无 `account` 不公开插件平台账号，也不影响同步，更新插件并完成一次同步后自动记录，无需重新授权；带 `account` 的 0.4.5 插件依赖支持该字段的后端（旧后端严格解码拒绝未知字段）。

## v3.14.1（清理过期的洛谷语言临时回填）

历史语言回填只曾在一段限期窗口内用于纠正旧插件造成的洛谷提交语言缺失；窗口已于 2026-12-21 00:00 结束，本次移除不再需要的临时机制：

- **同步写入**：插件页重同步仍只对真正新增的提交计数并写入上报语言；已有终态提交永不被改写，`UNKNOWN` 提交收到终态时仍只改正判题并补全原本为空的题名与语言。回填专用 SQL、仓库方法、平台目录标记、请求参数传递与部署配置项 `PLUGIN_LANGUAGE_BACKFILL_UNTIL` 全部删除；除 `UNKNOWN` 补空外，重同步不再改写既有提交的语言。
- **部署与文档**：环境变量示例、渲染脚本、配置读取与校验、错误码说明及架构文档不再包含该临时开关；生产旧 `.env` 中残留的键不再被读取或透传，无需手工编辑服务器配置。无数据库迁移。

## v3.14.0（OJ 同步总览统一与周报月报回归学生训练内容）
`/me/oj` 改为消费后端统一 OJ 同步总览：六平台同一条目呈现渠道、有效绑定与同步摘要，按平台解绑；周报 / 月报只保留学生训练相关段落，导出作业、操作日志与上游数据源健康仍由后台页面、接口与采集管线提供。

### OJ 绑定与同步（OJI）

- **统一总览**：新增 `GET /api/oj/sync-overview`，按规范顺序返回六个平台的渠道、有效绑定、绑定状态、账号与授权摘要（`PluginAuthorization` 新增必填 `effective_status`）、归一后的同步摘要、失败码与文案、提交数及可用动作；插件授权是插件平台唯一有效绑定，历史账号、已过期或已撤销授权如实标为不可用，`bound` 与平台统计口径一致。
- **按平台解绑**：新增 `DELETE /api/oj/bindings/{platform}`，同一事务清理该平台的服务端账号、插件授权/会话/运行、同步状态与提交数据并写审计；服务端与插件绑定共用这一命令。`POST/PATCH /api/oj-accounts` 对插件渠道返回 422，旧账号与授权接口保留兼容。
- **授权失效即同步失效**：撤销会同时终止该授权的进行中会话与运行；授权过期或撤销后，同步会话的页提交与状态查询一律拒绝。

### 周报 / 月报（ADM）

- **报告删去三段**：`export_activity`（导出作业）、`ops_actions`（操作日志分布）、`source_health`（上游数据源新鲜度）不再出现在 `GET /api/admin/period-reports` 的 `sections` 中，周报 30 段、月报 31 段；报告请求也不再读取导出作业、操作日志与数据源健康。`admin_classes`（行政班表现）、`elective_classes`（选课班表现）及其余学生训练段落、列与口径不变；导出作业、操作日志查询、数据源探测与后台「运维与系统」页保持可用。

## v3.13.1（质量修复）

修复周期报告、同步作业与列表分页的用户可见问题，权限边界不变。

### 周报 / 月报（ADM）

- **恢复报告三节**：`export_activity`（导出作业）、`ops_actions`（操作日志分布）、`source_health`（上游数据源新鲜度）回到 `sync_activity` 之后、原位置原内容输出，周报 33 段、月报 34 段；后台相关页面与接口不变。
- **班级表现**：`admin_classes`（行政班表现）与 `elective_classes`（选课班表现）在原位置相邻展示，各自只列当前进行中的对应类型班级，同一成员跨两类班仍分别计入。表格只保留班级、活跃率、去重 AC 题次三列；计算、排序与点评仍基于完整统计数据，两节空态与点评各按本类数据判断。

### 同步作业与后台用户可读性

- **同步作业分页（OJI）**：`GET /api/sync-jobs` 的 `next` 改为保留当前 `limit`、`status`、`user_id` / `user` 筛选并带 `cursor` 的完整请求 URL，末页为 `null`；用 `limit+1` 判断是否还有下一页。
- **真实姓名与用户名（OJI / IAM）**：`SyncJob` 新增必填 `username` / `name`（用户不存在或已删除时为空串）；列表经 IAM 读口一次批量解析，不逐行查询，详情与创建响应同样返回。
- **姓名 / 用户名筛选（OJI / IAM）**：`GET /api/sync-jobs` 新增 `user` 参数，按姓名或用户名不区分大小写包含匹配（`%` / `_` 按字面）；`user_id` 仍为精确 UUID 过滤，两者同时给出取交集；关键词超长、含控制字符或命中用户超过 200 个返回 400，无命中为空页；普通用户始终限定在自己的作业范围。
- **任务创建者姓名（TASK）**：`Task` 新增可选 `creator_name`（创建者姓名，账号不存在或暂不可解析时省略该字段，`creator_id` 保留）；创建、列表、详情、修改（旧任务归档 + 新建）与归档响应都返回。
- **系统配置修改者（ADM）**：`SystemConfigKey` 与 `SystemConfig` 新增可选 `updated_by_name` / `updated_by_username`，经 IAM 读口批量解析，不逐行查询；`updated_by` 为 `null`（系统写入）或账号不存在时两者为 `null`，`updated_by` 原字段保留。
- **操作日志用户姓名与筛选（ADM）**：`OperationLog` 新增可选 `target_name`，仅 `target_type=user` 时经 IAM 读口批量解析（优先姓名，姓名缺失回退用户名；未知/已删用户、其它目标类型与系统动作为 `null`），`actor_name` 快照与 `target_id` 结构不变。`GET /api/operation-logs` 新增 `actor` 参数，按操作者姓名或用户名不区分大小写包含匹配（`%` / `_` 按字面，最长 64 字符，命中用户超过 200 个返回 400，无命中为空页），与旧 `actor_id` 同时给出取交集；分页链接保留该筛选。

### 列表分页与契约

- **其它游标分页**：`GET /api/users` 补回此前丢失的 `next` 链接并用 `limit+1` 判断末页；`GET /api/submissions` 的 `first` / `self` / `next` 保留全部筛选并用 `limit+1` 判断末页；比赛与赛历列表也用 `limit+1` 判断末页。
- **班级目录分页（ORG）**：`GET /api/classes` 按契约实现 `limit` / `cursor`（默认 20、上限 100），按班级名称升序、id 升序做稳定 keyset 分页；`next` 保留 `type` / `status` / `limit` 并带 `cursor`，末页为 `null`，缺省仍只返回 `ACTIVE` 班级。名册导入/学生列表与班级成员列表的 `first` 不再携带当前游标。
- **游标页 `last` 语义（全后端）**：所有游标页对象的 `last` 保持必填字符串（不可为 null，不改为 nullable，兼容既有契约）。排行榜按快照总数与 rank 返回真实 `prev` / `next` / `last`；班级成员列表因成员 ID 全量排序后分页，也返回真实 `prev` / `last`。仅前向 keyset 的列表（同步作业、提交、比赛、赛历、用户、班级目录、名册、团队、任务、文化、内容、导出、操作日志等）无法回溯上一页/末页：`prev` 为 `null`，`last` 为空字符串 `""`（不能当 URL 使用，客户端沿 `next` 翻页），不再用 `first` / `self` / 当前页冒充。
- **列表 `limit` 校验统一**：`GET /api/contests`、`GET /api/submissions`、`GET /api/rankings` 以及使用共享分页参数的列表（用户、任务、内容、导出、操作日志、赛历等）对显式 `limit=0`、负数、超过上限统一返回 400 `INVALID_ARGUMENT`，不再静默回落默认值或夹取；只有缺省 `limit` 才取默认值。
- **满页续页判定**：提交、比赛、赛历列表均以 `limit+1` lookahead 判定 `next`，末页恰好满页时 `next=null`；新增 OJD 列表 limit 边界与赛历沿 `next` URL 翻页的真实 HTTP 回归测试。

## v3.13.0（主页六项统计与比赛全站筛选）

主页需要一次拿到六项个人数据和上期对比；比赛页需要查看全站比赛并按名称、时间、是否参加筛选。

- **主页个人统计总览（OJD）**：新增 `GET /api/users/{id}/statistics/overview`（本人或 staff 可读），返回 `career_ac_submits`、`career_solved_problems`、`today_ac_submits`，以及 `year` / `month` / `week` 各含 `ac_submits`、`previous_ac_submits`、`delta`、`delta_percent`（上期为 0 时为 `null`）与 `direction`。生涯含力扣快照，今日 / 本年 / 本月 / 本周及上期对比按 Asia/Shanghai 自然周期统计提交流水，不含力扣；`availability` 显式声明。
- **比赛列表范围与筛选（OJD）**：`GET /api/contests` 新增 `scope`（缺省 `MINE` 兼容旧行为；`ALL` 查看全站比赛，`rank` / `ac_count` 只返回当前登录用户自己的成绩，`user_id` 只能省略或为本人）、`q`（名称大小写不敏感模糊搜索，`%` 与 `_` 按字面匹配）、`from` / `to`（`start_at` 闭区间，RFC 3339）与 `joined=true`（仅 `scope=ALL` 下只看参加过的比赛）。游标升级为 v3 并校验筛选条件指纹，续页与 `self` / `first` / `next` 链接保留新参数；非法参数返回 400。
- **契约与文档**：OpenAPI 新增个人统计总览与相关枚举，比赛列表补充参数与说明；生成物随契约重生成，文档同步口径。

## 未发布（插件同步自愈与 AtCoder 插件化、牛客判题与断点修正、报告名单收敛、同步日志补全）

AtCoder 改为浏览器插件同步；插件会话到终态或过期后重放不再续期或下发可用令牌，评测中的插件提交可在重同步时改正；牛客补齐运行错误与评测中状态并一次性自动补全存量历史；周报 / 月报只列上榜前 10、零活跃名单改为匿名的最久未提交前 10；同步作业日志与后台排查信息补齐。

- **AtCoder 改走插件同步（OJI，迁移 00010）**：`PluginPlatform` 扩为 `LUOGU` / `QOJ` / `ATCODER`，AtCoder 的插件授权、同步会话与分页写入口可用；`ServerFetchers` 移除 AtCoder，`ServerSourceProbes` 清空，AtCoder 不再是服务端抓取平台。限额定为每页 ≤100、最多 2000 页 / 200000 条。迁移 00010 重建 `plugin_authorizations` 平台 CHECK 加入 `ATCODER`，把未完成的 ATCODER 服务端作业置 `FAILED`（`SYNC_MODE_PLUGIN`），删除 ATCODER `platform_accounts`（级联 `sync_states`）与 `source_health` 行；旧 `ojdata` 事实保留。**旧 AtCoder 绑定用户需在 AtCoder 页面按插件重新授权**；AtCoder 官方赛历抓取保留。生成物已随契约重生成。
- **插件会话终态重放不再续期（OJI，公开契约）**：`POST /api/plugin/sync-sessions` 的 `PluginSyncSession` 新增必填 `status`（`ACTIVE` / `DONE` / `TERMINATED`）。同一 `request_id` 命中的会话已是终态或已过期（过期 `ACTIVE` 投影为 `TERMINATED`）时返回 200 只带当前状态，`session_token` 为空串，不轮换 token、不续期、不新增运行记录；`ACTIVE` 且未过期时保持原轮换与续期。`PluginPlatform` 枚举与相关描述同步加入 `ATCODER` 与限额。
- **插件提交 UNKNOWN→终态改正（OJD）**：插件重同步带回终态时，只把仍为 `UNKNOWN` 的既有提交改正为终态，并在原题名 / 语言为空时补空；终态不覆盖，重放不重复计数。
- **牛客判题与断点（OJD）**：「浮点错误」「段错误」「执行出错」归为 `RUNTIME_ERROR`；「VOJ网络请求失败」与 `Compiling…` 按评测中处理（先落 `UNKNOWN`，断点不越过）；`Compiling` 开头的编译阶段不误判为 `COMPILE_ERROR`。
- **迁移 00009 存量牛客自动补全（OJI，纯 DML）**：现存 1..20 位纯数字用户名的 `SERVER` 牛客绑定一次性置 `pending_full_sync=true`、清空 `checkpoint` / `next_retry_at` / `needs_rebind` 并 bump `binding_version`（防在途旧任务清标记）；下一次周期扫描从第 1 页补齐历史。非数字旧昵称不动。全量补齐成功后再次执行会再次命中并重臂一轮全量同步（不丢数据，生产不要随意重跑）。迁移 00010 同样只用于升级时清理旧绑定的 ATCODER 服务端行，上线后重跑会删掉新建的 ATCODER 绑定行，生产不要随意重跑。
- **周报 / 月报名单收敛（ADM + OJD）**：`ReportRanking` 读取 `student_id`。`members` 只列周期榜上榜前 10（保留姓名）；`ranking_movement` 仍列上升与新上榜 Top 10（可带姓名）；`inactive_members` 改为只列最久未提交前 10，列为学号、行政班、最近一次提交，不出现姓名 / 用户名，学号为空时单元格为空（页面显示「—」），排序为从未提交优先、再按最近提交升序、学号、用户 id；对应点评文案改为「先列最久未提交的」。通用 `TABLE` 段落协议不变。
- **同步作业日志补齐排查上下文（OJI，仅日志）**：作业与平台日志统一带 `job_id`、`user_id`、`platform`（全平台作业记 `ALL`）、`kind`、`fetched`；失败另带 `error_code`、`permanent` 与可空 `next_retry_at`；作业失败带 `ok` / `failed`，作业成功带 `platforms`；入队与补投也记 `job_id` / `user_id` / `platform` / `kind`。不记绑定用户名、token、cookie、响应体。

## 未发布（班级目录对登录用户开放）

排行榜新增公开的班级总览，需要列出当前在用班级；`GET /api/classes` 从仅 staff 可读改为所有登录用户可读，班级详情、成员名册与写操作不变。

- **权限（ORG，AUTHZ）**：`GET /api/classes` 改走 `classes.read`，学生、助教、教师、管理员均可读公开的班级列表；`GET /api/classes/{id}` 与 `GET /api/classes/{id}/members` 仍走 `classes.read_staff`（学生 403），`POST` / `PATCH` / `DELETE /api/classes` 与 `POST /api/class-merges` 仍仅管理员。未登录仍 401；列表只返回班级元数据，不含成员明细或学号。
- **契约（追加说明，无字段变化）**：`getClasses` 说明同步为任意登录用户可读公开列表，详情与成员仍仅 staff。

## 未发布（任务成员进度返回学号）

教师端成员进度需要展示学号。`GET /api/tasks/{id}/progress` 对 staff 返回成员学号，其他调用保持 `null`。

- **契约（TASK，追加向后兼容字段）**：`TaskProgressMember` 新增可选 `student_id`（10 位字符串或 `null`）。仅 staff（助教、教师、管理员）调用返回学号，其他调用（含学生成员本人）恒为 `null`；账号已删或未绑定学号为 `null`。归档任务按当前账号补学号，不改归档快照与 `algorithm_version`。
- **权限与边界**：进度可见范围不变（创建者、staff 与该任务成员）；不返回邮箱，其它接口不变。

## 未发布（助教布置任务与管理员同权）

助教此前只能给本人选课班建任务、判分、导出统计，跨班一律 403；助教代管多个班时，这条限制让「布置了却查不了」变成常态。

- **权限（AUTHZ，08 §0.1）**：`task.create_class`、`task.create_team`、`task.manual_check`、`task.stats_export` 对 ASSISTANT 放开全量，与 ADMIN 一致；删除/归档仍限创建者本人（`task.update_archive` 不变）。用户、名单、班级、系统配置等后台权限不变。
- **实现**：TASK 域删掉「助教本人选课班」的范围谓词与逐目标的 ORG 反查，建任务时不再按角色分支。
- **测试**：权限矩阵测试改为直接解析 `08 §0.1` 表格比对策略表，不再维护第三份手抄矩阵；此后调整权限只改 `policy.go` 与 08。

## 未发布（排行榜翻页钉住快照）

排行榜每 60 秒重建快照，而游标只记名次、每次翻页都重新读「最新快照」：刷新正好落在页边界时，同一页会跳名次或重复名次。

- **游标钉住快照（OJD，08 §2.10，ADR-032）**：`cursor` 改为编码 `snapshot_id + 已返回的最后一名 rank`（仍是不透明串，24h 内可解码）；带游标的翻页只读同一个快照，刷新不再改变窗口，名次不跳不重。无游标取最新未过期快照（缺失时同步重建一次）；快照已被清理或与 scope/period 不匹配返回 **400**，绝不回落最新快照。
- **分页链接**：每页返回 `first` / `self` / `prev`（首页 null）/ `next`（末页 null）/ `last`（末页链接；单页时即首页）。`last` 用快照条目数算偏移，不暴露 total。契约形状不变（`cursor` 仍是不透明串），无迁移、无生成物变更。

## 未发布（异号换绑清理旧平台事实）

换绑到另一个 OJ 账号后，旧账号的提交与比赛数据仍留在本站，两个账号的战绩混在一起；只有解绑才清。

- **异号换绑清 3 类事实（OJI，08 §2.6-2）**：`PATCH /api/oj-accounts/{id}` 在 handle 变成另一个账号时，与解绑同口径在同一事务里删除该平台 OJD 的 submissions / platform_snapshots / contest_participations，随后换 handle、binding_version+1、pending_full_sync+BIND。换回**同一个 handle** 只重新全量同步、不动事实；handle 精确比较，大小写不同视为不同账号。
- **审计与失败语义**：审计 action 不变，detail 增加 `deleted_submissions`（与解绑同名）；插件授权 / 会话 / 页回执不动。purge 或入队失败整体回滚，不会出现「数据清了、绑定没换」。无迁移、无契约变更。

## 未发布（评测中提交判完即改正）

评测中的提交以 `UNKNOWN` 入库后不会再有变化：增量断点按整批最大提交号推进，越过了还在评测的行；ingest 又是首次写入优先（`ON CONFLICT DO NOTHING`）。结果这条提交一直显示「—」，AC 与已解决永远不计入。

- **断点不越过未完成行（OJI，08 §2.7-2）**：`TESTING` / 评测中 / verdict 为空的行照常立即入库为 `UNKNOWN`（用户立刻能看到这条提交，AC 与已解决暂不计入），但增量 checkpoint 只覆盖本轮已判定的行、严格停在最早一条未完成行之下；整批评测中不回退，下一轮从断点之后重抓。`last_fetched_count` = 本轮入库行数（含评测中）。
- **判完条件 upsert 改正（OJD）**：对同一 `(user, platform, external_submit_id)` 只在旧值为 `UNKNOWN` 且新值为终态时更新判定，终态行永不被覆盖；重放幂等、不新增重复行。无迁移、无契约变更。

## 未发布（分平台统计给出近 24h 增量）

力扣没有提交流水，只有官方生涯汇总（快照）——前端要在「我的提交」页标出「近 24h +K」，而 `/platforms` 只给当前值，没有可比的基线。

- **分平台统计新增近 24h 增量（OJD，08 §2.10）**：`GET /api/users/{id}/statistics/platforms` 每行新增 `previous_observed_at` / `previous_solved` / `delta_24h` 三个可选字段。基线取「观测时间不晚于现在 − 24h」的快照：观测时间与生涯已解决题数两列都按 max 取（与 `v_platform_totals` 同口径），`delta_24h = solved − previous_solved`，因此不会为负。没有基线、平台未绑定或不是快照平台时三者都是 `null`（不是 `0`；`0` 只表示有基线但没有变化）。
- **契约（追加，向后兼容）**：三个字段在 `PlatformStatistics` 里可选且允许显式 `null`，老客户端忽略即可；无迁移、无破坏性变更、无新索引。

## 未发布（油猴脚本响应声明 UTF-8）

Safari 中文环境下，从 `/userscript/` 装脚本的人看到的元信息与中文界面全乱码：脚本文件本身是 UTF-8，但 Nginx 回的是不带 charset 的 `application/javascript`，浏览器按 GBK 猜编码。

- **Fixed（部署）**：Nginx 模板的 `location /userscript/` 增加 `charset utf-8;`，`*.user.js` 与 `*.meta.js` 的响应带 `charset=utf-8`。只改模板，随下次发布渲染生效；无迁移、无契约变更、不手改服务器。

## 未发布（数据源停更探测按周期执行）

上游镜像停更（探测恒返回 `200 + []`）时，线上 `oj.source_health` 一直停在 `unknown`、`checked_at` 一个多小时没动：探测只在服务端抓取管线里触发，而一次「成功但 0 条」的抓取会把账号移出 6h 到期集合，探测跟着退化成每 6h 一次，连续空计数永远到不了阈值；探测失败也从不计数，镜像长期不可达时闸门永远不会升级。

- **探测跟着周期扫描跑（OJI，08 §2.7-8）**：每小时 `oji-sync-scan` 先推一轮全部接线平台的上游新鲜度，再建到期作业；探测失败不跳过建单，两件事各自上抛错误。抓取前的那次探测保留（命中 1h 节流缓存时不发请求），外部请求频率不变。
- **扫描轮不受节流钳制、随启动立即执行（OJI）**：River 的周期调度只在内存（标准 pilot 不持久化 next_run_at），重启后首个调度时刻是「启动 +1h」，扫描因此加 `RunOnStart`——部署/重启后立即扫一轮，之后每小时。扫描轮改成每轮必探（作业轮仍守 1h 节流）：此前两条入口共用 1h 节流、扫描周期也是 1h，只要上一轮探测比本轮调度晚几秒，整轮就被跳过，节拍退化成 2h。探测接线为空时记 WARN，不再静默。
- **失败也计数、也判停更**：`oj.source_health` 新增 `consecutive_failed`，探测成功（有数据或空窗口）即清零，连续失败达阈值（默认 3）判 `stale`；单次超时仍只记 `unknown`、不阻塞同步。**任何路径（成功/空/失败）都写 `checked_at`**，停更理由带「上次有数据：<时间>」。
- **可观测**：日志能区分「没跑」（无 probe 行 / `not due` / `not wired`）、「跑了但空」、「跑了但失败」，每轮扫描另记一行计数；后台健康接口 `sources` 的 `checked_at` / `last_error` 即「最近一次探测时间」与停更理由。
- **迁移 00008**：`oj.source_health` 加 `consecutive_failed`（`db/schema/oj.sql` 同步）。契约无变更（`sources` 字段不变），老客户端不受影响。

## 未发布（同步失败分类与坏绑定退避）

同步失败此前靠错误文案子串猜原因：力扣的风控半响应（200 + profile null + errors 空）带「profile not found」被判成「账号不存在」，而真正的 `user does not exist` 反而落进「抓取失败」；从未成功过的绑定还每小时被扫描重新建单（≈24 条/天/人）。

- **失败分类改为结构化（OJI，08 §2.7-5）**：fetcher 在失败点返回带类别的 `fetch.FetchError`（账号不存在 / 数据不可用 / 403·登录页 / 限流 / 网络 / 解析），worker 只按类别映射稳定 `error_code`，**不再解析错误文案**。力扣区分 `errors[0]=user does not exist`（`FETCH_HANDLE_NOT_FOUND`）与 200 + profile null + errors 空的风控半响应（新 `FETCH_DATA_UNAVAILABLE`）；牛客的登录/权限页 → `FETCH_FORBIDDEN`，页面解析失败 → `FETCH_PARSE_FAILED`，连接失败 → 新 `FETCH_NETWORK`；CodeForces 只认「400 + `User with handle ... not found`」，裸 404/其它状态一律按平台不可用。`error_message` 仍是本仓固定中文提示（不含上游原文）。
- **坏绑定按指数退避重试（OJI）**：失败后写 `oj.sync_states.next_retry_at = now + 1h/2h/4h/8h/16h/24h（上限）`，周期扫描只选退避已到期的绑定；成功即清零（`consecutive_failure=0`、`next_retry_at=NULL`）。**永久错误**（平台账号不存在、绑定格式非法）置 `needs_rebind=true` 并停掉定时重试，等用户换绑/重绑；BIND/MANUAL/REBUILD 作业直接入队，首次全量抓取语义不变。
- **迁移 00007 + 契约（向后兼容）**：`oj.sync_states` 新增 `next_retry_at`、`needs_rebind`（`db/schema/oj.sql` 同步）；`SyncState` 新增 `needs_rebind`（服务端恒返回），`SyncJob.error_code` 在契约里补成稳定枚举（取值只增不减，原有字符串仍合法）。
- **文档**：08 §2.7-5 与附录 G（隐藏 13 / 前端 14 的口径）同步。

## 未发布（班级列表返回成员数）

后台班级列表的「成员数」此前恒为 0：契约的 `Class.member_count` 是可选项，列表/详情查询没有聚合，字段被 `omitempty` 省略，前端只能显示兜底值。

- **班级成员数（ORG，08 §2.5）**：`GET /api/classes`、`GET /api/classes/{id}`、`POST /api/classes`、`PATCH /api/classes` 的 `member_count` 改由 `org.students` 按班级列现算（ADMIN 班按 `admin_class_id`、ELECTIVE 班按 `elective_class_id`），未认领的名单学生与离校/毕业学生都计入；空班显式返回 `0`，不再省略该字段。契约字段仍为可选、无破坏性变更。
- **归档守卫不变（ORG）**：`DELETE /api/classes/{id}` 仍按 `org.students` 与 `org.memberships` 两类引用独立校验，有任一引用 409；只有未认领名单学生时同样拒绝归档。

## 未发布（自主注册不再强制改密）

学生认领、教师邀请码注册的密码是本人设置的，此前却被当成机器下发的临时密码，第一次登录必被 403 挡住。现在建号即视为本人设置，登录后直接可用。

- **Fixed（IAM）**：学生认领 / 教师邀请码注册在 `iam.users` 写入 `password_changed_at=now()`，登录响应与 `GET /api/auth/session` 的 `must_change_password` 为 `false`。seed 初始管理员与管理员重置的临时密码仍为 `NULL`，首次登录仍必须改密；历史账号不回填，最多再被要求改密一次。无迁移、无契约变更。

## 未发布（OJ 解绑/换绑与插件授权审计）

解绑一直是硬删（防止换绑刷题量），但删了什么、谁删的此前在后台审计里查不到。现在四个 OJ 写操作各留一条审计。

- **解绑/换绑审计（OJI）**：事务提交后写 `ops.operation_logs`——`oj.binding.unbind`（detail：平台、handle、删掉的 submissions 行数、删掉的插件授权条数）与 `oj.binding.rebind`（平台、旧 handle → 新 handle）。删除语义不变（仍硬删、不做软删），只是可追溯。
- **插件授权审计（OJI）**：`oj.plugin.authorization.create`（authorization id、平台、状态、code/expires 过期时间）与 `oj.plugin.authorization.revoke`（authorization id、平台、状态）。审计只记 id/平台/状态/计数，不含 claim_code、code 与 token。
- **失败不写**：事务回滚或授权 404 的失败路径不落审计；审计写失败只告警，不回滚业务（ADR-009）。

## 未发布（AtCoder 数据源健康闸门）

第三方 AtCoder 镜像停更时，同步照常返回 0 条、仍写 `last_success_at`，页面显示「刚刚同步」而实际全站 AtCoder 数据停在两天前。现在「源停更」是显式降级，不再冒充成功。

- **上游新鲜度探测（OJI，08 §2.7-8）**：每轮抓取前先探平台的全局最新窗口（AtCoder 用镜像的匿名接口 `v3/from/<now-2h>`，与用户/绑定无关），把「上游还在不在更新」独立成平台级状态落库：`status` ok/stale/unknown、`last_upstream_at`、`checked_at`、`consecutive_empty`、`last_error`。连续 3 次空窗口，或最新数据滞后超过 6h，判 stale；两次探测至少间隔 1h 且进程内串行，同步轮次与用户数不会放大外部请求。
- **stale 不再记成功**：该平台本轮作业 FAILED（`error_code=SOURCE_STALE`），`sync_states.last_error` 提示「上游数据源已停更」，checkpoint 与 `last_success_at` 都不动；源恢复后自动回到 ok。状态变化（含恢复）只 WARN 一次，不刷屏。
- **迁移 00006**：新增 `oj.source_health`（`platform` 主键 + 上述五列），`db/schema/oj.sql` 同步；`migrations/README.md` 与 07 / 08 文档同步。
- **契约（追加，向后兼容）**：`GET /api/admin/system/health` 新增 `sources`（每平台一条上游新鲜度；任一平台 stale 时 `status=degraded`），字段可选、老客户端忽略即可；`/healthz` 的 body 仍是原五个字段、语义不变（探针与部署脚本不受影响）。

## 未发布（后台运维页系统健康接口）

后台「运维与系统」页此前读 `/healthz`，生产 Nginx 对非本机一律 404，远端管理员看不到服务状态。

- **新增 `GET /api/admin/system/health`（ADM，仅 ADMIN）**：响应与 `/healthz` 同形（`status` / `db` / `migration{version,ok}` / `river{queued}` / `version`，两处共用同一份采集实现），但**恒 200**、降级写在 body——私有契约的失败响应必须是 problem+json，503 会把页面要展示的字段带走。权限走新动作 `admin.system_health`（08 §0.1），其它角色 403、未登录 401；只读、幂等、无副作用（不写审计）。
- **`/healthz` 不变**：仍不进私有契约、无鉴权、只允许本机/内网（Nginx 模板的 `$healthz_allowed` 与精确 `location = /healthz` 原样保留），继续给探针与部署脚本用；后台页面改读上面的鉴权接口。
## 未发布（私信接口弃用 + 文化图片孤儿清理）

私信整块下线，接口以「弃用」过渡保留一个版本；文化图片补一个周期清理作业，磁盘不再只增不减。

- **私信接口弃用（CNT，过渡保留）**：`/api/conversations` 的 5 个 operation（会话列表/创建、标已读、读消息、发消息）全部标 `deprecated: true`，路径、2xx、handler 与 `content.conversations` / `content.messages` 表不动，行为不变（pair 唯一、仅双方可读写、已读条件更新）；下一版本随前端协同删除。`GET /api/content/unread-counts` 未弃用，但前端已无调用方。
- **文化图片孤儿清理（CUL，ADR-031）**：新增周期作业回收孤儿素材——同时满足「早于宽限期（默认 24h）」与「没有任何文章封面（含 ARCHIVED）且没有任何荣誉证书引用」才删。候选查询 `FOR UPDATE` 锁行、删除语句内再判一次引用（双重复查，被引用的行永不删）；单批 200 行、每批一个事务、单次最多 50 批；行提交后 best-effort 删文件（`imagestore.Remove` 幂等，失败下一轮重试，事务内零文件 IO）。默认每 12h 一轮、开机启用、dry-run 关闭，首轮在启动后一个周期；`CULTURE_ASSET_GC_ENABLED` / `_DRY_RUN` / `_INTERVAL`（1h..24h）/ `_GRACE`（0..720h）/ `_BATCH`（1..1000）可覆盖。0 迁移、无新增索引。
## 未发布（文化硬删除 + 名单单条新增 + 记住我 + 消息中心下线）

文化文章删除不再只是归档；后台加一个人不必再做 Excel；登录可选「记住我」；群发（消息中心）接口弃用并过渡保留一个版本。

- **文化文章改硬删除（CUL，语义变更）**：`DELETE /api/culture/articles/{id}` 从「PUBLISHED→ARCHIVED」改为物理删除——`likes` / `favorites` 由外键级联，荣誉墙条目保留并同事务把 `honors.article_id` 置 NULL，封面资产在已无任何引用时事务提交后 best-effort 删除元数据与磁盘文件。新增 query `confirm_title`（契约层声明为**可选**以免引入新的必填参数；**服务端强制**：缺失或去首尾空白后与标题不一致一律 422 且不删行），**鉴权先于标题比对**；作者本人或 staff 可删、**任何状态可删**、重复删/不存在 404（不做 204 幂等）、不再声明 409。ARCHIVED 成为历史状态，列表契约注明「不再产生该状态」。
- **名单支持单条新增（ORG，仅 ADMIN）**：`POST /api/roster-students` 写一行名单（学号 10 位原样校验；两个班级列可各自为空但不能同时为空；班级须存在、ACTIVE 且类型匹配；学号已存在 409、**不做 upsert**），**不建账号 / 不自动建班 / 不写导入日志**；已认领学号同事务 upsert 归属并同步账号姓名（ADR-024），审计 `admin.roster.student.create`。
- **登录「记住我」（IAM，ADR-030）+ 过期会话清理接线**：`POST /api/auth/session` 新增可选 `remember`（缺省 false）。true → 持久 Cookie（Max-Age ≈ 7 天、空闲 7 天滑动、绝对 30 天）；false → 会话 Cookie（无 Max-Age、空闲 30 分钟滑动、绝对 7 天）。`serve` 启动后每 60 秒删除过期会话行（此前清理函数没有调用方）。会话 payload 增加 `remember` / `login_at` 两个键。
- **消息中心（群发）接口弃用（CNT，过渡保留）**：`/api/broadcasts` 的 3 个 operation（列表 / 创建 / 标已读）与 5 个 schema 原样保留，并在契约标记 `deprecated: true`；handler、投影与游标 helper 一并保留，接口行为不变（学生 403、staff 创建 202）。产品层已下线：前端无消息中心与群发入口，旧 `/messages/notifications` 跳公告页、`/broadcasts/new` 跳发布公告。域内用例、表、River fan-out 作业、`authz.BroadcastSend` 与 `content.broadcast.send` 审计全部保留；`GET /api/content/unread-counts` 的 `broadcasts` 键按投递未读数计算。下一版本随前后端协同删除这 3 个 operation。

## 未发布（名单管理 + 任务硬删除）

后台名单从「只能导入」补上浏览、逐行纠错与按作用域清空；任务新增不可逆的硬删除入口。

- **名单管理（ORG，仅 ADMIN，复用 `roster.read` / `roster.write`）**：新增 `GET /api/roster-students`（`kind` 取当前归属列、`class_id`、`keyword`，学号 keyset 游标）、
  `PUT /api/roster-students/{studentId}`（整行替换姓名/学院/专业/两列班级；学号不可改；两列不能同时为空；班级必须 ACTIVE 且类型匹配；已认领学生同事务重写归属，姓名变化才同步账号姓名）、
  `DELETE /api/roster-students/{studentId}`（物理删名单行，**已认领账号保留**、只清归属）与
  `POST /api/roster-clear`（`DETACH` 清该班型列、两列全空的行随之删除；`DELETE_ROWS` 整行删除；按 `kind`+`class_id`+`keyword` 收窄，支持 `dry_run` 预演，与导入共用 advisory lock，重复调用返回全 0 计数）。
  清空只动 `org.students` 与 `org.memberships`：班级、导入日志、账号与 OJ 绑定/提交/任务数据都不变；导入日志只有计数、没有行级快照，清理按当前作用域执行、不按批次回滚。
- **任务硬删除（TASK）**：`DELETE /api/tasks/{id}?confirm_title=…` → 204（标题去首尾空白须完全一致，否则 422；重复删/不存在 404；**不声明 409**：任何状态、含人工确认或在跑导出都可删）。
  一条 DELETE 由既有外键级联删除 items / targets / checks / archives（零迁移、无阻塞）；已成功导出文件不受影响，排队中或运行中的任务型导出以 `FAILED + TARGET_UNAVAILABLE` 结束，对已删任务重新发起导出 403。
  权限复用 `task.update_archive`（创建者本人或 ADMIN，助教/教师限本人创建）；审计 `task.delete` 在删除前算好摘要（标题/状态/创建者/时间窗/各项计数/题项与对象摘要），不含成员名单与学号。
- **契约与文档**：`private.yaml` 新增 roster-students 4 个 operation 与 `deleteTask`，修正 4 处「选班班」→「选课班」笔误，生成物同步重生成；08 §2.4 补「名单管理」、§2.11 补「删除 vs 归档」双路径、§2.15-2 补导出降级、§0.1/§3/§4 同步。

## 未发布（统计口径：只存事实，三数由视图现算）

个人统计只保留三个数：**已解决题数 / AC 次数 / 提交次数**；「生涯 AC」复合口径与「AC 率」删除，
页面不会再出现「已解决 > 提交」的倒挂。库里只存「抓到了什么」，三个数由视图现算。

- **数据模型**：新增 `ojdata.platform_snapshots`（力扣官方汇总，追加型，视图取各列 max）；删除派生表
  `ojdata.platform_stats` / `ojdata.solved_problems` / `ojdata.platform_daily_stats`；新增只读视图
  `ojdata.v_platform_totals`（逐平台三数，力扣夹取保证 `solved <= ac_submits <= submits`）与
  `ojdata.v_solved_problems`（逐题最早 AC）。迁移 `00005_stats_facts_only.sql`，`db/schema/ojdata.sql` 同步。
- **契约（breaking）**：`UserStatistics` 改为 `solved_problems` / `ac_submits` / `submits`（必填），删
  `career_ac` / `period_ac` / `period_submits` / `period_ac_rate`；`PlatformStatistics` 用
  `solved` / `ac_submits` / `submits`，`updated_at` 改 `observed_at`（只有力扣快照有值），
  `bound` 改由绑定关系判定（不再由「有没有汇总行」推断）；排行榜 `score` 含义 = 已解决题数（字段名不变）。
- **读写路径**：写侧只写事实（`submissions` + 力扣快照），插件页只写 `submissions`；读侧统一走两个视图，
  删除统计汇总的刷新/重建/巡检路径与统计缓存（排行榜、成就读模型快照按 ADR-012 保留）。
- **清理语义**：解绑删 `submissions` / `platform_snapshots` / `contest_participations` 三类事实数据，
  视图随之变空；删号在此基础上加 `achievement_unlocks`。
- **力扣**：CAREER 三数含官方快照；窗口、热力图、最近提交、排行榜 WEEK 不含力扣，由
  `availability.excluded_platforms` 声明。

## 未发布（清理：删除可选 AI 系统）

用户确认「AI 系统没有任何意义」，整体删除可选 AI 训练总结模块及其链路（后端，未 push）。

- **删除模块**：`app/agent/`（chat/工具/邮件/consumer/service/summary）、`api/agent/v1/summary` proto 与生成代码。
- **删除任务链路**：`app/core_data/task/summary.go`、`SummaryTask` 与 cron 的每日/每 6 小时总结投递、
  `summary` asynq 队列与 `summary:generate` 任务类型（`app/common/event/tasks.go` 及其测试）。
- **删除跨模块契约**：`contracts.AgentCoreBridge`（agent 只读统计扩展）、`contracts.UserBrief.EmailEnabled` 及 user 侧映射；
  `core_data.Module.AgentCoreBridge()`、`coreBridge.PeriodCount/Heatmap/GetSubmitLog`。
- **启动装配**：`cmd/server/app.go` 去掉 `ENABLE_AGENT` 开关、agent 模块构造/自检/路由/worker/关闭与 `/v1/agent/*` 注释。
- **配置/部署**：`deploy/config/server.config.yaml.tpl` 去掉 agent/smtp 段；`deploy/.env.example` 去掉
  `ENABLE_AGENT/AI_*/SMTP_*`；`lib.sh/preflight.sh` 去掉渲染默认值与开关校验；systemd 模板去掉
  `Environment=ENABLE_AGENT`；README/AGENTS/QUICKSTART 删除 AI 说明。
- **配置结构**：`app/common/conf/conf.proto` 删除 `Agent/SMTP` 消息与 `Bootstrap` 对应字段（同批已重生成 conf.pb.go）。
- **同批后续（proto 重生成）**：profile.proto 删除 `SetEmailEnabled` / `MoveGroup` / `GetUserIdsByGroup` 三个 RPC 与
  `emailEnabled` / `groupId` / `group_id` 字段；auth.proto 删除 `RegisterReq.groupId`；并重生成 profile/auth 的
  pb/grpc/http 代码。user 模块同步删除 `SetEmailEnabled`/`GetEmailEnabled`、`User.EmailEnabled` 与 MeData.emailEnabled；
  `users.email_enabled` DB 列随 v1 迁移保留（无应用读写，不迁移）。
- 测试：删除 summary 事件/任务相关断言，新增本清理说明；build/test/vet 结果见提交者本地验证。

## 未发布（C3：平台赛历 contest_calendar）

按 10 §2 + 15 §4.4 + 18 §4.11 落地「赛程 / 我参加的」分表分接口（后端，未 push；表已在 v1 基线，**不改迁移**）。

- **新表读写**：`contest_calendar` model/DAL（`UpsertEvents` / `List` / `LastSyncedAt`）；
  upsert 按 (platform, platform_contest_id) 幂等，**first_seen_at 保留首次值、last_seen_at 每轮刷新**，
  raw 统一写合法 JSONB（HTML 源也 marshal 成 map）；只 upsert 不删，过期赛程行保留。
- **三平台抓取器**（`internal/spider/calendar/`，`Fetcher{Platform/Interval/Fetch}` + init 注册，零新增依赖）：
  - CodeForces 官方 `contest.list`（source=api）：BEFORE/CODING 全留 + FINISHED 且 startTimeSeconds>=now-180d；
    kind=other、rule_type=type；end=start+duration；
  - AtCoder `/contests/` HTML（goquery，source=html）：Ongoing(action)+Upcoming+Recent(90d)，跳过 Permanent/Daily；
    同场在 action/upcoming 重复按 platform_contest_id 去重；duration HH:MM→秒（支持 240:00）；rule_type=id 前缀；
  - 力扣 CN GraphQL `contestUpcomingContests`（source=graphql）：无官方 id → `lc-`+sha256(titleCn|startTime)[:16] 稳定键；
    rule_type=Weekly/Biweekly；url 由 titleCn 推导，推不出回退比赛首页；失败只记日志不重试。
  - 共享 httpclient：30s 超时 + 浏览器 UA（力扣加 Content-Type/Referer），每平台每轮 1 个请求、不并发。
- **cron**：CF+AtCoder 每小时第 20 分、力扣每 6 小时第 25 分；启动后 30s 首轮（stopCh 可取消）；
  单轮 45s、单平台 20s 预算；单平台失败只记日志不中断其它平台（旧数据保留）。
- **新接口** `GET /v1/core/contest/calendar`（登录态、不进白名单；手写路由 + `http.SetOperation`）：
  from/to 缺省 now-7d/now+30d、platform CSV、phase(upcoming/ongoing/finished/all，缺省 all)、limit 1~200 缺省 50、offset；
  **phase 查询时按 start_at/end_at 与 now 计算、不落库**；排序 upcoming=start_at ASC / ongoing=end_at ASC /
  finished=start_at DESC / all=start_at ASC，并列 platform,platform_contest_id；total=过滤后分页前总数；
  **lastSyncedAt=筛选后的平台集合 MAX(last_seen_at)，unix 秒、无数据 0、不受 from/to 影响**。
- openapi 新增 path（128→129）与 JufeContestCalendar{Response,Data,Item} schema；AGENTS 新增「C3 平台赛历」章节。
- 测试：三平台 testdata fixture 解析单测（不联网；含异常/缺字段/action 与 upcoming 重复去重/力扣 errors）、
  DAL 真实 PG 集成（upsert 幂等 + first_seen_at 不变 + raw JSONB、过滤/phase/排序/分页/lastSyncedAt）、
  service 参数校验（limit 越界、非法 phase/platform、from>to）与 401、cron 注册不重复/首轮可取消/失败隔离；
  go.mod 不变、migrations 不变。

## 未发布（C2：OJ 绑定与同步状态机适配 v1 基线）

按 15 §4.3/§4.4/§3.1 S14~S19 与 18 §4.5~4.10/§6 C2 把 `app/core_data` 适配 v1 schema（后端，未 push）。
**对外 JSON 字段名与含义保持兼容**（sync status 文本、job status、submit_logs 的 contest/problem/lang 均不变）。

- **submit_logs 列名切换**：DB 列 `problem→problem_name`、`lang→language`、`contest→contest_id`，新增 `created_at`；
  模型/抓取器/落库 ON CONFLICT 列/contest matrix/CSV/平台明细/统计全部同步。对外 proto/JSON 仍是
  contest/problem/lang，映射只在 service 层（`submitLogToPB` / `statisticDetailRecord`）。
- **user_solved_problems 精简**：`first_ac_at→first_ac_time`，删除 `last_ac_at/ac_submits/total_submits`
  的读写与重建 SQL；全量重建/增量重算只写 (user_id,platform,problem_key,problem_name,first_ac_time)。
  平台明细「题目列表」的 acceptedSubmits/totalSubmits 改为单页内按题从 submit_logs 精确计数，对外语义不变。
- **user_platform_daily_stats 改名 + 补计数**：`submit_cnt→submits`，新增 `ac_submits/ac_count`。
  写入方只有力扣聚合路径（公开接口无当日 AC 明细）→ 两列恒写 0（列预留，不新增回填链路）；
  热力图/时段统计/排行榜/团队统计读取列名同步。
- **platforms 只存绑定**：删除 pending_full_sync/client_sync_head_submit_id/client_sync_completed_at；
  绑定写 `bound_at`（换号刷新），binding_version 换号 +1 作为在途抓取/插件会话守卫。
- **spider_sync_statuses 整表重写**：PK(user_id,platform)+复合 FK 级联；mode(server|plugin)、
  status(idle|queued|running|success|failed)、last_*、last_error、last_fetched_count、consecutive_failure、
  head_submit_id、pending_full_sync、updated_at；删除 id/username/last_skipped_count/created_at。
  洛谷/QOJ mode=plugin（服务端不抓），其余 server；换绑/解绑重置为 idle。
- **spider_refresh_jobs 单一任务状态机**：kind(cron|manual|bind|plugin|rebuild)、platform(''=全部)、
  source/requested_by/status(queued|running|success|failed|expired)/attempts/created_at/started_at/
  finished_at/error_code/error_message；活跃唯一 (user_id,platform,kind) WHERE queued/running。
  cron=增量、manual=手动（单平台/全部）、bind=换绑合并补跑、rebuild=全站重爬；plugin 仅保留枚举。
- **绑定与同步解耦**：SetSpider 事务只写 platforms + spider_sync_statuses；提交后每用户最多建
  **1 个 kind=bind/platform='' 的合并任务**（已有活跃 bind/其它任务时不新建，pending_full_sync 由任务收尾
  或 cron 兜底），不再按平台扇出；插件平台只提示装插件、不建服务端任务。收尾补投有 60s 最小间隔防自激。
  解绑仍按产品语义删该平台绑定（级联状态行）+5 张业务表+插件数据，其它平台进度不受影响。
- **任务状态机健壮性**：queued/running 超 2 小时未推进由 cron（每 10 分钟）置 `expired`（error_code=expired）
  并释放活跃唯一键，expired 后可重建同 (user,platform,kind)；建单事务内 pg_advisory_xact_lock(user_id)
  串行化同用户建单并按范围重叠判冲突；单平台任务建单时把该平台同步状态写 queued，入队失败回滚 idle。
  消费端以 job 行(kind/platform)为唯一真相，payload 的 need_all/allow_shrink 仅兼容保留（app/common/event 未改）。
- **绑定限流口径（10 §1）**：SetSpider 限流 key 从 `user:<id>` 改为 `bind:<user>:<platform>`，
  同平台仍 30s 冷却，不同平台互不影响（连绑 6 个平台不再第 2 个就 429）。
- **对外兼容映射（前端 ChangProfile/Rank 不改）**：sync status 内部 idle→`never`，其余同名；
  刷新 job 内部 expired→`failed`并在 error 体现原因，failed 过滤同时命中 expired；
  JobInfo proto 不改：requesterId←requested_by、needAll←kind!=cron、currentPlatform←platform、
  totalPlatforms/finishedPlatforms 单平台近似、updatedAt←finishedAt/startedAt/createdAt。
  SpiderAudit 的 lastSkippedCount 恒 0、lastRawFetchedCount=lastFetchedCount（v1 无独立数据源，展示近似值）。
- **ranking 去 term + sort=life|week（C5 联动）**：删除 class 行 Term 字段/赋值与
  contracts.ClassBrief.Term、user/org_bridge 的 Term 赋值；openapi class 行/class-detail/class-teams 去 term。
  新增 `sort=life|week`（缺省 life，白名单，非法 400）：user 榜 life=生涯 AC 降序 / week=本周 AC 降序
  （并列生涯 AC、userId）；class/team 榜 life=人均 AC 降序 / week=本周人均 AC 降序（并列合计、ID）。
  60s 缓存 key 升级为 `statistic:ranking:v3:<mode>:<sort>:<scope>`，管理端清缓存前缀登记 v3。
- **openapi/AGENTS 同步**：spider 绑定/状态/刷新/任务段按 v1 口径重写（含 JobInfo/SyncStatusInfo 映射说明），
  ranking 增加 sort 参数并去 term，statistic dailyActive 说明改 submits；AGENTS 爬虫/插件/B5 段落同步 v1 状态机。
- 测试：更新全部引用旧列的单元测试；新增状态机单测（建单/冲突/过期/补投防自激/queued 回滚）、
  兼容映射单测（idle→never、expired→failed、failed 过滤含 expired、JobInfo 映射、submit_logs 对外 JSON 字段）、
  ranking sort 单测（白名单/排序/缓存 key 含 sort）；集成测试改用 v1 列并新增
  ranking life/week 真实 PG 排序、任务状态机真实 PG 生命周期（冲突/advisory lock/expired 后可再建/全局清理）。
- **全仓库 integration 首次全绿**：`JUFE_TEST_POSTGRES_DSN=... go test -p 1 -count=1 -tags=integration ./...`
  在一次性 PG16 容器上通过（app/core_data、app/user、app/agent、migrations 全部包）。

## 未发布（C1：身份与组织适配 v1 基线）

按 15 §2/§4.1/§4.2/§5 与 18 §4.1~4.4/§4.12~4.13/§6 C1 把 `app/user` 业务代码适配 v1 schema（后端，未 push）。
**对外行为变化逐条列在文末，前端由 C4 同批适配**。

- **users 学号单列化**：模型改为单列 `student_id VARCHAR(10)`（可空）+ DB 生成列 `student_id_7 CHAR(7)`
  （GORM `gorm:"->"` 只读，禁止任何写路径）；7 位输入在 service 层统一归一成 10 位再写（复用 `student_no.go`）。
  认领注册、后台改学号、名单解析/预览/提交全部只写单列；学号唯一冲突/格式正则错误提示保持可读。
  username/name 各 64、email 255 的列宽校验下沉到所有创建/改资料/认领入口（超长 400，不再撞 DB）。
- **classes 去学期/年级/班主任**：删除 `term`/`grade`/`head_teacher_id` 字段与相关 DTO/校验/操作日志字段；
  唯一口径改为 `UNIQUE(type, LOWER(name)) WHERE status='active'`；同名已归档班级 create 时恢复为 active。
  `GET /v1/user/classes` 只按 type 过滤；删除 `POST /v1/user/admin/org/term` 与 `system_configs(org.current_term)` 读写。
- **名单导入 v1**：`roster_batches` 对齐 kind/file_sha256/file_size_bytes/template_version/parser_version/diff_json/
  error_code/error_message/committed_at/aborted_at（无 term/removed_rows）；`roster_entries` 对齐
  kind/单列 student_id+生成列/source_row/errors/committed_at（无 student_id_10/claimed_at）。
  preview：解析→归一→**逐人对比该学生自己最近一条 committed 记录**（`DISTINCT ON (student_id)`），
  返回 addedRows/updatedRows + total/added/updated/unchanged 计数，并写入 `diff_json`；
  `source_row` 保存原始单元格（表头→值 map）、`errors` 默认 `[]`；坏行错误带「文件+行号」；
  **不自动推断移除**（文件可只有 1 行，未出现的学生保持原状）。
  commit：单事务 CAS previewed→committed，按班级名建缺失班级（无 term），更新 users 班级外键，
  **重算 diff 覆盖 diff_json** 并同步 total/added/updated，写 committed_at 与 operation_logs（detail JSON）；
  条目标记 claimed 语义不变。
- **新增批次详情回读** `GET /v1/user/admin/roster/batch?batchId=`（管理员；400/404）：返回 batch 元信息 + diff；
  无 `diff_json` 返回 `diff:null` 并提示重新上传；unchanged 由 total-added-updated 推导（不落列）。
- **认领注册按最近一条 committed**：admin/elective 各自取该学生最近一条 `committed_at IS NOT NULL` 条目，
  姓名精确匹配后建 role0 账号并写单列学号 + two class 外键；只标记本次匹配条目 claimed；
  教师/管理员无学号场景安全（不参与匹配，唯一索引只约束非 NULL）。
- **system_configs 去 id**：模型改为 `key` 主键 + value/updated_by/updated_at；教师邀请码播种/读取/更新全部按 key。
- **operation_logs.detail JSONB**：模型 `Detail string` 保持不变（PG 做 text→jsonb 赋值转换），但所有写入统一
  `json.Marshal` 生成合法 JSON（禁止空串/裸 Sprintf）；读取侧对非法/空串按 `{}` 兜底；operator_role 由 DB CHECK 0..3。
- **删除死模型** `model.Role`（无表、无引用）。
- **跨模块契约兼容**：`contracts.OrgUser.StudentID7/StudentID10` 保留（分别由生成列/单列只读填充，注释标明 C2 收口）；
  `contracts.ClassBrief.Term` 保留但标注 Deprecated、恒空、TODO(C2) 删除——不要求改 `app/core_data`。
- openapi 同步 roster/classes/claim/user 段（去 term/removed/markLeft；新增 batch 详情；学号兼容字段注明派生只读）。
- 测试：重写名单解析/认领/班级/后台用户/批次过滤集成测试；新增 roster 主链路（逐人对比三类、diff_json 落库、
  commit 重算、批次详情含 diff:null、不自动移除、users.class_id 跟随）、选班姓名-only 唯一匹配（0/1/多命中）、
  system_configs key PK、operation_logs detail JSONB、身份字段长度校验单测；integration 入口加一次性库硬护栏
  （DSN host:port 必须 127.0.0.1:15433/localhost:15433）并改为先 DROP/CREATE public schema（必须 `go test -p 1` 串行）。

**对外行为变化（前端由 C4 同批适配）**：
1. 删除 `POST /v1/user/admin/org/term`；`GET /v1/user/classes` 不再接受 `term` 参数、响应不再含 `term`。
2. 班级 create/update 请求不再接受 `term`/`grade`/`headTeacherId`；班级列表项不再含 `term`/`grade`。
3. 名单 preview 不再要求/接受 `term`（multipart 字段去掉 term）；响应去掉 `term`/`removed`/`removedRows`，新增 `unchanged`。
4. 名单 commit 请求去掉 `markLeft`；响应去掉 `removed`/`markLeft`，新增 `unchanged`。
5. 名单模板 CSV 去掉「学期」列；导入记录项去掉 `term`/`removedRows`。
6. 认领注册仍接受 7/10 位学号，但落库统一为 10 位单列；后台 update-org 的 `studentId7`/`studentId10` 变为输入兼容字段，
   `studentId7` 响应值由生成列派生（只读，不可写）。
7. 新增 `GET /v1/user/admin/roster/batch?batchId=`（对外仅新增，不改旧 URL）。

## 未发布（C0：发布时迁移机制）

按 15 决策 11 / §8 与 18 D9 改造迁移执行方式（后端，未 push）：

- 新增 `./jufe-algo -migrate -conf <配置目录>`：只连接数据库执行一次性 v1 基线迁移后退出（退出码 0/非 0），
  不初始化 Redis / HTTP / worker；`main.go` 用可单测的 `parseServerFlags` 解析参数，`app.go` 拆出
  `initDatabase` / `runPublishMigration` 复用装配，不提供任何启动期自动迁移开关或环境变量后门。
- 服务正常启动不再执行迁移：改为 `migrate.CheckV1Schema` 校验「goose_db_version 恰 2 行（0 哨兵 + version=1，
  max(version_id)=1，无未应用行）+ v1 结构签名（contest_calendar / users.student_id / 无 student_id_10 /
  classes 无 term / submit_logs.problem_name / user_solved_problems.first_ac_time / system_configs 无 id）」，
  缺失/落后/签名不符 fail-fast 并打印 -migrate / rebuild-db-v1.sh 可操作提示（不含密码/token）。
- `migrate` 包新增 `RunPublishMigration` 与可迁移库前置断言：只允许空库 / 受管空库 / 已恰为 v1 的库；
  旧库 1..11 的 version=1 不会被 goose 静默跳过，版本或签名不符都明确失败（A4 复核建议 3）；
  非受管非空库、版本表与结构不一致的脏库同样拒绝（18 D7 plain CREATE TABLE 语义）。
- 新增 `deploy/scripts/rebuild-db-v1.sh`：停服 → 旧库改名 `algo_pre_v1` → 建空库 → `-migrate` →
  psql 复核 → 写 0600 状态文件（库名/时间/release 标识，不含密码）；失败自动把旧库名改回并保留现场；
  `--dry-run` 只打印计划与失败恢复方式；`--rollback` 幂等切回旧库（无状态文件/状态不明时明确报错且不动库）。
  `deploy-release.sh` 在起服务前调用并接入既有自动回滚（失败先切库再重启上一 release）；
  `deploy-backend.sh` 在 build + render-configs 之后、启动之前幂等兜底调用；
  `preflight.sh` 增加库状态预检（no-op / 建空库迁移 / 旧库改名重建，并拦截脏库与旧库名冲突）。
- 测试：`migrate` 版本/签名纯函数正反例、`-migrate` 参数解析与无效配置单测；`//go:build integration`
  集成测试覆盖空库 -migrate 成功/重复幂等/启动校验通过、旧库（goose 0..11）、同号陷阱（goose 0,1 + 旧结构）、
  非受管脏库被拒且不改库、版本落后/超前/签名不符启动被拒（沿用 `JUFE_TEST_POSTGRES_DSN` + 127.0.0.1:15433 护栏）。
- 文档：README 本地启动改为先 `-migrate` 再启动；AGENTS 新增「发布时迁移与回滚」；DEPLOYMENT 增加
  v1 首次上线与数据库回滚步骤；`deploy/.env.example`、`deploy/QUICKSTART.md` 同步「发布时一次性迁移、
  启动只校验」。

## 未发布（品牌更名：JUFE Algo）

仓库品牌统一更名为 JUFE Algo（不含部署动作；线上服务/目录/容器名切换由后续发布执行）：

- Go module path 改为 `jufe-algo`（go.mod、全部 Go import、`api/**/*.proto` 的 go_package、生成的
  `*.pb.go` 原始 descriptor 字符串同步；未重新生成 proto，新旧 module path 同为 9 字符，构建/测试验证一致）。
- 服务/二进制/定时器统一为 `jufe-algo`；systemd 三个模板（主服务/巡检服务/巡检定时器）改名为
  `jufe-algo*`；deploy 脚本、`.env.example`、Makefile、CI artifact/binary 名同步。
- 会话 Cookie 改为 `jufe_sid`（session manager + 测试 + 文档）；插件同步请求头改为 `X-Jufe-*`；
  集成测试 DSN 环境变量改为 `JUFE_TEST_POSTGRES_DSN`。
- `deploy-release.sh` 油猴脚本探活路径改为 `/userscript/jufe-algo-sync.meta.js`（与前端新文件名一致）。
- `check-docs.sh` 禁词改为 ERE 形式、同时拦住改名前后两种泄漏写法（不是删除检查）。
- 全仓库代码/注释/文档/CHANGELOG 历史完成品牌替换；AI 提示词中的旧校名同步替换。
- 保留例外（有意不改）：上游开源项目致谢与 GitHub 链接及其既有运维标识、LICENSE 中上游版权行、
  本地工作区目录名（`deploy-release.sh` 的 `FRONTEND_DIR` 提示）、真实学校域名。

本项目按 `v主版本.次版本.修订版本` 编号：
- **修订版本**（如 `v1.1.2 → v1.1.3`）：修 Bug、小修小补。
- **次版本**（如 `v1.1.2 → v1.2.0`）：加一组完整新功能。
- **主版本**（如 `v1.x.x → v2.0.0`）：大改架构或表结构，不向后兼容。


## 未发布（热修：初始管理员密码链路）

- 修复 `BOOTSTRAP_ADMIN_PASSWORD` 与网页登录口径不一致导致初始管理员无法登录：
  env 里按「网页明文密码」录入，启动时先做一次 SHA-256（与前端登录/注册一致）再 bcrypt 存储。
- 补 `TestBootstrapAdminPasswordMatchesLoginChain` 锁定链路（若改回 bcrypt(明文) 测试先红）。

## 未发布（二期 B7：排行榜组织字段 + 班级任务汇总）

二期 F5 复核发现的两个 spec 缺口补齐（B7 小补丁）。

- 排行榜 `GET /v1/core/statistic/ranking` 的 user 行补齐展示用组织字段（R17：显示姓名+班级+团队、不显示学号）：
  `classId/className`（当前行政班）、`electiveClassId/electiveClassName`（当前选班班）、
  `teamId/teamName`（当前团队）。名称通过 `contracts.OrgBridge.ListRankingSnapshot` 一次构建
  class/team 映射后填充，不逐行查询；管理员/助教/学生行均生效，无班级/无团队时字段省略。openapi 行 schema 同步。
- 新增 `GET /v1/core/task/target-summary?targetType=class|team&targetId=&status=active`
  （spec §10.4「班级详情·任务完成情况」原设计依赖的 task/list?targetType 未实现，F5 无法看全班任务）：
  - 登录态可读；返回该对象上的任务（taskId/title/startAt/dueAt/status/itemCount/totalMembers/
    doneMembers/completionRate），只返回计数、不返回成员明细；status 缺省 active，支持 active/archived/all；
  - 目标成员实时解析（仅 status=active）；完成判定复用 B3 判定引擎（problem/count/manual + 人工优先），
    按任务批量计算不逐用户 N+1；
  - 60s 缓存（key 含 targetType/targetId/status）；任务创建/修改/归档/人工确认后精确失效相关对象 key；
  - 对象不存在 404（已归档班级/已解散团队仍视为存在）；非法参数 400、未登录 401。
- 测试：ranking 行字段映射（含无班级/无团队/教师过滤/无学号断言）与 target-summary 参数/缓存 key/失效清单
  单测；真实 PG 集成测试覆盖班级/团队汇总口径、完成率、人工确认后计数更新、status 过滤、401/400/404，
  以及 ranking 用户行班级/团队名称。
- 文档：openapi.yaml（ranking 行 schema + target-summary path/schema）、AGENTS.md B7 小节、CHANGELOG 本节。

## 未发布（二期 B6：后台管理）

二期「教学组织与任务系统」第六个 PR：按 spec §4.3 / §6.4 / §7 / §11.2 / §13.2 收口后台 7 页所需接口、
教师账号治理、后台待办与上线清库脚本。

- 班级管理（user 模块，新 service `app/user/internal/service/class.go`）：
  - `GET /v1/user/classes`：登录态 staff（教师/助教/管理员）可读，`term`/`type` 过滤；`term` 缺省取
    `system_configs(org.current_term)`（缺失回退最近已提交名单批次），只返回 `status=active`；
    `members`=当前引用该班的未删除用户数（含离校/毕业，用于删除保护）。学生 403。
  - 管理员写接口：`POST /v1/user/admin/classes/{create,update,delete,merge}`——create 建班（同名已归档班级
    恢复为 active）；update 改名/学院/专业/年级/班主任（class_id 不变、用户自动跟随，类型/学期不可改）；
    delete 软删（archived），**有成员引用 409**；merge 迁移成员外键后归档源班（仅同类型、目标必须 active）。
  - `POST /v1/user/admin/org/term`：管理员设置当前学期（写 `system_configs org.current_term`，格式 `2026-1`）。
  - 班级操作写 operation_logs（admin.class.create/update/delete/merge/restore、admin.org.set_term）；
    权限一律走 auth.Session 能力方法（IsStaff / CanManageUsers）。
- 团队：新增 `GET /v1/user/team/of-user?userId=`（登录态）：返回用户当前团队只读映射
  （仅 `teamId/teamName`，未加入 `team=null`，用户不存在 404），不返回成员/学号/邮箱，供他人主页展示。
- 教师账号：确认/回归 `GET /v1/user/admin/user/list` 的 `roleId`（3=教师）/classId/status/keyword 过滤、
  禁用（update-org status=disabled，token_version+1 强制重登）与重置密码（一次性临时密码仅本次返回）；
  列表响应不含密码字段。
- 后台待办：不新增跨模块聚合接口；`GET /v1/user/admin/roster/batches` 新增 `status=previewed|committed|failed`
  过滤（后台「失败导入批次数」= `status=failed&pageSize=1` 的 total），与文化 badge 组合使用。
- 清库脚本 `deploy/scripts/wipe-user-data.sh`（spec §13.2 / §15.2 / R24）：
  - `--dry-run` 只打印待清空表/行数与 Redis 键数；真正执行需手工输入 **CONFIRM**，并提示先跑 backup-db.sh；
  - 表清单覆盖用户体系 + 二期新表（classes/roster_*/teams/team_*/tasks/task_*/culture_*），按 `pg_tables`
    实际存在性裁剪（兼容 goose=6 旧结构）；单条 TRUNCATE 不 RESTART IDENTITY（用户 ID 序列保留）；
    保留 `bulletins/contests/system_configs/goose_db_version`；
  - Redis 只 SCAN+DEL 会话/统计缓存前缀（`scs:session:*`、`statistic:*`、`core:submit_log:user:*`、
    `core:contest_log:user:*`、`user:*:lastSubmitTime`），**禁止 FLUSHDB**，asynq 队列不动；
  - 连接方式与 lib.sh/.env/backup-db.sh/status.sh 一致（优先 docker exec 容器，否则宿主机 psql/redis-cli；
    0600 临时 .pgpass / `--no-auth-warning`，密码不写日志）；通过 `bash -n` 与 shellcheck。
- 修复 `app/common/data.UpdateCacheDal` 在 rdb 为 nil（单测/降级装配）时的空指针：与 GetCacheDalWithTTL
  的降级口径一致，DB 更新已提交时跳过缓存删除。
- 文档：openapi.yaml 补 7 个 path/schema 与 roster status 参数；AGENTS.md 补 B6 小节；CHANGELOG 本节。
- 单测：班级类型/学期/名称校验、成员外键列、staff 读/管理员写权限矩阵、roster 状态归一化、of-user 隐私；
  真实 PG 集成测试覆盖班级 CRUD/改名跟随/有学生禁删/合并迁移/归档恢复、of-user 隐私与 404、
  教师账号 role 过滤/禁用/重置密码、roster failed 过滤；wipe 脚本在真实 PG/Redis 容器上验证
  dry-run、CONFIRM 执行、保留表与 asynq 键不受影响、旧结构（缺二期表）可运行。

## 未发布（二期 B5：统计与排行榜）

二期「教学组织与任务系统」第五个 PR：按 spec §10 重写排行榜（用户/班级/团队五维 + 班级内/团队内），
新增班级详情与班级团队接口，统一统计过滤口径，并把班级/团队榜从旧 groups 切到 B2 的 teams 模型。

- 迁移 `0011_ranking_indexes.sql`：`idx_submit_logs_user_time_ac`（submit_logs 的 `verdict='AC'` 部分索引，
  `(user_id, time DESC) INCLUDE (platform, problem_key)`，服务本周 AC 与近 365 天每日 AC 的 Index Only Scan）、
  `idx_users_ranking_eligible`（users 榜单参与者部分覆盖索引：未删除 + role_id<>3 + is_test=false +
  status='active'）；Up/Down 成对、幂等、StatementBegin/End + post-check DO；migrations_test 增加 0011 断言。
- 排行榜（`app/core_data/internal/service/ranking.go` 重写）：
  - 删除旧 `username='admin'` 硬排除（R19 要求管理员参与排行）；统一过滤教师（role3）、测试号（is_test=true）、
    status<>'active'（离校/毕业/禁用）与已删除用户，零贡献成员/班级/团队照常上榜；
  - 新增 `mode=class`（全站班级榜：当前成员生涯 AC 合计/本周 AC/人数/人均，默认人均降序）；
    `mode=user` 支持 `classId`（班级内用户榜）与 `teamId`（团队内用户榜），二者互斥；
  - `mode=team` 重写为读 `teams`/`team_members`（仅 active 团队；旧 groups 已下线，不再返回空列表）；
  - 行字段：user 行保留 userId/username/name/avatar/period/lastSubmitTime；class 行增加
    classId/className/classType/term/members/totalAc/avgAc/weekAc；team 行增加 teamId/teamName + 同组字段；
    旧 groupId/groupName 恒为 0/空（deprecated 一版，下一版删除）；
  - 缓存 key 收敛为 `statistic:ranking:v2:<mode>:<scope>`（不含分页），全量行 60s TTL + 内存分页
    （pageSize≤50）；管理端清缓存前缀同步登记 v2/班级详情/班级团队 key；
  - 成员 user_id 集合下推到每个 CTE 的 `WHERE user_id IN (...)`，同一成员集合只查一次 SQL。
- 新增接口（手写 handler，全部登录态、不进白名单；学生可看所有班级，不返回学号/邮箱）：
  `GET /v1/core/statistic/class-detail?classId=`：汇总条（人数/合计/人均/本周）+ 成员表/班内榜 +
  近 365 天每日 AC 合计与活跃人数序列（零填充；活跃人数 = submit_logs 任意提交 ∪ 力扣日汇总 submit_cnt>0，
  按用户去重），60s 缓存；不存在班级 404，已归档班级仍可查看历史；
  `GET /v1/core/statistic/class-teams?classId=`：队长当前属于该班（行政班按 class_id、选班班按
  elective_class_id）的 active 团队列表 + 团队统计（成员/合计/人均/本周/队长名），60s 缓存。
- 聚合口径（与首页/团队统计一致，时区 Asia/Shanghai）：生涯 AC = 非力扣 `user_solved_problems` 行数 +
  力扣 `GREATEST(user_platform_stats.total_ac, 明细行数)`；本周 AC = `submit_logs` 中 verdict='AC' 的
  `(platform, problem_key)` 去重数；人均向下取整。
- 跨模块：`contracts.OrgBridge` 新增 `ListRankingSnapshot`（全部班级 + active 团队 + 参与榜单用户）与
  `ListTeamsByLeaderClass`；`contracts.OrgUser` 增加 `IsTest`。B5 新查询全部走 contracts，
  core_data 不再 JOIN users/classes/teams。
- 全组状态班级筛选复用 ranking `mode=user&classId=`（period/lastSubmitTime 字段不变），不新增页面接口；
  教师/助教/管理员与普通学生同样可调（登录态即可）。
- 文档：openapi.yaml 更新 ranking 参数/行 schema 并新增 class-detail/class-teams；AGENTS.md 补 B5 小节。
- 单测：模式/范围/分页/缓存 key、SQL 占位符与下推过滤、教师/测试号/离校过滤、班级/团队/用户榜聚合口径、
  班内榜 rank、内存分页、空班/404、class-detail 零填充 365 天、class-teams 队长班匹配；
  集成测试（`-tags=integration`）用真实 PG 覆盖合计/人均/本周、教师/测试号排除、每日 AC/活跃序列与团队榜。

## 未发布（二期 B4：文化板块）

二期「教学组织与任务系统」第四个 PR：按 spec §9 落地文化板块 —— 5 栏目文章、学生投稿审核、
Markdown 源存储、点赞/收藏、我的收藏/我的投稿、结构化荣誉墙、图片上传与出图。

- 迁移 `0010_culture.sql`：`culture_articles`（category 5 栏目 CHECK、status draft|pending|published|rejected|archived、
  pinned、author/published_at/reviewer/reject_reason、view/like/favorite 计数、tags TEXT[]）、
  `culture_likes` / `culture_favorites`（PK(article_id,user_id)，删除文章级联清理）、
  `culture_honors`（比赛/奖项/成员 BIGINT[]/时间/证书图/关联文章/链接）、`culture_assets`
  （stored_name 唯一、mime 白名单、≤2MB）；列表/待审/置顶/我的投稿索引；
  Up/Down 成对、幂等、StatementBegin/End + post-check DO；migrations_test 增加 0010 清单断言。
- 审核状态机：学生投稿 → pending；教师/助教/管理员直接 published；审核仅教师/助教/管理员
  （2026-12-05 补录），pending → published/rejected，驳回必填理由（≤500 字），非 pending 再审核 409。
  学生编辑已发布/被驳回文章会重新进入 pending 复核（防先审后改绕过审核）并清掉置顶。
- 权限矩阵（spec §3.2/§9.2）：作者可改删自己的；教师/管理员可改删所有；助教只读荣誉墙、不能置顶；
  置顶仅教师/管理员且最多 3 篇（service 用 PG advisory lock + 计数校验，DB 不强制）。
- 接口（全部登录态，手写 handler，不进白名单）：
  `GET /v1/core/culture/{list,article,favorites,my-articles,review/list,badge,honors}`、
  `POST /v1/core/culture/article/{create,update,delete,review,like,favorite}`、
  `POST /v1/core/culture/honors/{create,update,delete}`、
  `POST /v1/core/culture/asset/upload`（multipart 字段 file）、
  `GET /v1/core/culture/asset?id=`（出图，query 传参避免与 upload 路由冲突；session 鉴权 +
  `Cache-Control: private, max-age=86400`）。
- 互动：点赞/收藏 toggle 幂等，事务内先锁文章行，INSERT ON CONFLICT / DELETE 按影响行数 ±1 维护冗余计数
  （GREATEST(...,0) 兜底）；只有已发布文章可互动；阅读数 +1 best-effort（失败只记日志不影响详情）。
- 图片：`UPLOAD_DIR`（默认 ./data/uploads）下 `yyyy/mm/<UUID v4>.<ext>`；后端上限 2MB；
  服务端二次 mime 嗅探（jpeg/png/webp，WebP 额外按 RIFF 魔数兜底），扩展名由服务端决定，原始文件名只取 basename；
  出图前校验 stored_name 形态防路径穿越；DB 写失败会清理孤儿文件。
- Markdown 只存源不渲染（R18/R20）；`category='honor'` 只作为荣誉长文载体，普通文章列表不返回；
  荣誉墙结构化记录只读 `culture_honors`，成员展示名经 `contracts.UserBridge.GetUsersByIDs` 批量补全。
- 单测：权限矩阵逐角色（含助教审核/置顶限制/荣誉墙权限）、审核状态机、置顶上限、字段/标签校验、
  图片类型/大小/路径规则、数组类型 roundtrip、学生改已发布文章重新待审；集成测试（-tags=integration）
  覆盖审核流、权限矩阵、置顶 3 篇、toggle 幂等与计数、上传拒绝/出图、阅读数、荣誉墙 CRUD。
- 配置：`UPLOAD_DIR` 已在 `deploy/.env.example` 预留（目录需对服务运行用户可写）。

## 未发布（二期 B3：任务系统）

二期「教学组织与任务系统」第三个 PR：按 spec §8 落地任务系统 —— 三类任务项（指定题 / 刷题量 / 手动）、
多对象（班级/团队/个人混选）、自动判定 + 人工覆盖、统计与 CSV 导出、60s 缓存、归档快照与红点。

- 迁移 `0009_tasks.sql`：`tasks`（title/description/creator_role/start_at/due_at/status active|archived、
  archived_by/archived_at、`ck_tasks_window`）、`task_items`（problem/count/manual 三类 + `ck_task_items_shape`
  与 `ck_task_items_problem_platform`：指定题只允许 CodeForces/AtCoder/NowCoder/LuoGu/QOJ）、
  `task_targets`（`uq_task_targets`(task_id,target_type,target_id)）、`task_item_checks`
  （PK(item_id,user_id)，只存人工确认/覆盖，含 note）、`task_snapshots`（payload JSONB）；
  Up/Down 成对、幂等、StatementBegin/End + post-check DO；migrations_test 增加 0009 清单断言。
- 判定引擎（口径定死，spec §8.2）：problem 查 `user_solved_problems` 是否存在 (user,platform,problem_key)
  （布置前 AC 也算，R7-A）；count 查 `submit_logs` verdict='AC' 且 time∈[start_at,due_at) 的
  `COUNT(DISTINCT (platform,problem_key))` ≥ target_count；manual 只看 checks；**人工确认优先**，
  撤销确认（删除 checks 行）后回到自动判定。自动结果不落库（R20-A），查询时惰性计算 + 60s 有限 TTL 缓存；
  个人进度缓存 key 含 userId、聚合统计 key 用 taskId+target，手动确认/归档后精确失效（不 SCAN）。
- 接口（全部登录态，手写 handler）：`GET /v1/core/task/{list,detail,stats,export,badge,archive/detail}`、
  `POST /v1/core/task/{create,update,archive,manual-check}`、`GET /v1/core/admin/task/list`（管理员）。
  修改任务 = 旧任务归档 + 新建任务；归档写 `task_snapshots` 快照，归档任务不进列表/红点；
  CSV 导出 UTF-8 BOM 流式，列名/行数与 stats 同口径（行数 = 对象成员数）。
- 权限矩阵（spec §3.2/§8.3）：学生仅个人任务；组长（学生）仅本队；助教仅自己选班班（class/user 对象）
  且不能建团队对象/手动确认越出本人选班班；管理员/教师全部对象；手动项只能教师/助教/管理员创建；
  手动确认仅教师/助教（限本班）/管理员；统计/导出 = 教师/助教/管理员（助教可看全站，R17）。
- 跨模块：`contracts.OrgBridge` 新增组织只读能力（GetUserOrg/GetUserOrgs/ListClassMembers/ListTeamMembers/
  GetClassBrief/GetTeamBrief），由 user 模块实现；core_data 不直接 JOIN users/classes/teams。
  目标成员按当前班级/团队**实时解析**（后进班/进队自动纳入，R9）。
- 数据同步时间：任务列表/详情/统计返回 `dataSyncedAt`（`spider_sync_statuses.last_success_at` 最大值）。
- 并发安全（P0 复核修复）：归档/修改/人工确认入口统一在事务内先对 `tasks` 行 `SELECT ... FOR UPDATE`，
  锁内重读 items/targets、构建快照并写 `task_item_checks`：归档前提交的确认一定进入快照，
  归档后到达的确认返回 409，杜绝「人工确认落在快照构建与归档提交之间」导致旧完成记录丢失。
  集成测试含并发 Archive × ManualCheck 压力用例与「在途人工确认持锁时归档必须等待」的确定性回归用例。
- 单测：判定引擎表驱动（布置前 AC / 窗口 AC / 窗口外不计 / 过期 / 人工覆盖优先 / 撤销回自动 / 力扣拒绝）、
  权限矩阵逐角色、缓存 key 红线、统计百分比、快照序列化 roundtrip；集成测试（-tags=integration）覆盖
  真实 PG 下的窗口边界 [start,due)、人工覆盖、归档快照转班可查、导出与统计同口径。

## 未发布（二期 B2：团队申请制）

二期「教学组织与任务系统」第二个 PR：按 spec §7 把邀请制团队重做为**申请制**，0008 迁移落 teams /
team_members / team_applications，并给出团队统计、红点读/清与管理员治理接口。

- 迁移 `0008_teams.sql`：`teams`（name/intro/announcement/leader_id/status active|disbanded）、
  `team_members`（PK(team_id,user_id)，`user_id` 唯一 = 一人一队）、`team_applications`
  （`viewed_by_applicant` 红点、pending 部分唯一、reviewer/reviewed_at）；索引含
  `uq_teams_name_active`（LOWER(name) 仅 active）、`idx_teams_leader(leader_id) WHERE status='active'`、
  `uq_team_app_pending`；Up/Down 成对、幂等、StatementBegin/End + post-check DO；migrations_test 增加 0008 清单断言。
- 团队服务重写（`app/user/internal/service/team.go` + `team_rules.go`）：申请制入队（无邀请/无黑名单，被拒/被移出可再申请）、
  一人一队、含队长 ≤10 人、申请中不占名额；审批用事务 + `teams` 行 `SELECT FOR UPDATE` 校验人数，并发双审批不超员；
  解散/移出/退出同事务删除 team_members 行，解散额外取消该队 pending；组长必须先转让才能退出；解散需输入队名二次确认。
- 接口（全部登录态，手写 handler）：`GET /v1/user/team/{list,detail,my,applications,badge}`、
  `POST /v1/user/team/{create,apply,apply/review,member/remove,leave,owner/transfer,disband,update,applications/viewed}`。
  红点：组长看该队待审批数，其他人看「我的申请已处理且未读」数；读/清接口一并提供。
- 团队统计：本周 AC 合计 / 人均 AC（生涯合计 ÷ 成员数，向下取整）/ 本周活跃人数 / 成员生涯 AC 合计；
  跨模块通过 `contracts.CoreBridge.GetUserACStats` 最小新增（SQL 留在 core_data，口径与排行榜一致；
  未改 ranking 的 mode=team，团队榜仍由 B5 重写）。
- 后台治理（供 B6 包装）：`GET /v1/user/admin/team/list`、`POST /v1/user/admin/team/{disband,member/remove}`（仅管理员）。
- 权限：教师（role3）对团队只读；非组长不能审批/移人/转让/解散；管理员可看全部团队并强制解散/踢人（不能踢组长）。
- 单测：校验/权限/状态机/统计聚合/错误识别表驱动；集成测试（-tags=integration，真实 PG16）覆盖
  建队→申请→审批→满员拒绝→重复审批→移出→退出→转让→解散→解散后可入新队、并发双审批、同人被两队并发审批、教师只读/管理员治理。
- openapi.yaml 新增 17 条团队/后台路径与 Team/AdminTeam tag。

## 未发布（二期 B1：身份与组织）

二期「教学组织与任务系统」第一个 PR：role3 教师、学号双格式、班级、名单导入、认领注册、初始管理员与
后台用户管理落地；旧分组（groups/group_invites/users.group_id）按 spec §13.1 下线。

- 迁移 `0007_org_classes_roster.sql`：新增 `classes` / `roster_batches` / `roster_entries`；`users` 增加
  `student_id_7` / `student_id_10`（成对 + 换算 CHECK + 部分唯一索引）、`class_id` / `elective_class_id`
  （FK ON DELETE SET NULL）、`status`（active/left/graduated/disabled）、`is_test`；role CHECK 由 pg_constraint
  精确定位后放宽到 0–3；删除 `users.group_id` 与旧 `groups` / `group_invites` 表。Up/Down 成对、幂等、
  含 StatementBegin/End 与 post-check DO 块；migrations_test 增加 0007 清单断言并白名单化旧表 DROP。
- 权限：`permission.RoleTeacher=3`（`RoleName` 0 学生 / 1 助教 / 2 管理员 / 3 教师）；`auth.Session` 新增
  `IsTeacher` 与 `CanManageBulletin/CanViewAllStats/CanCreateClassTask/CanExportClassData/CanExportOwnData/
  CanAccessAdmin/CanReviewCulture/CanPublishCulture/CanManageUsers/CanBindOJ` 等能力方法，附 0/1/2/3 表驱动测试。
- 学号纯函数 `ToStudentID10` / `ToStudentID7` / `NormalizeStudentNo`：`0256853 ↔ 2202506853`、
  `0246853 ↔ 2202406853`，处理全角数字、Excel 文本前缀与 6 位数值丢前导 0。
- 新公开接口 `POST /v1/user/auth/claim-register`（学生认领：名单匹配 + 姓名精确 + 双写学号 + 条目标记 claimed；
  per-IP 5 次/分钟内存限流；失败写 operation_logs）。登录白名单 8 → 9，`cmd/server/app_test.go` 同步。
- `POST /v1/user/auth/register` 改为教师专用：只认 `system_configs.register.invite_code.teacher`（可用
  `TEACHER_INVITE_CODE` 启动播种一次），创建 role3；删除 env 回退与旧学生邀请码，旧学生码单测必失败。
- 初始管理员：启动时按 `BOOTSTRAP_ADMIN_USERNAME` / `BOOTSTRAP_ADMIN_PASSWORD` 幂等创建 role2（已有管理员则跳过，
  日志不打印密码）。
- 名单导入：`POST /v1/user/admin/roster/preview`（multipart，xlsx/csv、BOM/GBK、≤5MB、≤2000 行、重复学号整批拒绝）、
  `commit`（{batchId,markLeft}）、`batches`、`template`；CLI `go run ./cmd/roster-import -conf <dir> -kind admin|elective -term 2026-1 -file <名单>`。
- `GET /v1/user/auth/me` 增加学号/行政班/选班班/学院/专业/状态/is_test；新增后台接口 `GET /v1/user/admin/user/list`、
  `POST /v1/user/admin/user/update-org`（角色/状态变化 token_version+1 强制重登）、`POST /v1/user/admin/user/reset-password`。
- 教师禁绑 OJ 三处 + 兜底：core_data `SetSpider`、user 插件 `AuthorizeCode`、core_data 首次同步自动建绑定均拒绝 role3，
  `contracts.ValidatePluginToken` 再兜底；`PluginTokenInfo` 增加 RoleID。
- 依赖：`github.com/xuri/excelize/v2`（BSD-3-Clause，解析 xlsx）与 `golang.org/x/text`（BSD-3-Clause，GBK）。
- deploy：`.env.example` 删除 `REGISTER_INVITE_CODE`，新增 `TEACHER_INVITE_CODE` / `BOOTSTRAP_ADMIN_USERNAME` /
  `BOOTSTRAP_ADMIN_PASSWORD` / `UPLOAD_DIR`；`preflight.sh` 改校验教师邀请码（不要求旧变量）。
- 旧 groups 下线后：旧 `/v1/user/group/*`、`/v1/user/team/*` 路由不再注册（团队功能由 B2 重做）；排行榜团队模式暂时返回
  空列表（B5 重写）；比赛按组筛选暂时忽略 GroupId（B2/B5 重接）。

已知 spec 歧义（已在 PR 描述中标注）：

- spec §5.2 roster_entries.claim_status CHECK 只有 pending/claimed/left，但 §5.3/§5.4 要求「未标离校时只置 absent」；
  0007 按后者把 absent 纳入 CHECK。
- spec §5.1「选班名单列：学号或姓名」：实现为姓名-only 行在行政班名单中按姓名唯一匹配补全学号，找不到/重名整批拒绝。
- 教务真实导出格式未知：解析按模板列名（学号/姓名/学院/专业/行政班/学期）实现，**上线前必须用真实名单抽样验证**。
## 未发布（阶段 2：claim-code 授权码轮询兜底）

真实浏览器验收发现授权页 postMessage 可能回传不到脚本（0.1.2/0.1.3 均复现），新增按 state 领取授权码的兜底通道：

- 新增无 Cookie 接口 `GET /v1/user/plugin/luogu/claim-code?state=<43 字符 base64url>`：读取 authorize-code 签发时额外写入的 Redis `luogu:plugin:authorize-code-by-state:<state>` → code 映射（TTL 与授权码一致 2 分钟），用 Lua GET+DEL 原子领取，只能领一次；领取到后仍按原逻辑去 /token 一次性消费。
- 响应：200 `{"code":"<授权码>"}`；未生成/已领取/已过期 404 `{"code":404,"message":"尚未生成授权码"}`；state 非法 400；进程内防爆破限流（state 2 r/s + 客户端 IP 10 r/s）超限 429。
- 鉴权：加入登录白名单（恰好 8 项）；GET 是安全方法，无需 CSRF bypass。不改变 authorize-code / token 原逻辑，纯 Redis、不新增表。
- 单测：领取成功 + 重复领取 404、过期 404、state 非法 400、限流 429/窗口计数、白名单恰好 8 项。

## 未发布（阶段 2：插件同步生命周期 4 条 P1 修复）

按部署前独立复核（P1-1~P1-4）修复同步生命周期边界：

- **P1-1 撤销授权终止在途会话**：user 模块 Revoke 成功后通过窄接口 `service.ClientSyncSessionRevoker`（core_data coreBridge 实现）终止该用户该平台活跃同步会话——会话状态标记 terminated（done=1，保留 5 分钟供 Status 读取）、清 active/cooldown；Page/Status 每次请求还 fail-closed 校验 Redis 撤销标记（`luogu:plugin:authorization:revoked:<id>`），命中时 Page 返回 `SESSION_TERMINATED`。
- **P1-2 冷却语义修正**：创建会话不再写 5 分钟冷却，正常完成/失败终止也不写冷却；`nextAvailableAt` 即为当前时间，首次全量完成后可立刻开始下一次增量同步（断点仍在 platforms 表）。
- **P1-3 空历史账号可完成**：洛谷 `remote_count=0` 且第 1 页（0 条记录）直接判定 `remote_end`，不再落进 LAYOUT_CHANGED。
- **P1-4 done 会话 Status 可读**：`authorizeSession` 拆分 token/TTL/撤销校验，Status 对 done/terminated 会话放行只读并返回 `done=true` + 最终 `completionReason`，保证最终页响应丢失时可幂等恢复；Page 仍拒绝 done/terminated。
- 单测：撤销/终止/done 三态 Page 拒绝矩阵、nextAvailableAt 立即生效、空历史完成判定、done Status 幂等回复、撤销后按 user+platform 去重终止会话。

## 未发布（阶段 2：部署探活 4 条）

- `deploy/scripts/deploy-release.sh` 的 `check_health` 新增 4 条阶段 2 断言（沿用现有 style 与失败即自动回滚语义）：
  ① 授权页 GET /plugin/sync/authorize（写死 state/code_challenge/platform/oj_uid/client_kind/client_version/risk_version）→ 200 且 body 含 postMessage；
  ② GET /api/user/plugin/luogu/authorizations 未登录 → 401；
  ③ POST /api/core/spider/luogu-sync/start 无 Header → 400/401/403 且 body 为 JSON（不是 nginx HTML），打印 code；
  ④ GET /userscript/jufe-algo-sync.meta.js → 200 且 Content-Type 含 application/javascript、响应头含 expires 或 Cache-Control。
- 入口地址沿用 HTTPS 443 优先、未启用 HTTPS 回退明文站点端口的既有做法。

## 未发布（阶段 2：力扣抓取加固）

- 力扣公开接口新增 429/403 识别与指数退避：1s → 2s → 4s 封顶（带 0~250ms 抖动），单请求最多尝试 3 次；遇到网络错误同样按退避重试。
- 新增全局限速令牌桶（默认 ≤30 req/min，可用环境变量 `LEETCODE_GLOBAL_RATE_LIMIT_PER_MIN` 调整，上限 120），与既有 2 并发信号量叠加使用。
- 连续 3 次 429/403 打 Error 日志告警（疑似限流/风控），成功一次即清零。
- 错误文案区分「仅支持力扣中国站 leetcode.cn（不支持国际站 leetcode.com）」与「用户不存在或资料未公开」；明写 leetcode.com 的输入在入口直接拒绝。
- 注释补充口径：最近提交时间只精确到最近 30 条提交（降级时 15 条纯 AC），更早提交时间不抓取。
- 单测：429/403 分类、退避序列与抖动、限速配置解析、429/403 重试到成功、连续 429 放弃并触发告警计数、401 不重试、两类错误文案。

## 未发布（阶段 2：洛谷服务端抓取下线与解析保留）

按 v5 §6.7（D9）把洛谷/QOJ 的服务端提交抓取彻底下线，只保留浏览器插件同步与用户名解析。

- `spider.IsServerSyncEnabled` 新增 `DisabledServerSyncPlatforms`（洛谷 + QOJ），两个平台**硬返回 false，不依赖 oj.env**；cron / 手动刷新 / 重试 / RebuildAll 继续复用同一过滤入口，全部跳过。
- 删除 `luogu.go` 的账号密码登录、图形验证码与第三方 OCR（api.alistgo.com）链路及对应单测；只保留判题状态 / 34 种语言映射等纯函数供插件同步复用；`FetchSubmitLog` 改为明确 fail-closed（服务端抓取已下线）。
- 洛谷用户名→UID 解析（GET /v1/core/spider/luogu/resolve-user 与绑定时自动归一）保留 1 分钟缓存 / 500 条上限 / 1 r/s 每用户限流，新增显式开关 `LUOGU_RESOLVE_USER_ENABLED`（默认开；设 0/false/no/off 则返回 LUOGU_RESOLVER_DISABLED）。
- 绑定/刷新/重试提示文案统一为「服务端抓取已下线，浏览器同步插件已上线，请安装插件同步」；换绑仍明确提示旧数据已清理。
- `conf/oj.env` 禁止出现 `LUOGU_USERNAME/LUOGU_PASSWORD/QOJ_USERNAME/QOJ_PASSWORD`：preflight.sh 新增发布前拦截，oj.env.example / DEPLOYMENT.md / QUICKSTART.md / AGENTS.md 同步更新。
- 单测：禁用平台清单与 IsServerSyncEnabled（即使配置凭据也 false）、洛谷 Provider fail-closed、状态/语言映射、解析开关关闭返回明确错误。

## 未发布（阶段 2：插件同步 3 接口与 Redis 状态机）

新增 PR2-3 洛谷/QOJ 浏览器插件同步后端（`app/core_data/internal/service/client_sync.go`），从 goalgo 移植 Redis Lua 状态机，落库裁剪为 JUFE 两张真实数据表。

- 3 个无 Cookie 接口：`POST /v1/core/spider/luogu-sync/start`（Header X-Jufe-Plugin-Token）、`GET .../status` 与 `POST .../page`（Header X-Jufe-Sync-Session）；登录白名单仍是恰好 7 项，CSRF 精确豁免沿用 B2 的 3 条 `POST /v1/...` pattern。
- Redis 状态机：issuance 重放（同 authorization+request_id 返回同一 session，不轮换 token）、active 忙判定（2 分钟无进展按 abandoned 可替换）、5 分钟 cooldown、30 分钟会话 TTL（status 续期）、restart≤3、分页回执幂等（client_sync_page_receipts 主键 + digest 不一致触发 restart）。
- 页校验：洛谷 per_page≤20 / records≤20 / remote_count≤10,000,000 且页内条数必须与远端总数一致；QOJ per_page≤100 且 has_next 时满页；单会话≤500 页 / ≤20000 条，超出终止并保留断点（completion_reason=page_limit）。
- 落库：只写 submit_logs（ON CONFLICT DO NOTHING 幂等）+ user_solved_problems（复用 solvedProblemsIncrementalStatements 增量重算）；完成时更新 platforms 断点/完成时间并写 spider_sync_statuses=success，不写 last_started_at，不写 user_platform_stats / user_platform_daily_stats 与 goalgo 的 4 张汇总表。
- 审计：每次 start 写 client_sync_audits（retention_until=now+7d，终态更新 success/terminated/failed），完成时 operation_logs 写一条 plugin_sync 摘要（只含 authorizationID/platform/ojUID/sessionID/inserted/remoteCount，禁止 token/Cookie/HTML）。
- 换绑/解绑/删号：purgeUserPlatformDataTx / PurgeUserDataTx 同事务清理插件授权 + 审计 + 分页回执；事务提交后 best-effort 清 Redis 活跃会话、token、cooldown 键。
- 单测：状态机纯函数（冷却错误映射、断点/remote_end 判定、restart 触发、会话反序列化）、页大小/字段/重复条数校验、洛谷与 QOJ 判题/语言映射、审计摘要白名单、写入表白名单扫描（禁止 goalgo 汇总表）。

## 未发布（阶段 2：插件授权接口与三重鉴权）

阶段 2 洛谷/QOJ 浏览器同步插件的后端授权域（PR2-2）：新增 5 个手写 HTTP 接口与 `plugin_authorizations` 数据访问层，并把「登录白名单 + CSRF 精确豁免 + 被豁免接口不读 Cookie」三重鉴权落点写死。

- 新增 `POST /v1/user/plugin/luogu/authorize-code`（Cookie 会话）：校验平台 / OJ UID / client_kind / client_version / 风险确认 / risk_version / scope / PKCE S256 challenge / state，生成 2 分钟一次性授权码（Redis 键只存 sha256）。
- 新增 `POST /v1/user/plugin/luogu/token`（无 Cookie）：登录白名单 + CSRF 精确豁免；Lua 原子 GET+DEL 消费授权码，校验 state 与 PKCE verifier，签发 90 天 device_token（库里只存 `sha256:`+hex），内置进程内兜底限流。
- 新增 `GET /v1/user/plugin/luogu/authorizations`（本人设备列表）、`GET /v1/user/admin/plugins/authorizations`（教练/管理员分页 + keyword + status + platform）、`POST /v1/user/plugin/luogu/revoke`（authorizationId 或 all，只撤本人）。
- 撤销 = DB `revoked_at` + Redis `luogu:plugin:authorization:revoked:<id>`（TTL = max(剩余有效期, 30 分钟)）；`contracts.UserBridge` 新增 `ValidatePluginToken`（scope → 存在性 → 撤销 → 过期 → 风险版本，fail-closed，成功后更新 last_used_at），`app/core_data` 的 bridge holder 同步透传。
- 三重鉴权：`app/common/utils/auth` 新增 4 个 operation 常量（Token + 同步 Start/Status/Page）；`cmd/server/app.go` 白名单恰好 7 项（3 公开登录 + 4 插件/同步），并对 3 条插件 POST 注册 CSRF 精确豁免（后端真实 `/v1/...` 路径）+ 单测守卫。
- 单测：PKCE 正反例、授权码一次性、撤销/过期/风险版本状态矩阵、token 限流、Cookie 接口登录/角色门禁、白名单恰好 7 项、CSRF pattern 精确匹配（token 放行 / revoke 仍 403）。

## 未发布（AI 浏览器测试 P1 缺陷修复）

- 修复后台「抓取数据审计」丢失平台名/用户名/状态/最近成功时间/本次抓取与跳过条数/审计口径的问题：`SpiderAudit` 的计数聚合改为先 Scan 到临时结构再合并回审计项，避免 GORM `Scan` 的 ScanInitialized 路径把已赋值的平台/状态/时间字段整体清零；聚合查询失败不再静默吞掉，改为返回明确错误。新增单测守护「计数合并不清空已赋值字段」。
- 发布探活新增 `/userscript/not-found.meta.js` 必须返回 404 的检查（与前端 Nginx `/userscript/` 精确 404 配置配套），避免阶段 2 未上线时 404 回归成 200 HTML 而被静默放过。

## 未发布（角色编号互换：教练/教师=1、管理员=2）

- 角色编号按负责人要求互换：**0=普通用户（不变）、1=教练(教师)、2=管理员**（原为 1=管理员、2=教练）。新增 `0004_swap_role_ids.sql` 数据迁移：goose 默认单事务内把存量 `users.role_id` 与 `operation_logs.operator_role`（历史审计行的操作者角色快照）按 1↔2 互换，并做 0/1/2 取值后置校验；线上唯一有效用户 Mrldr 迁移后仍是管理员（新 `role_id=2`）。
- 后端常量与所有硬编码同步：`app/common/permission`（`RoleCoach=1`、`RoleAdmin=2`）、AI 周报/日报角色判断、角色列表接口与 `deploy/scripts/init-admin.sh`（提升管理员写 `role_id=2`）；权限判断仍一律走强类型能力方法，不按数字大小假设权限高低。
- **必须与前端 `fix/swap-role-ids` 同批发布**：Redis 登录会话里的 `roleId` 是登录时快照，迁移不会改写；发布后所有已登录用户（尤其管理员/教练）需退出重新登录，否则旧会话仍会按旧编号判定权限。

## 未发布（阶段 1：力扣中国站接入与洛谷底座）

新增力扣中国站（仅 `leetcode.cn`）零假行支持与洛谷/QOJ 阶段 2 浏览器同步底座，已有 5 个 OJ 的数据口径保持不变。

### 新增力扣中国站
- 新增 `0002_leetcode_and_platform_stats.sql` 迁移：5 张核心业务表的 `platform` CHECK 放宽纳入 `LeetCode`（按 `pg_constraint.conkey` 精确替换 + `NOT VALID`/`VALIDATE CONSTRAINT`，不阻塞并发读写），新增零假行双汇总表 `user_platform_stats`（生涯总提交 / AC 提交 / 去重 AC / 明细来源）与 `user_platform_daily_stats`（每日提交数，约 365~700 行/活跃用户），并为阶段 2 插件预留 `platforms.client_sync_head_submit_id` 断点列。
- 力扣爬虫走公开免登接口：1 次日历 GET（增量窗口 90 天）+ 1 次合并 GraphQL POST（生涯汇总 + 最近 30 条全状态提交）；`recentSubmissions` 不可用时自动降级为最近 15 条 AC 并记 `recent_logs_source`；判题状态与语言编码使用两张独立静态映射表，未知状态落 `UNKNOWN`，绝不误标 AC。
- 统计口径：热力图 / 周期统计 / 排行榜基于双汇总表，生涯 AC 与已抓明细取 `GREATEST` 防重复计数；成就统计合并生涯 `total_submits`/`ac_submits`，深夜 / 时段 / 当日欧皇 / 独享 AC 分钟等时序成就显式排除力扣；平台明细与抓取审计只展示真实生涯数，不伪造推算值。
- 力扣周赛公开接口只有官方排名与积分、没有单场过题数，比赛记录 `AcCount` 一律记 0（保留官方 `Rank`/`TotalCount`），不再把积分显示成「通过 N 题」。

### 洛谷 / QOJ 底座
- `spider.IsServerSyncEnabled` 收口「平台是否具备服务端抓取能力」：没配 `oj.env` 公共账号的洛谷/QOJ 不再挂 `pending_full_sync`，也不会每小时误触发全平台全量重爬；手动刷新与失败重试对无凭据平台直接友好返回、不入队，永久错误按 asynq `SkipRetry` 归档。
- 洛谷/QOJ 换绑 / 解绑在单个事务内清理 5 张业务表（`submit_logs`、`user_solved_problems`、`user_platform_stats`、`user_platform_daily_stats`、`contest_participations`）并刷新统计缓存；洛谷新增 34 种语言映射与 `resolve-user` 用户名转 UID 接口。

## v2.0.0（底座全面重构）

趁着线上还是空库，把整套后端从“重型微服务骨架”彻底改成了适合单机小团队的精简架构。内部部署方式和表结构不兼容旧版，但对外接口路径和前端页面功能保持兼容。

### 架构瘦身
- 以前拆出来的双进程（`wust-user` + `wust-core-data`）、空转 API 网关、内部 gRPC、Consul 和明文 8088 站点全部下线，合成**单个 Go 进程 `jufe-algo`**（只听本机 `127.0.0.1:8000`），启动装配改成直观的 Go 构造函数，并在 CI 里加了 AST 测试守住模块边界。
- 以前的两个库（`algo_user` + `algo_core_data`）合并为**单库 `algo`**，删用户时能在同一个数据库事务里清干净所有关联记录，不再留孤儿数据。
- 停用线上 GORM `AutoMigrate`，换成 **`pressly/goose/v3`** 管理版本化 SQL 迁移（启动带锁自动执行），补齐了全部唯一约束、覆盖索引和部分索引。
- 线上最终精简为 **Nginx + 1 个 Go 程序 + 2 个容器（PostgreSQL 16 和 Redis 7）**，除 Nginx 443/80 外全部锁死在 `127.0.0.1`。

### 登录与安全
- 彻底废掉浏览器 `localStorage` 存 360 天 JWT 的做法，改为 **HttpOnly Cookie（`jufe_sid`）+ Redis 服务端会话**（`alexedwards/scs/v2` + 官方 `goredisstore`），30 天绝对过期 / 7 天不活跃过期，外加 Go 标准库防跨站（CSRF）。
- 重写强类型权限方法，修掉“管理员编号比教练小导致发不了公告”的历史坑；通过 `token_version` 实现改密码、改角色、删号后旧登录态**秒级全设备失效**。
- 全站白名单砍到只剩登录、注册、退出登录；删掉代码里写死的默认邀请码，改成环境变量 `REGISTER_INVITE_CODE` 初始化；给密码哈希日志、整页提交日志和数据库原始报错全面脱敏。

### 队列与爬虫
- 用 **Redis + `hibiken/asynq`** 替换掉停更的旧 RabbitMQ 客户端并下线 RabbitMQ 容器，自带失败指数退避重试和死信归档。
- 5 个 OJ 平台（CodeForces / AtCoder / NowCoder / LuoGu / QOJ）全面加固：统一 30 秒超时、修掉洛谷/QOJ 持锁发网络请求的问题、单行解析出错不再毁整批、给 QOJ 加翻页上限、统一归一化判题结果（`AC`/`WA`/…）。
- 过题汇总表 `user_solved_problems` 与流水表 `submit_logs` 在同一个事务里更新；改绑 OJ 账号不再提前删旧数据，撞名安全回滚，正在抓取时改绑会自动补跑全量同步。

### 性能提升
- 个人周期统计从串行跑 16 条 SQL 合成 **1 条 `FILTER` 聚合 SQL**（走覆盖索引），数据库报错不再当成 0 写进缓存。
- 热力图统一按北京时间（`Asia/Shanghai`）自然日分组；全站成就快照改纯 SQL 聚合 + `singleflight`，消除大内存 OOM 风险。
- 新增单请求批量排行榜接口 `/v1/core/statistic/ranking`，消灭前端按人数循环发请求；平台明细改查去重过题表；删掉越存越大的 ZSet 缓存和全库 `SCAN`。

### 运维与文档
- Nginx 加上登录/注册和普通 API 限流及安全响应头；发版脚本 `deploy-release.sh` 支持发前备份、真实 401 探活和失败自动回滚。
- 数据库备份改成单库压缩归档（留最近 5 份且 7 天内）并预留阿里云 OSS 钩子；Redis 锁定 `512MB + noeviction`，每 10 分钟定时巡检 80% 内存水位。
- 升级到 Go 1.26.11 修复已知漏洞，CI 补齐 `govulncheck`、`gitleaks`、`shellcheck` 和文档防回潮门禁；重写 README、QUICKSTART、LICENSE 和 `openapi.yaml`。

## v1.1.5

- 新增用户和核心数据操作日志查询接口。
- 新增 `feature_snapshots` 表与快照接口，支持训练周报和全站成就解锁比例快照（自动保留 30 天并清理旧行）。
- 发布备份超过默认 2048MiB 时自动清理更旧备份。
- 补充统计口径和抓取审计差异说明；比赛排名补上 `username` 字段；优化 CodeForces 排名缓存和 30 分钟冷却保护。

## v1.1.3

- 收紧后台角色与密码管理：不能直接授管理员、不能改管理员角色或自降角色、本人改密必须验旧密码、管理员不能重置其他管理员密码。
- 群发消息权限改为实时查数据库角色，避免旧令牌权限残留。

## v1.1.2

- 补齐团队生命周期：新增队长转移接口，保留退出和解散接口。

## v1.1.1

- 修复成就、团队、消息、统计相关的前后端对接与数据边界问题。

## v1.1.0

- 新增成就徽章、训练周报、团队看板、训练画像、OJ 同步状态与抓取可观测接口。
