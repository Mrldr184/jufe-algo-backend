# 附录 B · 前端业务主流程与代码边界审查

> ⚠️ **历史文档（2026-12-06 旧前端审查）**：旧前端将被 greenfield 重写；本文只作业务知识/设计系统/风险证据。新架构见 00/03/08。

> 审查对象：`juxfe-algo-frontend/`（只读；未改任何源码、未 git 写、未连生产）。
> 审查日期：2026-12-06。审查人：frontend-auditor（Team 成员）。上游设计稿：[00-契约与架构重构总纲](../00-契约与架构重构总纲.md)、前序契约审查 [20-前后端契约审查与整改方案](../../调研-2026-12-05/20-前后端契约审查与整改方案.md)。
> 证据口径：`文件:行号` 取自当前 main（前端 `298d93b` 之后、二期 F6 已合入）。标「待核实」的是本轮无法在不跑集成环境的前提下证实的推断。
> 读者：Lead（写综合审查/风险清单/前端改造清单）+ 契约 v2 实施者。

---

## 0. 结论速览（12 条）

1. **前端 HTTP 边界是好的**：全站只有 `src/utils/http.ts` 一个 axios 实例、`src/utils/api.ts` 一个 DTO 层，页面/组件里 **0 处** fetch/axios/`/api/` 字面量（grep 实测）。所以 v2 换传输层有**唯一收口点**——这是本次重构最大的有利条件；问题全部集中在 api.ts 内部与「页面里的业务规则」。
2. **api.ts 是 5910 行单文件、125 个方法、219 个手写 DTO、100 行 `any`、7 种响应解包形状**（信封 `{code,message,data}` / 扁平 `{success,...}` / 裸 JSON / `{code:0,data}` / `{data:{data:[],total}}` 双层 / `body.code` 为字符串 `\"0\"` / blob）与 **3 套错误判定**（`api.ts:46`、`:2565`、`:2572`）。契约 v2 若不在同一 PR 里拆掉它，后面每个域都要重复改 7 次。
3. **前端承载了大量后端业务规则**：训练画像/成就徽章（`utils/trainingStatus.ts:141-240`、`utils/v11Features.ts:437-1053`）、任务目标权限矩阵（`components/task/TaskTargetPicker.vue:278-320`）、导出同构校验与平台白名单（`utils/exportQuery.ts:143-185`）、学号 7/10 位换算（`utils/admin.ts:143-161`）、任务/Culture 全部长度上限（`utils/taskDraft.ts:110-186`、`views/Culture/Form.vue:303-337`）。这些规则**双份维护**，改后端不改前端就漂移。
4. **成就体系把业务真相放在浏览器**：永久解锁 key 存 `localStorage["wust-achievements:<userId>"]`（`views/Profile.vue:1097-1127`），后端只存快照（`:1202-1227`）。换设备/清缓存 = 成就丢失；后端无法据此判定。这是「业务规则应在后端/契约层」的最典型一条。
5. **无服务端状态缓存**：没有 vue-query/swr，同一份数据被多个页面各自拉（heatmap 4 处、platformPeriod 4 处、spider.status 4 处、statistic.ranking 4 处、period 3 处，实测清单见 §1.6）；`App.vue` 在登录态变化时并发打 6 个接口（`:362-367`）。后果：口径漂移 + 后端缓存穿透 + 切页白屏。
6. **存在真实性能缺陷：全站动态 N+1**。`views/AllActivities.vue` 对每条提交串行 `await API.user.profile.getById(item.userId)`（`:173-190`、`:227-249`），每页最多 50 条 → 最多 50 个串行请求；且游标用「最后一条 time」（`:214`），同秒记录会重复/漏项。
7. **权限只在后端落地、前端只做隐藏，但隐藏规则散落且不一致**：`isStaff` 在 7 个文件里各自定义（App.vue/Culture.vue/Culture/Form.vue/Rank.vue/Tasks.vue/Tasks/Detail.vue/Teams/Detail.vue），全仓 42 处角色判断；「文化荣誉/置顶」用 `isAdmin||isTeacher`（`Culture/Form.vue:223-224`，把助教排除），而文化审核又允许助教（`router/index.ts:28-37`）——同一角色在不同页能力不一致，需产品确认（待核实）。
8. **有页面用错误文案判断状态**：`views/Tasks/Detail.vue:901` 用正则 `/无权|权限|非创建者/` 匹配后端中文 message 决定是否渲染 403 页 → 后端改一个字，前端 403 页失效。v2 problem+json 的 `code` 正好可以消掉它。
9. **轮询/定时器质量两极**：`views/MyExports.vue:231-247/310-317`（只在进行中轮询 + `document.hidden` 暂停 + unmount 清理）是**全站唯一标准实现**，应作为 v2 `export-jobs` 轮询模板；反例是 `views/ChangeProfile.vue:1047-1078`（for 循环 40×3s 阻塞轮询、卸载只 clearTimeout 不 resolve，promise 悬挂）与 `views/Profile.vue:2091-2113`（1s interval 只为刷新倒计时）。
10. **v2 契约有 4 个硬阻断点**：① 路由 ID 正则 `:id(\d+)`（`router/index.ts:149/155/181/187/213`）+ 全站 `Number(route.params.id)` 假设 int 主键；② 全站时间按 unix 秒解析（`utils/date.ts:9/43-105` 及 12 个 format 函数）；③ 分页全部 `page/pageSize`（排行榜、后台、任务、文化、公告），导出域唯一的 `limit/offset`（Contest）；④ 无 CSRF 头（grep 0 处）而 v2 非安全方法要求 `X-CSRF-Token`。
11. **前端 CI 没有任何契约/生成物校验**：`.github/workflows/ci.yml` 只有 gitleaks/npm ci/audit/shellcheck/check-docs/lint/format/test/build；`package.json` 无 openapi-typescript/openapi-fetch/vue-query。v2 的「生成类型替换手写 DTO」必须同时加 CI diff 门禁，否则一定漂移（00 总纲 §8.2 已写，现状 0 落地）。
12. **测试基座尚可但覆盖错位**：42 个 vitest 文件 / 368 用例 / 5342 行；**纯函数覆盖不错**（pluginSync/rank/date/exportQuery/taskDraft），但 **api.ts 5910 行只测了 `apiCall`+`normalizeApiError` 两个函数**（`utils/__tests__/api.test.ts:1-166`）；user(auth/profile/plugin/message/classes)、statistic、spider、bulletin、export **五个域无契约测试**，而这五个恰是 v2 迁移风险最高的域。

---

## 1. 审查方法与量化基线

### 1.1 方法与边界

| 项 | 做法 |
| --- | --- |
| 只读边界 | 未修改 `juxfe-algo-frontend/`、未 git 写、未 ssh、未跑集成测试；只跑 `grep/wc/sed/node` 静态统计（脚本在系统临时目录，不落仓库） |
| 覆盖面 | 40 个 views + 28 个 components + 31 个 utils/ts + router + store + 42 个测试文件；35 个有 API 调用的页面全部读过（另 5 个为纯壳/复用组件） |
| 未覆盖 | .vue 模板逐行视觉审查（归 DESIGN_SYSTEM 验收）、public/userscript 脚本内部实现、后端实现细节（后端审计员负责）、运行时真机行为（未连环境） |
| 量化脚本 | 按缩进解析 api.ts 对象树；API 方法 → 视图引用做全仓反查；测试用例 `grep -c "it(\|test("@ |

### 1.2 规模基线（src 共 156 个 ts/vue、52673 行）

| # | 文件 | 行数 | 性质 |
| --- | --- | --- | --- |
| 1 | src/utils/api.ts | 5910 | 手写 DTO + 全部接口（待拆） |
| 2 | src/views/Profile.vue | 4917 | 个人主页（heatmap/成就/平台明细/比赛/团队/同步） |
| 3 | src/views/Rank.vue | 1785 | 排行榜 + 班级详情 + 团队详情（6 块） |
| 4 | src/views/ChangeProfile.vue | 1711 | 我的资料（6 段 + scrollspy） |
| 5 | src/views/Tasks/Detail.vue | 1575 | 任务详情/判定/统计/导出/归档快照 |
| 6 | src/views/Dashboard/Statistics.vue | 1483 | 旧版全站统计（/statistics 复用） |
| 7 | src/views/Dashboard/System.vue | 1434 | 旧版运维（缓存/邀请码/操作日志/spider） |
| 8 | src/App.vue | 1159 | 壳 + 导航 + 4 个红点 + 公告条 |
| 9 | src/utils/v11Features.ts | 1080 | **成就规则 ~600 行 + 团队看板计算** |
| 10 | src/views/Teams/Detail.vue | 1003 | 团队详情（20 处角色判断） |
| 11 | src/views/Dashboard/Users.vue | 866 | 后台用户管理（学号二次确认/临时密码） |
| 12 | src/views/Home.vue | 793 | 首页（7 个并发请求） |
| 13 | src/views/Dashboard/Bulletin.vue | 788 | 公告管理 |
| 14 | src/views/Culture/Honors.vue | 762 | 荣誉墙 |
| 15 | src/views/Teams.vue | 734 | 团队列表/创建/申请 |
| 16 | src/views/Contest.vue | 729 | 比赛（赛程/我参加的） |
| 17 | src/views/Culture/Detail.vue | 661 | 文章详情 + 审核入口 |
| 18 | src/views/Tasks.vue | 660 | 任务列表（mine 循环取页） |
| 19 | src/components/task/TaskTargetPicker.vue | 642 | **任务目标权限矩阵（前端）** |
| 20 | src/utils/pluginSync.ts | 627 | 插件授权纯函数（含 snake_case 兼容） |
| 21 | src/components/export/ExportDialog.vue | 591 | 导出弹窗（同步/异步双通道） |
| 22 | src/views/Culture.vue | 589 | 文化列表（5 栏目 + 我的投稿） |
| 23 | src/views/Dashboard/Roster.vue | 576 | 名单导入 |
| 24 | src/views/Dashboard/Teams.vue | 551 | 后台团队治理 |
| 25 | src/views/Dashboard/Classes.vue | 527 | 后台班级管理 |

> 判据：**单文件 >400 行 = 已超 00 总纲 §4.1 的后端目标线；前端有 20 个文件超过它**，其中 6 个 >1000 行。拆分不是风格问题，是 v2 逐域迁移的物理前置（见 §4.5）。

### 1.3 api.ts 定量基线（一个文件 = 一座待拆的「契约石山」）

| 指标 | 值 | 说明/证据 |
| --- | --- | --- |
| 总行数 | 5910 | 其中 **2630 行（44.5%）是类型/辅助函数**；`export default class API` 从 `:2629` 起 |
| 顶层域 | 3 | `static user`(:2630)、`static admin`(:3676)、`static core`(:4040) |
| 子域 | 24 | user 8 / admin 5 / core 11（明细见 §4.2） |
| 方法总数 | 125 | 42 + 16 + 67 |
| 手写 DTO | 219 | 203 `export interface` + 16 `export type`（`:39-2600`） |
| any | 100 行 / 101 次 | 其中 45 处是 `[property: string]: any` 逃生舱；全仓 any 109 行，api.ts 占 92% |
| apiCall 包裹 | 112 处（94 个 `apiCall<` + 18 个 `apiCall(`） | 其余 13 个方法手写 try/catch（auth.login/register、bulletin.list、export 域等） |
| 直接 httpClient.* | 126 处 | 同一文件两套写法并存 |
| 错误处理 | 16 个 `catch (error`；`normalizeApiError` 14 处、`logApiError` 16 处 | 失败一律降级为中文 message，页面无法按 code 分支 |
| 未被任何页面调用 | **10 个方法** | `profile.delete`、`profile.updateNickname`、`role.list`、`role.setUserRole`、`message.conversations/thread/send/markRead/unreadCount`、`statistic.teamPeriod`（严格调用式反查 = 0 次） |

### 1.4 视图/组件基线

| 指标 | 值 | 证据 |
| --- | --- | --- |
| views / components | 40 / 28 个 .vue | 最大 Profile 4917、最小 StatisticsOverview 11（纯壳） |
| 有 API 调用的页面 | 35/40（另 5 个无自有 API：NotFound / StatisticsOverview / Culture/Review / Dashboard/Culture / Dashboard/Layout） |
| 五态使用 | EmptyState 26 / ErrorState 30 / LoadingState 26 / **NoPermission 1** | components/states/*；无权限态只有 Tasks/Detail 用，Teams/Detail、Culture 等自造只读文案 |
| KeepAlive | 5 个（Home/Contest/Training/Rank/CoachOverview） | `App.vue:233`、`:191-194` |
| 激活刷新 | `useActivationRefresh` 5 处（60s 节流） | `utils/activationRefresh.ts:10-25`；Home:737、Rank:1375、Contest:635、Training:206、CoachOverview:361 |
| 定时器 | setInterval 7 处 / setTimeout 11 处 | Profile 2/2、ChangeProfile 0/3、MyExports 2、Home 1、Contest 1、Contest/Details 1（明细见 §5） |
| DOM 事件监听 | App.vue 3 个（keydown/click/resize，`:572-574`，卸载 `:586-590` 清理） | ChangeProfile 的 scroll/IntersectionObserver 在 `:1327`、卸载 `:1427` |
| 存储依赖 | localStorage 6 类 key（主题、成就、改密次数、spider 刷新完成、anno 死代码） | 见 §5 问题 P1-3 |

### 1.5 测试与路由基线

| 指标 | 值 |
| --- | --- |
| 测试文件 / 用例 / 行数 | 42 / 368 / 5342（占 src 10.1%） |
| mock 方式 | 7 个文件 `vi.mock("../http")`（admin/contest/culture/problem/task/team + api.test） |
| 组件测试 / E2E | **0 / 0**（无 @vue/test-utils、无 Playwright/Cypress） |
| 路由记录 | **42 条**（含 1 redirect、1 个 404 兜底） |
| 懒加载 | 全部 `import()` 动态加载（`router/index.ts:43-305`） |
| CI 门禁 | gitleaks → npm ci → npm audit → shellcheck → check-docs → lint → format:check → test → build（`.github/workflows/ci.yml`） |

### 1.6 同一份数据的多页面重复拉取（无缓存证据）

| API | 调用方页面（数量） |
| --- | --- |
| `statistic.heatmap` | Home / Training / Profile / Dashboard.Statistics（4） |
| `statistic.platformPeriod` | Home / Training / Profile / ChangeProfile（4） |
| `spider.status` | Home / Training / Profile / ChangeProfile（4） |
| `statistic.ranking` | Home / Rank / CoachOverview / Dashboard.Statistics（4） |
| `statistic.period` | Home / Profile / Dashboard.Statistics（3） |
| `submitLog.getById` | Home / Training / Profile / AllActivities（4） |
| `profile.getById` | Profile / AllActivities / Contest（3） |
| `culture.badge` | App.vue(侧栏红点) / Culture / Dashboard.Home / CultureReviewQueue（4） |
| `team.my` | App.vue / Profile / ChangeProfile / Teams / TaskTargetPicker（5） |
| `task.list` | Tasks / MyTasksCard（2） |

> 对应 v2 方案：`00 总纲 §5.1` 引入 @tanstack/vue-query，上述 10 条是第一批收益点；同时说明**后端这些接口都是「按 userId 查聚合」**，一旦前端加缓存，失效策略要跟「同步完成」事件联动（现在靠 `localStorage["wust-spider-refresh-done"]` 手工广播，见 §3-flow 5）。

---

## 2. 路由-页面-角色权限矩阵

### 2.1 守卫与 meta（唯一真相源）

| 守卫 | 判定 | 落点 | 证据 |
| --- | --- | --- | --- |
| 全局 `beforeEach` | `meta.public` 放行；否则 `await userStore.ensureInitialized()`，失败跳 `/login?redirect=` | 全部非 public 路由 | `router/index.ts:349-360` |
| `adminGuard` | `userStore.isAdmin`（roleId===2） | 挂 `/dashboard` 父路由 `beforeEnter` | `:16-25`、`:197` |
| `teacherGuard` | `isAdmin \|\| isCoach \|\| isTeacher` | `/coach/overview`、`/culture/review` | `:28-37`、`:119`、`:139` |
| `meta.public` | 仅 `/login`、`/register` | 壳不渲染（`App.vue:331`） | `:76-87` |

**关键事实：42 条路由里只有 3 条挂了角色守卫**（dashboard 父级、coach/overview、culture/review）。其余页面「登录即可见」，页面内的管理员/教师能力**只靠按钮隐藏**，由后端 403 兜底（与 AGENTS.md §九一致，但意味着前端拿不到任何权限元数据）。

### 2.2 路由 × 页面 × 守卫 × 导航 × 主要 API

| 路由 | name | 页面 | 守卫/meta | 导航入口 | 主要 API | 实际可达性 |
| --- | --- | --- | --- | --- | --- | --- |
| `/` | Home | Home.vue | 登录 | 侧栏·浏览 | statistic.period/platformPeriod/heatmap/ranking、submitLog、contest.calendar/list、spider.status、task 卡、bulletin | 全部登录用户 |
| `/training` | Training | Training.vue | 登录 | 侧栏·浏览 | statistic.heatmap/platformPeriod、submitLog、spider.status | 全部 |
| `/profile` | Profile | Profile.vue | 登录 | 无（头像/榜单/团队/动态进入） | profile.getById/list、statistic.period/heatmap/platformPeriod/platformDetail/explanation、submitLog、contest.list、spider.status/job/update/audit、snapshot.save、achievement.globalSnapshot、team.detail/my/ofUser | 全部；`?id=` 他人主页 |
| `/changeProfile` | ChangeProfile | ChangeProfile.vue | 登录 | 侧栏·我的 | profile.update/changePassword、spider.status/set/update/unbind/job/resolveLuoguUser、statistic.platformPeriod、plugin.listAuthorizations/revoke、team.my | 本人 |
| `/allActivities` | AllActivities | AllActivities.vue | 登录 | 侧栏·全站 | submitLog.getById（游标）+ 每用户 profile.getById（N+1） | 全部 |
| `/statistics` | Statistics Overview | StatisticsOverview.vue → Dashboard/Statistics.vue | 登录 | 侧栏·全站 | statistic.period(-1)/heatmap/ranking/explanation、profile.list | 全部（旧版全站统计页） |
| `/login` | Login | Login.vue | **public** | 未登录自动跳转 | auth.login | 公开 |
| `/register` | Register | Register.vue | **public** | 登录页 tab | auth.claimRegister（学生）、auth.register（教师） | 公开 |
| `/rank` | Rank | Rank.vue | 登录 | 侧栏·全站 | statistic.ranking(user/class/team)、classDetail、classTeams、task.targetSummary | 全部 |
| `/teams` | Teams | Teams.vue | 登录 | 侧栏·全站 | team.list/my/applicationsViewed/apply/create | 全部 |
| `/teams/:id` | TeamDetail | Teams/Detail.vue | 登录 | 无（列表/资料/空间位） | team.detail/apply/review/leave/removeMember/transferOwner/disband/update、admin.team.* | 全部（写操作按 myStatus+角色） |
| `/my-exports` | MyExports | MyExports.vue | 登录 | 侧栏·全站 | exportRecords.jobs/downloadJob | 本人导出 |
| `/coach/overview` | CoachOverview | CoachOverview.vue | **teacherGuard** | 空间位「全组」(staff) | statistic.ranking(mode=user, classId) | 教师/助教/管理员 |
| `/culture` | Culture | Culture.vue | 登录 | 侧栏·全站 | culture.list/honors/myArticles/badge/remove | 全部 |
| `/culture/new` | CultureCreate | Culture/Form.vue | 登录 | 文化页按钮 | culture.create/assetUpload | 全部（学生→待审） |
| `/culture/review` | CultureReview | Culture/Review.vue | **teacherGuard** | 文化页「审核」按钮 | culture.reviewList/badge/review（组件内） | 教师/助教/管理员 |
| `/culture/honors` | CultureHonors | Culture/Honors.vue | 登录 | 文化页 tab | culture.honors/honorCreate/Update/Delete、profile.getByName | 全部；编辑仅 `isAdmin\|\|isTeacher` |
| `/culture/:id(\d+)` | CultureDetail | Culture/Detail.vue | 登录 | 列表进入 | culture.article/like/favorite/remove/review | 全部（审核按钮 staff） |
| `/culture/:id(\d+)/edit` | CultureEdit | Culture/Form.vue | 登录 | 详情「编辑」 | culture.article/update | 作者/管理角色（后端判） |
| `/favorites` | Favorites | Favorites.vue | 登录 | 侧栏·我的 | culture.favorites/favorite | 本人 |
| `/tasks` | Tasks | Tasks.vue | 登录 | 侧栏·我的 | task.list(scope=mine/created)、task.badge | 全部（学生「我创建的」只含自建） |
| `/tasks/new` | TaskCreate | Tasks/Form.vue | **登录（无角色守卫）** | 任务页按钮 | task.create/detail、classes.list、team.*、profile.*（选择器） | ⚠️ 学生也能进（可给自己/本队布置），权限靠 TaskTargetPicker+后端 |
| `/tasks/:id(\d+)` | TaskDetail | Tasks/Detail.vue | 登录 | 列表进入 | task.detail/stats/archiveDetail/archive/manualCheck/export | 目标成员/创建者/管理角色（403→归档快照回退） |
| `/tasks/:id(\d+)/edit` | TaskEdit | Tasks/Form.vue | 登录 | 详情「编辑」 | task.detail/update | 创建者/管理角色（后端判） |
| `/dashboard` | Dashboard | Dashboard/Layout.vue + Home.vue | **adminGuard** | 侧栏·管理（仅管理员） | culture.badge、roster.batches(failed) | 仅管理员 |
| `/dashboard/roster` | DashboardRoster | Roster.vue | adminGuard | 后台卡片 | roster.preview/batches/template | 管理员 |
| `/dashboard/roster/:batchId(\d+)` | DashboardRosterPreview | RosterPreview.vue | adminGuard | 列表进入 | roster.batch/commit | 管理员 |
| `/dashboard/classes` | DashboardClasses | Classes.vue | adminGuard | 后台卡片 | classes.list、admin.classes.create/update/remove/merge | 管理员 |
| `/dashboard/users` | DashboardUsers | Users.vue | adminGuard | 后台卡片 | admin.user.list/updateOrg/resetPassword、classes.list、message.broadcast | 管理员 |
| `/dashboard/teams` | DashboardTeams | Teams.vue | adminGuard | 后台卡片 | admin.team.list/disband/memberRemove、team.detail | 管理员 |
| `/dashboard/culture` | DashboardCulture | Culture.vue（复用队列） | adminGuard | 后台卡片 | culture.reviewList/review/badge | 管理员 |
| `/dashboard/tasks` | DashboardTasks | Tasks.vue | adminGuard | 后台卡片 | admin.task.list、task.archive | 管理员 |
| `/dashboard/teachers` | DashboardTeachers | Teachers.vue | adminGuard | 后台卡片 | admin.user.list(roleId=3)/updateOrg/resetPassword | 管理员 |
| `/dashboard/user` | — | redirect → `/dashboard/users` | adminGuard | — | — | 兼容书签 |
| `/dashboard/system` | System | System.vue | adminGuard | 后台卡片（旧版） | system.getRegisterInviteCode/updateRegisterInviteCode/operationLogs、core.operationLogs、spider.audit/health/jobs/retry、statistic.cacheStatus/clearCache/explanation、profile.list | 管理员 |
| `/dashboard/bulletin` | DashboardBulletin | Bulletin.vue | adminGuard | 后台卡片（旧版） | bulletin.list/get/create/update/delete | 管理员 |
| `/bulletin` | Messages | Bulletin.vue | 登录 | 侧栏·全站 | bulletin.list/get | 全部；**私信 UI 已下线为「建设中」**（`:66-69`），4 个私信 API 成死代码 |
| `/contest` | Contest | Contest.vue | 登录 | 侧栏·浏览 | contest.calendar、contest.list、profile.getById | 全部 |
| `/contest/:id` | Contest Details | Contest/Details.vue | 登录 | 比赛列表进入 | contest.ranking | 全部 |
| `/plugin/sync/authorize` | PluginSyncAuthorize | plugin/SyncAuthorize.vue | 登录（全局守卫） | 油猴脚本弹窗 | plugin.authorizeCode | 被脚本 window.open；直接访问提示「请从插件面板打开」 |
| `/:pathMatch(.*)*` | NotFound | NotFound.vue | 登录 | — | — | 兜底 404 |

### 2.3 导航入口 vs 路由（差异清单）

| 差异 | 证据 | 影响 |
| --- | --- | --- |
| 侧栏「全组」入口用 `isStaff` 控制，**不在 navGroups 里**（独立空间位按钮） | `App.vue:51-59`、`:237-238` | 学生看不到 → 与 teacherGuard 一致 ✅ |
| 「后台管理」只对 `isAdmin` push 到 navGroups | `App.vue:496-506` | 与 adminGuard 一致 ✅ |
| 文化审核入口在文化页内，不在侧栏 | `views/Culture.vue:424` | 与 teacherGuard 一致 ✅ |
| 「我的收藏」是文化收藏（旧 OJ 收藏 /star 仍占位假数据） | `router/index.ts:160-166`；docs/02 BIZ-19 | 入口语义已收窄 |
| 旧版后台三页（statistics/system/bulletin）挂 `/dashboard/*`，但 `/statistics` 复用 `Dashboard/Statistics.vue` | `router/index.ts:259-271`、`:70-75` | 学生可看全站聚合统计（只读）；该页叫「数据统计」不是后台页，但组件属后台目录 → 代码边界混乱 |
| 42 条路由只有 3 条有角色守卫 | §2.1 | 其余页面权限全靠「按钮藏起来 + 后端 403」 |

### 2.4 前端权限判断：重复、分散、口径不一致

| 问题 | 证据 | 影响 |
| --- | --- | --- |
| `isStaff = isAdmin\|\|isCoach\|\|isTeacher` **在 7 个文件各写一遍** | App.vue:238、Culture.vue:257、Culture/Form.vue:222、Rank.vue:749、Tasks.vue:230、Tasks/Detail.vue:693、Teams/Detail.vue:559 | 改一次要改 7 处；已出现语义分叉（见下两行） |
| 「荣誉长文/置顶」= `isAdmin\|\|isTeacher`（**排除助教**） | `Culture/Form.vue:223-224`、Honors.vue 同 | 与文化审核（助教可用）口径矛盾；需产品确认（待核实） |
| 团队「教师只读」/后台「解散/踢人」分别用 `isTeacher`、`isAdmin`+leader 判断 | `Teams/Detail.vue:557-565`、`:640-655`；`Teams.vue:371-373` | 规则散在 20 处模板 v-if，无 `canXxx` 能力函数 |
| 任务「手动项」权限 = `canUseManualTaskItems(roleId)` | `utils/task.ts:193`；`Tasks/Form.vue:220`、`Tasks/Detail.vue:785` | 学生不能建手动项；校验函数里再当越权判一次（`taskDraft.ts:110`） |
| 任务目标权限矩阵整套在前端 | `TaskTargetPicker.vue:278-320` | 与后端二次校验必须逐条对齐，否则「UI 能点、后端 403」；规则改一处要改两处 |
| 全站**唯一**服务端下发权限位：任务详情 `detail.canManage` | `Tasks/Detail.vue:789` | v2 应推广为能力字段（`can_manage`/`can_review`）而非前端推断 |
| roleId 数字只出现在 `utils/role.ts`（合规） | `utils/role.ts:20/23/26` | AGENTS 约定达成 ✅ |

---

## 3. 前端业务主流程（17 条）

> 阅读约定：每条给「入口 → API → 状态 → 五态 → 失败/边界 → 竞态/轮询/定时器 → 依赖的后端口径」。
> 「五态」= 空 / 加载 / 错误 / 无权限 / 长文本（DESIGN_SYSTEM §5.3）。

### F1 登录 / 会话恢复 / 401 统一跳转

- **入口**：`/login`（`Login.vue:88-138`）；任何页面首次进入由全局守卫 `ensureInitialized()`（`router/index.ts:349-360`）。
- **API 链**：`POST /api/user/auth/login`（密码先前端 SHA-256，`Login.vue:112-117`）→ 成功后 `force` 重拉 `GET /api/user/auth/me`（`stores/user.ts:71-95`）→ `GET /api/user/profile/get-by-id` 补 spiders/links（`:58-65`）→ `window.location.replace(redirect 或 roleLandingPath(roleId))`（`Login.vue:131-134`）。
- **状态**：Pinia `useUserStore`：`isLogin/isAdmin/isCoach/isTeacher/info/authUser`，角色换算只在 `applyAuthUser` 做一次（`stores/user.ts:47-55`）；Cookie 由后端 HttpOnly 维护，前端不碰 token。
- **五态**：提交中按钮禁用；错误走 `Toast.stdResponse` + 卡内 hint；无整页错误态。
- **失败/边界**：① 登录前 `browserCookieAvailability()` 三重检测（https/开关/可写，`utils/cookie.ts:26-62`），**http 页面直接拒绝登录**（`Login.vue:94-110`）——本地 `npm run dev`（`vite.config.ts:35-44` 无 https）会命中这条，实际开发如何登录**待核实**；② 登录成功但 Cookie 未落地时给专门文案（`:124-129`）；③ `safeRedirectPath` 只允许站内相对路径，防开放重定向（`cookie.ts:65-70`）。
- **竞态/定时器**：`initPromise` 并发去重（`stores/user.ts:33/73/90-92`）；401 拦截器 300ms 防抖跳转（`http.ts:24-26/72-90`），豁免 4 个公开路径（`:16-21`）。
- **依赖后端口径**：`/auth/me` 返回 `roleId`（数字）+ `studentId7/10`、班级字段；前端 `toUserProfile` 对缺字段兜底成空串/0（`stores/user.ts:9-18`）。
- **问题**：登录态恢复会额外打 2 个请求（me + profile），而 Profile 页又会再打一次 profile；改密后前端靠 `localStorage["wust-password-change-count:userId"]` 记次数（`api.ts:32-37`）。

### F2 学生认领注册 / 教师邀请码注册

- **入口**：`/register` 两个身份 Tab（`Register.vue:68-97`）。
- **API**：学生 `POST /api/user/auth/claim-register`（`api.ts:2730-2801`）；教师 `POST /api/user/auth/register`（`:2665-2729`）。
- **状态**：本地 `studentForm/teacherForm`；成功后 `submitted=true` 切成功态（EmptyState + 去登录），不自动登录。
- **五态**：卡内 ErrorState（`Register.vue:99-101`）；空/加载由 `wait` 控制按钮；无权限态不适用（公开页）。
- **失败/边界**：校验顺序被刻意与后端 400 对齐（`Register.vue:103-151`：学号 7/10 位 → 姓名 → 用户名 → 密码≥8 → 两次一致）；认领成功文案按 `classAssigned/electiveAssigned` 四种组合（`:153-159`）——即「班级是否带出」的业务语义在前端组织。
- **竞态**：无轮询；重复提交靠 `wait`。
- **依赖后端口径**：**claim-register 响应是「扁平 + code」的第三种形状**：`api.ts:2785` 判 `Number(body.code)===0`，再从 `body.userId/classAssigned/electiveAssigned` 读（`:2786-2796`），不是 data 信封。
- **问题**：密码 SHA-256 无盐（`utils/hash.ts:8-10`，遗留 FE-07 已记录）；学号 7/10 位规则与换算在前端有第二份（`utils/validate.ts:9`、`utils/admin.ts:143-161`）。

### F3 我的资料（账户 / 学籍班级 / OJ 绑定 / 改密 / 偏好 / 隐私）

- **入口**：`/changeProfile`，6 段 scrollspy + hash 深链（`ChangeProfile.vue:602-613`、`:1189-1338`）。
- **API**：`profile.update`（昵称/邮箱/头像）、`profile.changePassword`、`spider.status` + `statistic.platformPeriod`（OJ 行，`:908-937`）、`spider.set/update/unbind/job/resolveLuoguUser`、`plugin.listAuthorizations/revoke`、`team.my`。
- **状态**：账户表单本地 `formData`（保存才提交）；学籍班级**只读**，直接读 `userStore.authUser` 的 `classCollege/classMajor/className/electiveClassName`（`:735-762`），不单独请求；OJ 行由 `boundPlatformMap + spiderStatuses + platformPeriods` 三份数据拼（`:809-906`）。
- **五态**：OJ 段 `ojLoading/ojError/ojLoaded`（`:791-793`）；插件设备段 `pluginLoading/pluginError`（`:1082-1086`）；空态显示「未绑定」行；无权限态无（本人页）。
- **失败/边界**：洛谷用户名非数字时先调 `resolveLuoguUser` 换 UID（`:939-962`）；力扣输入用 `Link.parseLeetCodeUsername` 拦 leetcode.com 与非法 slug（`utils/link.ts:67-79`）；解绑/换绑都会刷新 `refreshProfile + loadOjData + plugin 列表`（`:964-1028`）。
- **竞态/定时器**：「全部同步」是 `for(40){await 3s; spider.job}` 的阻塞轮询（`:1047-1064`）；onBeforeUnmount 只 `clearSyncTimer`（`:1078`）——**挂起的 await 永不 resolve**（见 §5 P2-2）。
- **依赖后端口径**：`spider.status` 的 `status/isStale/lastSuccessAt`、`platformPeriod` 的 `ac.total` 直接决定 OJ 行「已同步/AC 数」；头像以 **base64 dataURL** 塞进 `profile.update` JSON（`:664`），不是 multipart。
- **问题**：偏好/隐私两段是**静态文案，无任何读写**（`:512-535`、`:537-552`）——「隐私设置」在 UI 上像功能、实际不存在；改密无最小长度校验（仅非空，`:1135-1158`），与注册页口径不一致。

### F4 插件授权页（油猴脚本弹窗）

- **入口**：脚本 `window.open("/plugin/sync/authorize?state=...&code_challenge=...&platform=LuoGu|QOJ&oj_uid=...")`（`utils/pluginSync.ts:10-29`）。
- **API**：`POST /api/user/plugin/luogu/authorize-code`（`api.ts:3612-3630`）；成功后 `postMessage({type:"jufe.sync.authorized",state,code})` 回传 opener（`SyncAuthorize.vue:204-213`）。
- **状态**：`phase: idle/ready/submitting/success/failed`；`params/parseFailure/hasOpener`。
- **五态**：非法 query / 非弹窗打开 / 正常三段（`SyncAuthorize.vue:13-40`），每段都有明确出口；无 loading 骨架（页面极轻）。
- **失败/边界**：PKCE `S256 + 43 位 base64url`、state 16~256、ojUid 正则、clientKind=`userscript`、scope=`oj.sync`、client_version/risk_version ≤32 —— **前端把后端的校验规则抄了一遍**（`pluginSync.ts:218-354`，注释自认「与后端 plugin_authorization.go 保持一致」）；opener origin 白名单三值精确匹配，禁止 `*`（`:44-71/503-516`）。
- **竞态**：无轮询（契约 v1 的 claim-code 轮询在脚本侧，不在本页）。
- **依赖后端口径**：授权码 2 分钟一次性、返回 `{code,state,expiresAt,scope}`，前端兼容 camel/snake（`pluginSync.ts:590-607`）；**站点 origin 硬编码** `PLUGIN_AUTH_ORIGIN = "https://47.98.117.254"`（`:407`）——换域名/本地调试即失效（P1）。
- **问题**：授权页仍是旧 CSS 变量（`--background-color-1` 等，`SyncAuthorize.vue:50-58`），属未重画页面；安全上可接受。

### F5 插件同步状态展示与「全部同步」轮询

- **入口**：资料页「安全 → 浏览器同步插件」段（`ChangeProfile.vue:1081-1127`）；Profile 页 OJ 平台行「刷新」。
- **API**：`spider.update(userId, platform)` 返回 `jobId` → `spider.job(jobId)` 轮询 → 终态后重拉 `spider.status` / `statistic.platformPeriod`。
- **状态**：`activeSpiderJob`（Profile）、`syncingAll`（ChangeProfile）；设备授权列表 `pluginAuthorizations` 由 `plugin.listAuthorizations` 归一（`api.ts:3631-3654` + `pluginSync.ts:554-588`）。
- **五态**：插件设备段 loading/error/空（「暂无授权设备」）；同步中按钮文案「同步中」。
- **失败/边界**：403（如学生看 culture.badge）用前置角色判断规避（`App.vue:289-292`）；`spider.job` 失败即 break（`ChangeProfile.vue:1052-1053`）。
- **竞态/定时器**：Profile 用 `setInterval(load, 2000)` 并在终态 `stopSpiderJobPolling`（`Profile.vue:2115-2153`）——比 ChangeProfile 健壮；**两处实现不统一**（一个 interval+终态停止，一个 for+await+悬挂）。
- **依赖后端口径**：`job.status ∈ queued/running/success/failed`、`currentPlatform`、`error`；插件设备状态由前端按 `revokedAt/expiresAt` 推导（`pluginSync.ts:538-545`）——后端未下发 status 字段。
- **问题**：Profile 同步成功后写 `localStorage["wust-spider-refresh-done"]` 让 Home 跨标签页刷新（`Profile.vue:2128-2140` + `Home.vue:707-718`）——**用浏览器存储当跨页事件总线**，v2 应换 query 缓存失效。

### F6 首页（战报 / 热力图 / 最近提交 / 近期比赛 / 排行 / 我的任务 / 同步时间）

- **入口**：`/`（KeepAlive）。
- **API（7 个并发 + 1 卡）**：`statistic.period(userId)`、`statistic.platformPeriod`、`submitLog.getById(userId,-1,20)`、`contest.calendar`（空则 `contest.list` 兜底）、`statistic.ranking(mode=user,pageSize:3)`、`statistic.heatmap(isAc=false, 400 天)`、`spider.status`（`Home.vue:552-698`）+ `MyTasksCard` 的 `task.list(scope=mine,pageSize=50)`。
- **状态**：每块独立 `*Loading/*Error`；`periodChoice`（today/week/month/year/all）只切本地字段，不重新请求（`:292-338`）。
- **五态**：未绑定 OJ 的 onboarding 空态（`:284-285`）、加载、错误（各卡 ErrorState）、无权限不适用；长题号省略+title。
- **失败/边界**：热力图过滤 `count>0`（`:681`）；比赛先取赛历、空则回落旧 `contest.list` 并标注来源（`:436-441/607-642`）；`safeContestUrl` 只放行 http(s)（`:496-501`）。
- **竞态/定时器**：`clockTimer = setInterval(60s)` 只为「即将开始/进行中」文案（`:718-724`），卸载清理（`:110-113`）；KeepAlive 激活 60s 节流刷新（`:737-748`）；跨标签页 `storage` 事件刷新（`:707-718`）。
- **依赖后端口径**：`contest.calendar.phase` 由服务端算（前端不推算，`Contest.vue:250-253`）；`period.ac.*`、`spider.status.lastSuccessAt`。
- **问题**：首屏 7 请求无优先级/无分层骨架；「我的任务」卡再 `task.list`，与任务页重复。

### F7 训练页

- **入口**：`/training`（KeepAlive）。
- **API**：`statistic.heatmap(isAc=false)`、`statistic.platformPeriod`、`submitLog.getById(limit=1)`、`spider.status`（`Training.vue:82-160`）。
- **状态**：热力图/平台卡/趋势卡各自 loading；趋势卡是「建设中」空态（`:49-51`，不放假图表）。
- **五态**：Empty/Error/Loading 齐全；平台行按 `PLATFORM_ORDER` 固定 6 行（`:68-80`）。
- **失败/边界**：热力图区间统一走 `utils/statistics.ts` 的 `buildHeatmapRange()`（受后端 `MAX_HEATMAP_DAYS=400` 约束，`utils/date.ts:59/71-83`）。
- **竞态**：无轮询；激活刷新 60s。
- **依赖后端口径**：AC 率按 `ac.total/submit.total` 前端算百分比（`:57-66`），与 Profile 的 `percentageOrNaN` 是两套实现。

### F8 排行榜（全站用户/班级/团队 × 生涯/本周 + 班级详情 + 团队详情）

- **入口**：`/rank?scope=user|class|team&id=&window=career|week&page=`（URL 可分享，`utils/rank.ts:48-89`）。
- **API**：列表 `statistic.ranking({mode,classId?,teamId?,page,pageSize:20,sort:life|week})`（`Rank.vue:868-890`）；班级详情 `statistic.classDetail` + `classTeams` + `task.targetSummary`（`:1167-1208`）；团队详情 `ranking({mode:team,teamId,pageSize:1})` 取汇总 + `ranking({mode:user,teamId})` 取队内榜（`:1220-1256`）。
- **状态**：`state = parseRankQuery(route.query)` 单向数据流 + `router.push` 改 URL（`:793-821`）；分页服务端，`listTotal` 算总页数（`utils/rank.ts:117-128`）。
- **五态**：列表/班级详情/团队详情三块各有 loading/error/empty；学生可看所有班级（spec §10）；无权限态无。
- **失败/边界**：自定义下拉选项**复用排行榜接口分页抓取**（最多 5 页 ×50 = 250 条，`:924-996`）——没有「班级/团队选项」专用接口；切窗口/翻页用请求 token 防串（`:826/1059/1214`）。
- **竞态**：`listRequestToken/classRequestToken/teamRequestToken` 三套令牌（好实践，可作为全站范式）。
- **依赖后端口径**：`ranking.user.period.ac.thisWeek`、`classDetail.dailyAc/dailyActive`（前端用 `buildRankHeatmap/buildRankActiveChart` 画 SVG 热力图与曲线，`rank.ts:139-236`）；`classType ∈ admin|elective` 文案前端映射（`rank.ts:92-101`）。
- **问题**：本周榜排序依赖后端 `sort=week`；班级详情「任务完成情况」用 `targetSummary` 跨域拼装。

### F9 任务列表

- **入口**：`/tasks`（`Tasks.vue:230-250`）。
- **API**：`task.list(scope=mine, pageSize=50)` **循环取页**（最多 5 页，`:327-344`）；`task.list(scope=created,status,page,pageSize:10)` 服务端分页（`:346-367`）；`task.badge`（`:369-373`）。
- **状态**：`activeScope`（mine/created）→ 子 tab（进行中/已完成/已归档）；学生 created=「我创建的」，staff=「我布置的」（`:232-249`）。
- **五态**：`initialLoading/listError`；空态按 scope 四套文案；红点数字。
- **失败/边界**：mine 取全量是因为「进行中/已完成」要本地切（后端无分组计数）；任务 >250 条会被**静默截断**（`MINE_MAX_PAGES=5`，`:261`），无提示（P2）。
- **竞态**：切 scope 无请求 token，快速切换可能旧响应覆盖（`:379-400`，低风险，有 loading 门控）。
- **依赖后端口径**：`task.status active/archived`、`expired`、`myProgress.doneItems/totalItems`、`dataSyncedAt`（「数据同步于」文案 `utils/task.ts:53-75`）。

### F10 任务详情（自动判定 / 手动确认 / 统计 / 导出 / 归档）

- **入口**：`/tasks/:id`（id 仅接受数字，`router/index.ts:181`）。
- **API**：`task.detail` → 失败时回落 `task.archiveDetail`（归档/已转班成员，`Tasks/Detail.vue:878-920`）；`task.stats`（staff 且 canUseManual，`:932-946`）；`task.manualCheck({done:true/false})`；`task.export`（同步 CSV 流）；`task.archive`（`:947-989`）。
- **状态**：`detail/archivedView/snapshotData/forbidden/stats/manualRecords`。
- **五态**：`loading / loadError（卡内 ErrorState）/ forbidden（**NoPermission 全站唯一使用点**，`:15-22`）/ 归档快照只读视图 / 任务项与统计空态。
- **失败/边界**：403 判定靠**正则匹配中文 message**（`:901`）；归档回退视图把「实时明细」换成「快照冻结 items」（`:727-783`）；手动确认只允许 staff，撤销回自动判定（`:1012-1079`）。
- **竞态**：`watch(route.params.id)` 重置全部状态再拉（`:1091-1103`）——正确；但 `loadDetail` 与 `loadStats` 无 token。
- **依赖后端口径**：`canManage`（服务端权限位）、`myProgress.items`、`stats.byTarget/itemDone`、归档快照 `snapshot.task/members`；导出文件名由后端 Content-Disposition 决定（`api.ts:1441-1464`）。

### F11 任务创建/编辑（三类 item + 粘贴解析 + 目标选择）

- **入口**：`/tasks/new`、`/tasks/:id/edit`（`Tasks/Form.vue`）。
- **API**：`task.create/update/detail`、`problem.resolve`（粘贴解析，`components/task/TaskItemPasteModal.vue`）、`classes.list` / `team.list/my` / `profile.getByName`（目标搜索）。
- **状态**：`targets[] + items[] + startInput/dueInput`（上海时间字符串 ↔ 秒转换，`utils/task.ts:106-140`）。
- **五态**：表单错误 `formError`；分项错误来自 `validateTaskBasic/validateTaskItemDrafts/validateTaskTargetDrafts`（`utils/taskDraft.ts:110-186`）。
- **失败/边界**：**长度/数量上限全在前端**：标题 ≤200、说明 ≤5000、跨度 ≤366 天、item ≤50、target ≤50、手动项标题 ≤200/说明 ≤2000、同题不可重复、学生不得手动项（`taskDraft.ts:110-186`）；粘贴 ≤20 行（`utils/problemPaste.ts:14`）且与已有题目去重（`:80-110`）；平台白名单 5 家（**不含力扣**，`utils/task.ts:47`）。
- **竞态**：`loadTask` 判断 `status!=="active"` 拒绝编辑（`:249-252`）。
- **依赖后端口径**：`errorCode` 中文映射（`problemPaste.ts:7`）；目标类型 `class/team/user` 与「谁可布置」矩阵由前端决定（`TaskTargetPicker.vue:278-320`）。

### F12 团队（列表 / 创建 / 申请 / 详情 / 审批 / 转让 / 解散 / 移出）

- **入口**：`/teams`、`/teams/:id`（`Teams.vue`、`Teams/Detail.vue`）。
- **API**：`team.list(keyword,page,pageSize:10)`、`team.my`、`team.applicationsViewed`（学生看结果）、`team.create/apply`；详情 `team.detail`、`team.review`（组长审批）、`team.transferOwner/removeMember/leave/disband/update`；管理员另有 `admin.team.disband/memberRemove`。
- **状态**：`myData`（team + myRole + stats）+ `myStatus ∈ none/member/leader` 决定按钮（`Teams/Detail.vue:552-565`）；教师只读（`Teams.vue:371-373`）。
- **五态**：我的团队卡 / 列表 / 申请列表各有 loading/error/empty；无权限态用「教师只读」文案代替。
- **失败/边界**：**人数上限 10 前端写死并参与按钮禁用**（`utils/team.ts:12`、`Teams.vue:167/507-521`）；队名 ≤64、简介 ≤500、申请理由 ≤200（`Teams.vue:516-560`）；申请中不占名额的文案（`:303`）。
- **竞态**：写操作后 `refreshAfterAction` 重拉详情 + `emitTeamUpdated()` 刷新侧栏红点（`:604-608`）；无轮询。
- **依赖后端口径**：`myStatus/myApplication.pendingApplications` 由后端给；`stats.weekAc/avgAc/activeMembers/totalAc`；团队空间位在 App.vue 用 `team.my` 再拉一次（`App.vue:256-272`）。

### F13 文化（列表 / 详情互动 / 投稿编辑 / 审核 / 荣誉墙 / 我的收藏）

- **入口**：`/culture`、`/culture/:id`、`/culture/new`、`/culture/honors`、`/culture/review`、`/favorites`。
- **API**：`culture.list(category,page,pageSize:8)`、`honors`、`myArticles`、`badge`、`article`、`like/favorite`、`create/update/assetUpload`、`reviewList/review`、`honorCreate/Update/Delete`、`favorites`。
- **状态**：列表 5 栏目 tab（news/note/gallery/honor/club，`utils/culture.ts:23-36`）；「我的投稿」状态 tab（all/pending/published/rejected，`Culture.vue:246-252`）；详情 `liked/favorited/likeCount` 由接口响应回填（`Culture/Detail.vue:320-360`）。
- **五态**：列表/荣誉/我的投稿三块独立五态；审核队列驳回**必填理由**（`CultureReviewQueue.vue:223-241`）。
- **失败/边界**：**业务上限全在前端**：置顶 ≤3（`utils/culture.ts:14`、文案 `Culture/Form.vue:262-264`）、封面 ≤500KB（`culture.ts:17`）、标题 ≤200、摘要 ≤500、正文 ≤200KB（`Culture/Form.vue:303-337`）、标签 ≤20 个 ×30 字（`culture.ts:156-167`）；荣誉长文仅 `isAdmin||isTeacher`（`Culture/Form.vue:223`）；已发布文章学生编辑后回待审（防先审后改，`:251-264`）。
- **竞态**：`emitCultureUpdated()` 刷新侧栏红点（`Culture/Detail.vue:349`）；详情页无 token，但单资源低风险。
- **依赖后端口径**：`status draft/pending/published/rejected/archived` 的中文与色类在前端映射（`culture.ts:60-90`）；封面 URL 由 `coverAssetId` 拼 `/api/core/culture/asset?id=`（`culture.ts:137-141`）——**资源 URL 形状是前端猜的**。

### F14 我的导出 + 导出弹窗（同步 vs 异步 202）

- **入口**：`/my-exports`、各页 `ExportDialog`（班级详情/团队详情/任务详情/个人主页）。
- **API**：同步 `GET /api/core/export/records`（单人，blob + Content-Disposition，`api.ts:4723-4761`）；异步 `POST /api/core/export/job`（`:4762-4817`）→ `GET /api/core/export/job?id=`（`:4818-4830`）→ `GET /api/core/export/job/file?id=`（`:4866-4903`）；列表 `GET /api/core/export/jobs?limit=20`（`:4831-4865`）。
- **状态**：`jobs/expiredIds/downloadingId/pollingActive`；`isAsync = scope∈{class,team}`（`ExportDialog.vue:234`）决定走同步还是异步——**同一功能两条链路**。
- **五态**：列表 loading/error/空；弹窗 `warning.kind ∈ rate-limited/job-active/too-large/failed`（`:346-366`）；下载 404→标过期、409→提示稍后（`MyExports.vue:270-299`）。
- **失败/边界**：429 读 `Retry-After` 倒计时（`api.ts:1471-1476`、`ExportDialog.vue:267-280`）；413 文案写死「20 万行 / 300 人」（`:213`，后端改上限即漂移）；503 文案「导出暂不可用」（`api.ts:4862`）。
- **竞态/定时器**：**全站最佳实现**：只在存在 queued/running 时 `setInterval(4000)` 轮询、`document.hidden` 暂停、visibilitychange 恢复补拉、卸载全清（`MyExports.vue:223-247/310-329`）；`inflight` 防重入（`:249`）。
- **依赖后端口径**：任务状态 `queued/running/success/failed`（前端注释见 `exportQuery.ts:18`）；过期判定 = 本地 `expiresAt<=now`（`MyExports.vue:186`），**后端没有 expired 状态**；`total` 语义为「本次返回条数」（docs/02 P0-1）。

### F15 比赛 / 赛历

- **入口**：`/contest`（两 Tab：赛程/我参加的，`Contest.vue:277-296`）、`/contest/:id`（站内榜）。
- **API**：`contest.calendar({phase,platform,limit,offset})`、`contest.list({limit,offset})`、`contest.ranking`、`profile.getById`。
- **状态**：`activeTab/calPhase/calPlatform/calPage/minePage`；phase 文案与徽章前端映射（`:391-402`），未知值原样显示不隐藏。
- **五态**：两 Tab 各自 loading/error/empty；首页复用同一接口做「近期比赛」。
- **失败/边界**：**唯一使用 limit/offset 的域**（`:480-484`、`:546-548`），与全站 page/pageSize 不一致；`phase` 由服务端算（v2 值得保留）；`safeContestUrl` 只放 http(s)（`Home.vue:496-501`）。
- **竞态**：`requestToken` 防切 Tab 覆盖（`Contest.vue:304-307`）。
- **依赖后端口径**：`contest_calendar.phase` 五态、`contests` 个人参赛史；两表不混是红线（docs/01 §八）。

### F16 后台 7 页 + 旧后台 2 页

- **入口**：`/dashboard`（adminGuard）→ 7 卡 + 2 旧页（`Dashboard/Home.vue:120-140`）。
- **API**：见 §2.2 表；其中名单导入 `roster.preview(file,kind)` / `roster.commit(batchId)`；班级 `admin.classes.create/update/remove/merge`；用户 `admin.user.list/updateOrg/resetPassword` + `message.broadcast`；团队 `admin.team.list/disband/memberRemove`；文化复用 `CultureReviewQueue`；任务 `admin.task.list + task.archive`；教师 `admin.user.list(roleId=3)`。
- **状态**：待办红点 = 文化待审 + 失败导入批次（`utils/admin.ts:188-192`、`App.vue:304-317`），口径在 AGENTS §九固定；用户改学号二次确认（`Dashboard/Users.vue:238-259`）。
- **五态**：各页表格 loading/error/空；无权限态由路由守卫兜底（不进入页面）。
- **失败/边界**：**上限再次写死前端**：名单文件 ≤5MB（`Dashboard/Roster.vue:272-276`）、模板提示 ≤2000 行（`:16`）、班级名 ≤128（`Dashboard/Classes.vue:310-316`）；学号 7/10 位归一（`admin.ts:169-185`）与二次确认后才提交（`Users.vue:597-645`）。
- **竞态**：写操作后 `emitAdminTodoUpdated()` 刷新红点；页面内不轮询。
- **依赖后端口径**：`user.status ∈ active/left/graduated/disabled`、`roster batch.status ∈ previewed/committed/failed`、`roleId 0-3`——全部前端映射（`admin.ts:39-124`）。
- **问题**：`/dashboard/system` 是旧版运维页，暴露缓存清理、spider retry、邀请码、操作日志（`System.vue:481-720`），仍用旧 UI；与「后台 7 页」并存 → 后台 IA 两套（AGENTS §九已承认过渡）。

### F17 公告 / 消息 / 红点

- **入口**：壳（`App.vue`）：公告条 40px、侧栏 4 个红点（团队/任务/文化/后台）。
- **API**：`bulletin.list(1,1)`（公告条，`App.vue:347-355`）、`team.my` + `team.badge`、`task.badge`、`culture.badge`、`admin.roster.batches(status=failed,pageSize=1)`（`:256-330`）；消息页 `bulletin.list(page,10)` + 内容为空时 `bulletin.get` 兜底（`Bulletin.vue:115-133`）。
- **状态**：`announcement/teamSpace/teamBadge/taskBadge/cultureBadge/adminBadge`。
- **五态**：公告条失败静默（不阻塞壳）；消息页三态齐全；私信为「建设中」空态（`:66-69`）。
- **失败/边界**：badge 接口对学生 403 的规避：文化红点先判角色（`App.vue:289-292`）；管理员红点两次请求 `Promise.all` 后求和（`:304-317`）。
- **竞态/定时器**：**红点只在 onMounted 与登录态变化时刷新**（`:362-367/551-570`），切路由不刷新 → 红点可能长时间陈旧；刷新依赖 4 个自定义事件（team/task/culture/admin todo），写操作页面漏 emit 就漏刷新。
- **依赖后端口径**：红点数字语义（组长待审批/学生申请结果未读/别人布置未完成/文化待审）全部由后端 count 定义，前端只加总（`admin.ts:188-192`）；公告内容为 HTML，前端 `DOMPurify.sanitize`（`Bulletin.vue:110`）。

---

## 4. api.ts 结构分析与拆域方案

### 4.1 物理结构（三段）

| 段 | 行范围 | 行数 | 内容 |
| --- | --- | --- | --- |
| A 公共类型与错误 | 1-2628 | 2628（44.5%） | 219 个 DTO（`:39-2600`）、`stdResponse`（`:39-44`）、`normalizeApiError`（`:46-70`）、归一化函数（culture/task/team/roster/export/plugin 共 20+ 个，`:1243-1580`）、`apiCall`（`:2589-2627`）、业务码判定（`:2565/2572`） |
| B 接口对象 user | 2630-3675 | 1046 | 8 子域 42 方法 |
| C 接口对象 admin | 3676-4039 | 364 | 5 子域 16 方法 |
| D 接口对象 core | 4040-5911 | 1872 | 11 子域 67 方法 |

> 结论：**类型/辅助函数与接口实现各占一半**，却锁在同一文件；且存在模块级循环依赖（api.ts import store，store import api，`api.ts:8` + `stores/user.ts:4`）。

### 4.2 按域统计（方法 / 行 / any / 解包形状 / v2 目标文件）

| 域.子域 | 行范围 | 方法 | any 行 | 解包形状 | 主要遗留问题 | v2 归入 |
| --- | --- | --- | --- | --- | --- | --- |
| user.auth | 2631-2845 | 5 | 6 | 扁平 success + 扁平 code | 手写 try/catch；SHA-256 在 DTO 层做 | api/v2/session.ts |
| user.profile | 2846-3086 | 7 | 4 | 扁平 success | 头像 dataURL；pageNum 参数（`:3072`） | api/v2/users.ts |
| user.role | 3087-3115 | 2 | 0 | 扁平 success | **两方法全站无调用** | 删除 |
| user.team | 3116-3396 | 15 | 0 | 扁平 code（无 data 信封，`:3117-3120` 注释自认） | 15 个动作型方法 | api/v2/teams.ts |
| user.classes | 3397-3416 | 1 | 0 | code + data | 与 admin.classes 分属两域 | api/v2/classes.ts |
| user.message | 3417-3552 | 6 | 0 | 扁平 success | **5 个无调用**（私信 UI 已下架） | 删除/暂停 |
| user.system | 3553-3609 | 3 | 0 | 扁平 success | 旧后台专用 | api/v2/admin.ts |
| user.plugin | 3610-3675 | 3 | 0 | code + data | 归一层在 pluginSync.ts（耦合） | api/v2/plugin.ts |
| admin.team | 3677-3733 | 3 | 0 | code + data | 后台治理 | api/v2/admin.ts |
| admin.task | 3734-3763 | 1 | 0 | code + data | — | api/v2/admin.ts |
| admin.user | 3764-3828 | 3 | 0 | code + data | 角色/学号跨域 | api/v2/admin.ts |
| admin.classes | 3829-3914 | 4 | 0 | code + data | — | api/v2/classes.ts |
| admin.roster | 3915-4039 | 5 | 1 | code + data + Blob | multipart + Blob 模板下载 | api/v2/roster.ts |
| core.culture | 4045-4399 | 17 | 3 | code + data / code + 扁平 | 审核/互动/荣誉/上传混一域 | api/v2/culture.ts |
| core.task | 4400-4717 | 11 | 2 | code + data | 含同步 CSV 流（`:4618-4656`） | api/v2/tasks.ts |
| core.exportRecords | 4718-4903 | 5 | 3 | **裸 JSON + blob + 6 分支列表解包** | 全站最乱：exportPayload（`:1484`）、jobs 6 层判数组（`:4839-4852`） | api/v2/export-jobs.ts |
| core.problem | 4904-4953 | 1 | 0 | code + data | 单条失败不整批失败（`:4910-4915`） | api/v2/problems.ts |
| core.snapshot | 4954-5021 | 2 | 2 | code + data / 自定义 | 快照 payload 为 any | api/v2/snapshots.ts |
| core.achievement | 5022-5048 | 1 | 0 | code + data | 站点统计上下文 | api/v2/statistics.ts |
| core.submitLog | 5049-5071 | 1 | 0 | 裸 data（`:5064-5067`） | 游标=时间戳 | api/v2/submissions.ts |
| core.spider | 5072-5324 | 10 | 1 | code + 扁平 / code + data 混用 | 绑定/同步/任务/审计混一域 | api/v2/spider.ts |
| core.statistic | 5325-5645 | 11 | 0 | code + data；platform-period 为 {code:0,data} 孤儿 | 全站口径入口（heatmap/period/ranking/classDetail） | api/v2/statistics.ts |
| core.contest | 5646-5779 | 3 | 1 | **code 是字符串**（`:5713` 判 !== "0"） | limit/offset | api/v2/contests.ts |
| core.bulletin | 5780-5911 | 5 | 1 | {data:{data:[],total}} 双层 + 字符串 code | 公告/后台公告同域 | api/v2/bulletins.ts |

### 4.3 解包/错误分支全清单（v2 必须一次性消灭）

| # | 形状 | 代表方法（行号） | 前端处理 |
| --- | --- | --- | --- |
| S1 | {code:int,message,data} 信封 | statistic.heatmap/period、task.list/detail、culture.list | `response.data.data`（data.data 7 处） |
| S2 | {success:boolean,message,...} 扁平 | auth.login/me/logout、profile.*、message.*、system.* | `response.data.success`（12 处） |
| S3 | 扁平 {code,message,...字段}（无 data） | claim-register（`:2785-2796`）、team.*（`:3117-3120` 注释明说）、contest.list（`:5713`）、spider.unbind（`:5205`）、culture.assetUpload（`:4366`） | 逐个手写字段读取 |
| S4 | 裸资源 JSON（无信封） | export createJob/job/jobs（doc P0-2；`:1484-1492` exportPayload） | 先猜 body.data 再猜裸体 |
| S5 | {code:0,data} 缺 message | statistic.platform-period（doc §2.1） | 页面按 success 兜底 |
| S6 | {data:{data:[],total,page,pageSize}} 双层 | bulletin.list（`:5781-5810`） | 页面写 `response.data.data[0]`（`App.vue:354`） |
| S7 | blob / multipart | export.records/downloadJob、roster.template、culture.assetUpload、task.export | 三套触发下载（`:2551` triggerBrowserDownload、`:4723`、`:4016`） |
| E1 | 错误判定 A：readBusinessFailure 接受 code=0/"0"/"" + success:false | `:2565-2587` | 2xx 也可能「业务失败」 |
| E2 | 错误判定 B：apiCall catch + normalizeApiError 依次读 message/error/reason/code | `:2589-2627`、`:46-70` | 后端任意字段都能被当文案 |
| E3 | 错误判定 C：导出专用 messageFromBlobError（Blob 里再解析） + retry-after header | `:1426-1440`、`:1468-1489` | 第四套错误通道 |

> 影响：v2 若先把后端改成 problem+json，前端这 3 套错误判定会**同时失效**（读不到 message → 全落 fallback「操作失败」），必须与 client 改造同批上线。

### 4.4 拆域方案（两段式：先机械拆、再换生成类型）

**阶段 A（1.5~2 人日，不改行为，仅拆文件）**

| 新文件 | 承接 | 方法数 | 备注 |
| --- | --- | --- | --- |
| src/api/http.ts | 现 utils/http.ts + apiCall/readBusinessFailure/normalizeApiError | — | 保持 401 逻辑 |
| src/api/session.ts | user.auth | 5 | 登录/SHA-256 保留到 P2 再动 |
| src/api/users.ts | user.profile + user.role | 9 | role 两方法删 |
| src/api/teams.ts | user.team + admin.team + team.of-user | 19 | 团队域完整 |
| src/api/classes.ts | user.classes + admin.classes + admin.roster | 10 | 组织域 |
| src/api/messages.ts | user.message + user.system + bulletin | 14 | 公告与私信 |
| src/api/plugin.ts | user.plugin + pluginSync 归一 | 3 | 插件授权 |
| src/api/culture.ts | core.culture | 17 | — |
| src/api/tasks.ts | core.task + admin.task | 12 | 含导出流 |
| src/api/export-jobs.ts | core.exportRecords | 5 | 单列（v2 试点域） |
| src/api/statistics.ts | core.statistic + achievement + snapshot | 14 | 只读聚合 |
| src/api/spider.ts | core.spider + core.submitLog | 11 | 同步链 |
| src/api/contests.ts | core.contest + problem | 4 | — |
| src/api/index.ts | 默认导出兼容层 API | 0 | **保留 3 个月**，页面零改动 |

- 验收：`npm run test` 全绿 + `npm run type-check` 无新增错误 + 页面 import 路径不变。
- 7 个契约测试直接 import ../api（如 `utils/__tests__/taskApi.test.ts:10`），靠兼容层继续通过。

**阶段 B（随 v2 逐域替换，见 §8.4）**：`src/api/client.ts`（openapi-fetch）+ `src/api/gen/types.ts`（生成）+ `src/api/queries/*.ts`（vue-query）；旧文件按域删除，最后一个域切完删兼容层。

### 4.5 拆域风险

| 风险 | 说明 | 缓解 |
| --- | --- | --- |
| 循环依赖 | api.ts import Pinia store（`:8`），store import api（`stores/user.ts:4`） | 阶段 A 保持同构；阶段 B 把 401 移到 client 拦截器，断开反向依赖 |
| 导出辅助函数多域共用 | filenameFromDisposition/toEpochSeconds/triggerBrowserDownload（`:1426-1490/2551`） | 移到 api/http.ts，导出与任务 CSV 共用 |
| 45 处 index signature 掩盖字段差异 | `api.ts:39-2600` | 阶段 B 生成类型后逐域删除（stdResponse 保留 1 处） |
| 测试路径 | 7 个测试 vi.mock("../http") | 阶段 A 不改 utils/http.ts 路径，新增 api/http.ts 转发 |
| 42 个页面/组件调用点（35 views + 7 components） | import API from "@/utils/api" / api.ts 被 54 个文件 import | 阶段 A 用 api/index.ts 默认导出，零改动 |

---

## 5. 代码边界问题清单（P0~P3）

> 级别定义（针对本次「业务+架构+契约」重构）：**P0 = 阻断 v2 迁移或会造成数据正确性事故**；P1 = 显著重复/性能/一致性风险，应在对应阶段一并修；P2 = 可维护性与体验；P3 = 清理项。

### 5.1 P0（7 条，动工前必须先决策）

| 编号 | 问题 | 证据 | 影响 | 建议 |
| --- | --- | --- | --- | --- |
| P0-1 | **api.ts 单文件 + 7 种解包 + 3 套错误判定**，且是所有页面唯一入口 | §4.2/§4.3；`api.ts:46/1484/2565/2572` | 逐域迁移重复改 7 次；problem+json 一上线，3 套错误判定同时失效 | 先阶段 A 机械拆，再按域换 client；错误映射只留 1 个 toProblem() |
| P0-2 | **ID 假设 32 位整数**：路由正则 :id(\d+)、Number(route.params.id)、Number(id) 一大片 | `router/index.ts:149/155/181/187/213`；`Culture/Form.vue:220`、`Culture/Detail.vue:273`、`Tasks/Form.vue:218`、`Tasks/Detail.vue:692`、`RosterPreview.vue:211`；`api.ts:4068/4214/4430/4674` | v2 JSON ID 为 string → 路由不匹配（404）或 Number("9f2c...")=NaN→0 | 路由改 `:id([A-Za-z0-9:._-]+)`；页面 ID 统一 string；对外 string、内部转 |
| P0-3 | **时间全按 unix 秒**：date.ts 固定 +8 偏移、所有 format 乘 1000 | `utils/date.ts:9/43-105`；`rank.ts:105-114`、`task.ts:53-105`、`team.ts:88-113`、`culture.ts:92-128`、`admin.ts:127-135`、`syncTime.ts:11-21`、`exportQuery.ts:250-263`、`pluginSync.ts:519-528` | v2 改 RFC3339 后 `new Date("2026-12-06T12:09:00Z" * 1000)` = Invalid Date → 全站时间「—」/1970 | 所有时间入口走 1 个 toTime()（兼容秒/RFC3339）；后端分阶段切，前端先兼容两种 |
| P0-4 | **分页模型 page/pageSize（+total）**，v2 是 cursor/limit + 页对象（无 total） | `utils/pagination.ts:9-39`；Rank `:868-890`、Tasks `:331/346`、Culture `:336`、Bulletin `:115-133`、Dashboard 各页；Contest 用 limit/offset（`Contest.vue:480-484`） | 页对象没 total → 所有「第 x / y 页」「共 N 条」要改；next 链接驱动需要 infinite query | 抽 usePageQuery；列表页逐步改 infinite；不要伪造 total |
| P0-5 | **成就/永久解锁的业务真相在 localStorage** | `Profile.vue:1097-1127`（wust-achievements:userId）、`:1229-1242`（watch 写入）、`:1202-1227`（快照上报） | 清缓存/换设备成就丢失；后端无法据此判定 | 短期由后端快照回填；长期成就判定整体迁后端（本次业务拆分项） |
| P0-6 | **无 CSRF 处理**，v2 要求非安全方法带 X-CSRF-Token + 双提交 Cookie | 全仓 grep csrf/CSRF/X-CSRF/withCredentials 仅 `http.ts:4/12` | v2 P2 一上线所有写接口 403 | client.ts 统一注入（GET /v2/session 取 csrf_token），并处理 403 CSRF_FAILED |
| P0-7 | **202 只认 body.jobId，未消费 Location/Retry-After** | `api.ts:4793-4801` | v2 若只给 Location，建任务直接失败 | P1 试点前定死：body 必含 `id`（00 总纲 §3.7 已写），前端同时读 Location 兜底 |

### 5.2 P1（10 条，与对应域重构同批修）

| 编号 | 问题 | 证据 | 影响 | 建议 |
| --- | --- | --- | --- | --- |
| P1-1 | 后端业务规则在前端复制（8 类，见 §6 全表） | §6 | 双份维护，改一处即漂移 | 规则收口后端（返回 can_* / 约束元数据），前端只做提交前提示 |
| P1-2 | 全站动态 N+1 + 串行请求 + 时间戳游标 | `AllActivities.vue:173-190/214/227-249` | 每页 50 条 → 最多 50 次串行请求；同秒提交重复/漏项 | 提交流带 user_name/avatar 或 batch users；游标改 (time,id) |
| P1-3 | localStorage 当跨页事件总线/状态 | `Profile.vue:2128-2140`（写）+ `Home.vue:707-718`（storage 监听）；`api.ts:32-37` + `Profile.vue:1128-1135`（改密次数） | 同标签页不触发 storage；隐私模式失效；多端不一致 | 换 vue-query 失效 / Pinia 事件；改密次数后端存 |
| P1-4 | 红点只在 mount/登录态变化 + 4 个自定义事件刷新 | `App.vue:362-367/551-570`；`utils/{team,task,culture,admin}.ts` | 切路由不刷新；漏 emit 即陈旧；后台改角色后任务红点不变 | 统一 invalidateQueries(["badges"]) 或路由 afterEach 节流刷新 |
| P1-5 | 无服务端状态缓存，10 组数据被 3~5 个页面重复拉 | §1.6 | 缓存穿透、切页慢、口径瞬时不一致 | @tanstack/vue-query（已定），首屏 7 请求收敛为 3 个 query |
| P1-6 | 403 用中文文案正则判断 | `Tasks/Detail.vue:901` | 改文案即坏；v2 problem+json 后彻底失效 | 用 problem.code / HTTP 403 |
| P1-7 | 生产 IP 硬编码在前端源码 | `pluginSync.ts:407` PLUGIN_AUTH_ORIGIN="https://47.98.117.254" | 换域名/本地联调即失败，环境信息进 bundle | 改 window.location.origin 或构建变量 |
| P1-8 | 本地开发 http 被 Cookie 检查拦死 | `Login.vue:94-110` + `cookie.ts:26-35`（要求 https） | npm run dev 无法登录（**待核实**：是否有用 https/线上联调的团队约定） | DEV 跳过 probe 或允许 localhost |
| P1-9 | verdict 两套归一 + 中文关键字表 | `utils/verdict.ts:10-28` vs `components/home/verdict.ts:23-56` | 后端已归一，前端仍维护 30+ 关键字；两处结果可能不同 | 只保留 utils/verdict.ts 展示兜底，合并 home/verdict |
| P1-10 | 时间格式化三套（手算 +8h / toLocaleString sv-SE / zh-CN） | `date.ts:28-56`、`rank.ts:105-114`、`AllActivities.vue:179-186`、`Profile.vue:2194-2202`、`syncTime.ts:11-21` | 同一时间不同页面显示不同 | 全站 1 个 formatDateTime，参数化时区/格式 |

### 5.3 P2（12 条）

| 编号 | 问题 | 证据 | 影响 | 建议 |
| --- | --- | --- | --- | --- |
| P2-1 | 「全部同步」阻塞 for 轮询 + 卸载不 resolve | `ChangeProfile.vue:1031-1078` | promise 悬挂、syncingAll 永真、最长 2 分钟挂起 | 改 interval + 终态清理（照抄 MyExports） |
| P2-2 | 1s interval 只为刷新倒计时 | `Profile.vue:2091-2105` | 无谓重渲染 | 改 setTimeout 或计算属性 |
| P2-3 | 任务 mine 静默截断 5 页×50 | `Tasks.vue:261/327-344` | >250 条任务看不到 | 后端给分组计数或翻页加载 |
| P2-4 | 下拉选项复用排行榜接口抓 250 条 | `Rank.vue:924-996`；`CoachOverview.vue:266-330` | 一次下拉最多 5 请求；>250 静默丢 | v2 提供 class-options 轻接口 |
| P2-5 | 首页 7 并发 + 我的任务重复 list | `Home.vue:552-698`、`MyTasksCard.vue:69` | 首屏请求多、与任务页重复 | v2 合并 home-summary 聚合接口 |
| P2-6 | 头像 base64 塞 JSON | `ChangeProfile.vue:636-671` | 请求体大、profile 每次返回大头像 | 走 multipart/asset（culture assetUpload 可复用） |
| P2-7 | 偏好/隐私静态占位；私信 UI 已删但 4 个 API 保留 | `ChangeProfile.vue:512-552`；`Bulletin.vue:66-69` vs `api.ts:3418-3534` | 功能假象、死代码 | 实现或删入口与 API |
| P2-8 | 死代码：10 个 API 方法 + utils/anno.ts + utils/format.ts | §1.3；`anno.ts:20-78`（mock 公告存 localStorage）；`format.ts:12-61`（彩虹日志 0 引用） | 噪声、误导后续改造 | 直接删 |
| P2-9 | 巨型页面职责过多 | Profile 4917（成就+同步+平台明细+比赛+团队+图表）、Rank 1785、ChangeProfile 1711、Tasks/Detail 1575 | 无法单测、回归面巨大 | 按卡片拆子组件 + 抽 composables |
| P2-10 | 无权限态不统一 | NoPermission 仅 1 处（`Tasks/Detail.vue:15-22`） | 五态规范落地不全 | 403 → NoPermission；能力不足 → 只读徽章 |
| P2-11 | 激活刷新 60s 节流无失效语义 | `utils/activationRefresh.ts:10-25` ×5 页 | 切回页面看旧数据（≤60s） | 由 query staleTime 统一控制 |
| P2-12 | 45 处 index signature 让类型检查形同虚设 | `api.ts:39-2600`、`utils/type.ts:20/26/34` | 字段改名不报错（v2 snake_case 迁移最危险） | 生成类型后逐域删除 |

### 5.4 P3（6 条，清理项）

| 编号 | 问题 | 证据 |
| --- | --- | --- |
| P3-1 | 旧版后台三页（statistics/system/bulletin）与 7 页新后台并存、两套 UI | `router/index.ts:259-271`；`Dashboard/System.vue` 1434 行 |
| P3-2 | /statistics 复用 Dashboard/Statistics.vue（后台目录组件当前台页） | `StatisticsOverview.vue:1-10` |
| P3-3 | 插件授权页用旧 CSS 变量（未重画） | `SyncAuthorize.vue:50-58` |
| P3-4 | OJ 链接域名写死且大小写混写（CodeForces.com） | `utils/link.ts:45/115` |
| P3-5 | Toast 事件总线无队列/去重，自增 id | `utils/toast.ts:15-28`、ToastNotification.vue |
| P3-6 | 学号/密码常量散在 3 个文件 | `validate.ts:2/9`、`admin.ts:139-140`、`Register.vue:105-119` |


---

## 6. 散落在前端执行的后端业务规则清单

> 判据：**规则改了，是否必须同时发前端版本？** 是 → 应上移。下表 24 组，覆盖前端 8 个 utils 与 12 个页面里约 120 条阈值/白名单/权限判断。

| # | 规则 | 前端实现（证据） | 前端行为 | 风险 | 应收口到 |
| --- | --- | --- | --- | --- | --- |
| R1 | **训练画像 7 类徽章**：疑似掉队/爆发上升/疯狂补题/WA 战神/夜间训练/多平台开荒/稳定训练 的全部阈值 | `utils/trainingStatus.ts:164-237`（本周 AC≥8 且 ≥max(上周×1.8, 上周+5)；提交≥40；AC 率<0.35；23-6 点占比≥0.35；平台≥3） | 前端计算并展示，后端不知情 | 调阈值必须发前端；多端算法不一致无法对账 | 后端 `training_status` 随统计返回 |
| R2 | **成就体系约 30 条规则**（含隐藏成就、稀有度、进度条） | `utils/v11Features.ts:437-1053`（约 600 行阈值/进度/团队上下文） | 前端计算；只上报结果快照 | 规则不可运营（后端无法发奖/排行/审计）；改规则要发版 | 后端成就服务，前端只渲染 |
| R3 | **成就「永久解锁」** | `Profile.vue:1097-1127/1229-1242`（localStorage） | 浏览器记住解锁 key | 换设备丢失、可篡改、后端不知道 | 后端 `user_achievements` 表 |
| R4 | **页面 AC 率口径** = 去重 AC 题数 ÷ 提交次数 | `trainingStatus.ts:101-106`、`Profile.vue:1918-2029`（percentageOrNaN）、`Training.vue:57-66` | 3 处各算一次 | 注释自认「既不是提交通过率也不是题目解决率」；同页数字可能打架 | 后端返回带口径说明的 `metrics.ac_rate` |
| R5 | **任务可布置对象矩阵**（admin/teacher 全开；coach 仅本人选班班/本班学生；学生仅自己；组长可本队） | `components/task/TaskTargetPicker.vue:278-320` | 决定下拉出现谁、禁用谁 | 与后端二次校验必须逐条一致，否则 UI 允许/后端 403 | 后端下发 `capabilities`（可布置类型 + 范围） |
| R6 | **手动任务项权限**（学生/组长不能建手动项） | `utils/task.ts:193` → `canViewTaskStatsRole`；`taskDraft.ts:110` | 表单禁用 + 校验报错 | 同 R5 | 同 R5（`can_manual_check`） |
| R7 | **任务长度/数量/时间上限**：标题 200、说明 5000、跨度 366 天、item 50、target 50、手动项 200/2000 | `utils/taskDraft.ts:110-186` | 提交前拦 | 后端改上限（或本就不同）→ 误拦/漏拦 | OpenAPI maxLength/maxItems；前端只提示 |
| R8 | **任务默认时间窗**（开始=现在、截止=开始+7 天） | `utils/task.ts:128-140` | 表单默认值 | 业务规则（如何算一周）在前端 | 视为纯 UI 默认值可接受；若要统一则后端给 |
| R9 | **导出同构校验**：scope 枚举、user/class/team 必填 target、format、平台白名单、时间窗 | `utils/exportQuery.ts:143-185` | 提交前拦 + 中文文案 | 与后端校验重复，规则变更不同步 | 后端 problem 给字段级错误，前端只展示 |
| R10 | **平台白名单 4 份**：导出 6 家、任务 5 家（无 LeetCode）、插件 2 家、展示 6 家 | `exportQuery.ts:21-28`、`platform.ts:29-36`、`task.ts:47`、`pluginSync.ts:28` | 4 份平台清单 | 加平台要改 4 处（后端 CHECK/Go 常量各一份） | openapi enum + 单一前端常量 |
| R11 | **导出上限文案 20 万行 / 300 人** | `components/export/ExportDialog.vue:213` | 413 时文案 | 后端调上限后文案撒谎 | 文案从 problem `metadata` 取 |
| R12 | **导出任务状态语义**（queued/running/success/failed + 前端「已过期」） | `utils/exportQuery.ts:214-226`、`MyExports.vue:186-221` | 状态文案/可下载判定 | 「过期」不在后端状态机；v2 有 410 后应以后端为准 | 后端枚举 + 410 GONE |
| R13 | **文化内容规则**：置顶 ≤3、封面 ≤500KB、标题 200、摘要 500、正文 200KB、标签 20×30 | `utils/culture.ts:14-17/156-167`、`views/Culture/Form.vue:303-337` | 提交前拦 + 文案 | 同上 | OpenAPI 约束 + 后端校验 |
| R14 | **文化栏目/状态/权限**：5 栏目、5 状态、荣誉长文仅 admin/teacher、置顶仅 admin/teacher | `utils/culture.ts:19-90`、`Culture/Form.vue:223-224` | 决定 Tab/按钮/文案 | 与审核流耦合；口径与「助教可审核」矛盾 | 后端 enum + capabilities |
| R15 | **学号 7/10 位换算**（22+年+0+序号） | `utils/admin.ts:139-185` | 后台输入归一 + 派生显示 | 学校规则硬编码；后端 `NormalizeStudentNo` 是另一份 | 后端唯一实现，前端只交原文 |
| R16 | **密码最小长度 8** | `utils/validate.ts:2`（注册用；改密未用） | 注册前端拦 | 改密页无此校验 → 口径不一致 | 后端 problem + 前端统一校验函数 |
| R17 | **团队规则**：含队长 ≤10、队名 ≤64、简介 ≤500、理由 ≤200、教师只读 | `utils/team.ts:12`、`Teams.vue:371-373/507-560`、`Teams/Detail.vue:51-52` | 按钮禁用 + 文案 | 后端改上限前端不跟 → 满员判断错 | 后端返回 `max_members/member_count` |
| R18 | **名单导入限制**：≤5MB、≤2000 行、列模板、学号重复整批拒绝 | `Dashboard/Roster.vue:272-276`、`:16`、`:65-68` | 选文件即拦 | 与后端解析规则重复 | 后端结构化错误（行号/列名） |
| R19 | **班级名 ≤128、类型创建后不可改** | `Dashboard/Classes.vue:310-316`、`:84` | 前端拦 + 文案 | 同 R7 | OpenAPI 约束 |
| R20 | **插件授权校验**：PKCE S256/43 位、state 16-256、ojUid 正则、clientKind、scope、版本 | `utils/pluginSync.ts:218-354`（注释自认与 `plugin_authorization.go` 一致） | 授权页提前拦 | 后端改规则前端不跟；不一致时用户看到莫名错误 | problem code 驱动；前端只做 UX 前置提示 |
| R21 | **平台展示名/色/排序/主页链接/提交链接/题面链接** | `platform.ts:10-51`、`link.ts:32-161` | 6 平台 × 多套 URL 规则 | 新平台=前端发版；URL 猜错就 404 | 后端/契约给 URL 或前端配置化 |
| R22 | **判题结果归一**（AC/WA/TLE/MLE/RE/CE/OLE/PE + 中英别名） | `utils/verdict.ts:10-28` + `components/home/verdict.ts:23-56` | 两套关键字表 | 后端已归一仍保留兜底 | 只留 1 套最小展示兜底 |
| R23 | **统计时区/周口径**：Asia/Shanghai 固定 +8、周一为周起点、热力图 ≤400 天 | `utils/date.ts:9-105` | 前端构造日期区间 | 必须与后端 getWeekStart/maxHeatmapDays 同步 | 后端返回区间或常量 |
| R24 | **CodeForces 刷新冷却 30 分钟 / 其他 60 秒** | `Profile.vue:1002-1003/2059-2105` | 本地冷却防连点 | 后端限流另有一套；换设备可绕过 | 后端 429 + Retry-After（v2 已有） |

**归类结论**：R1/R2/R3/R4 是「业务判定」→ 必须迁后端（本次业务拆分核心）；R5/R6/R14 是「权限能力」→ 后端下发 capabilities；R7/R13/R17/R18/R19 是「输入约束」→ 进 OpenAPI schema；R9/R10/R11/R12/R20/R22 是「契约/枚举」→ v2 生成类型统一；R8/R21/R23/R24 是「外部世界知识」→ 可留前端但需单点常量。

---

## 7. 现有测试盘点与可测试性障碍

### 7.1 盘点（42 文件 / 368 用例 / 5342 行 / 占 src 10.1%）

| 类别 | 文件数 | 代表 | 说明 |
| --- | --- | --- | --- |
| 纯函数单元测试（质量好） | 26 | pluginSync(532 行)、rank(178)、exportQuery(167)、problemPaste(162)、taskDraft(148)、date(80)、v11Features(112) | 恰好都在测「本不该在前端」的业务规则——覆盖越全，越说明规则错位 |
| API 契约测试（mock httpClient） | 6 | adminApi(375)、taskApi(307)、cultureApi(276)、contestApi(154)、teamApi(145)、problemApi(90) | 断言 URL/params/unwrap；**恰好缺 user/statistic/spider/bulletin/export 五域** |
| 核心辅助函数 | 2 | api.test(166)：只有 apiCall/normalizeApiError；user.test(137)：store 初始化 | api.ts 5910 行其余 0 覆盖 |
| 组件/页面 | 1 | views/__tests__/profileStats.test（92，纯函数） | **无 .vue 渲染测试** |
| 其它工具 | 7 | toast/theme/cookie/markdown/imageCompress/link/validate | — |
| E2E | 0 | — | 全无 |

### 7.2 覆盖缺口（按 v2 迁移风险排序）

| 缺口 | 风险 | 建议补测 |
| --- | --- | --- |
| export 域（裸 JSON + blob + 6 分支解包 + 404/409/429） | **P0 试点域，0 测试** | 7 种响应形状参数化用例 + httpStatus 分支 |
| statistic 域（heatmap/period/ranking/classDetail 字段兼容） | 4 个页面口径依赖 | 用 openapi example 做 fixture |
| user/auth + profile + plugin 授权流 | v2 session 改造主战场 | me/login/401/授权回传 |
| spider 同步链（status/job 轮询终态） | 双实现分歧 | 抽 `useAsyncJob` 后测 |
| bulletin（双层 data.data） | v2 页对象改造 | unwrap 单测 |
| 各域与 openapi 对齐 | 现在测的是「当前手写实现」不是契约 | 生成类型后改为类型编译 + 契约测试 |

### 7.3 可测试性障碍（为什么现在写不了组件/流程测试）

1. **页面直接 import 单例 API**：42 个页面/组件（35 views + 7 components）引用 `API.*`，要 mock 必须整模块替换，无依赖注入。
2. **业务逻辑埋在组件 computed/watch**：Profile 的成就/快照（`:1097-1246`）、Rank 的热力图/曲线（`:1085-1218`）无法脱离 DOM 测；抽出的 utils 只是少数。
3. **测试环境是 node（无 jsdom）**：package.json 无 jsdom/happy-dom/@vue/test-utils；DOM 依赖要手写 stub（`api.test.ts:4-20` 就是手工 localStorage stub）。
4. **无 MSW/请求层拦截**：只能 `vi.mock("../http")`，与真实 axios 拦截器（401/超时/Content-Disposition）脱节。
5. **时间/随机不可注入**：`Date.now()` 直接出现在 12 个模块（部分函数已留 `nowSeconds` 参数，`exportQuery.ts:103-106` 是好例子）。

### 7.4 可测试性改造建议（与 v2 同批）

| 改造 | 收益 |
| --- | --- |
| 阶段 A 拆 `src/api/*` + 每域 1 个可注入 client | 页面可注入 fake client，契约测试按域写 |
| 抽 composables：`useHeatmap/useSyncJob/useAchievement/useRankQuery` | Profile/Rank 从 4900/1780 行降到可测规模 |
| 引 jsdom + @vue/test-utils（1 个 devDep，需负责人授权） | 五态/权限渲染可测 |
| `openapi-typescript` 生成类型 + 类型化 fixture | 契约测试断言类型而非手写猜测 |
| CI 增加：生成物 diff、src/api 禁 any、页面禁 import http | 落地 00 总纲 §8.2 |

---

## 8. 迁移 v2 契约的前端风险点

### 8.1 风险总表（按爆炸半径排序）

| # | v2 变更 | 前端现状（证据） | 断裂点 | 影响面 | 应对 |
| --- | --- | --- | --- | --- | --- |
| V1 | **JSON 全 snake_case** | 219 个 DTO 全 camelCase（`api.ts:39-2600`）；页面模板读 camelCase（`Rank.vue` weekAc、`Culture/Detail.vue` likeCount 等）；45 处 index signature 掩盖差异 | 生成类型改名后**所有页面字段引用报错**；index signature 让部分错误静默 | 35 页面 + 28 组件 | **适配层**：queries 层 `snakeToCamel()` 映射一次，页面不动；新页面直接 snake；禁止模板里映射 |
| V2 | **RFC3339 时间（大 T/Z，_at 命名）** | 全站 unix 秒：`date.ts:43-105`、`rank.ts:105`、`task.ts:53-105`、`team.ts:88`、`culture.ts:92`、`admin.ts:127`、`syncTime.ts:11`、`exportQuery.ts:250`、`pluginSync.ts:519` | `Number(isoString)=NaN`；`new Date(NaN)` → 显示「—」/1970；区间计算（热力图/周榜）全错 | 12+ 模块、全站时间显示 | 先落 `toTime(v)`（number→秒；string→parse/1000）替换所有入口；v1/v2 并行期两种都吃 |
| V3 | **ID 一律 string** | 路由正则 :id(\d+)（`router:149/155/181/187/213`）；`Number(route.params.id)` 5 处；API 签名 number（`api.ts:3144/4429/4674` 等）；`Number(item.id)` | 路由 404、参数变 0、=== 比较失败 | 所有详情页 + 导出/任务/文化/团队 | id 全链路 string，只在展示排序时谨慎转数字 |
| V4 | **cursor/limit + 页对象（无 total）** | page/pageSize 遍布（§P0-4）；total 驱动「共 N 条/第 x 页」；Contest 已是 limit/offset | 无 total → 分页器失效；列表需改 infinite | 10+ 页面 | 抽 `usePagedList`（cursor 版 + page 兼容版），逐域切 |
| V5 | **problem+json**（type/title/status/detail/code/trace_id） | 3 套错误判定（§4.3 E1-E3）；文案直接取 message；429 只读 header | 读不到 message → 全落 fallback「操作失败」；403 CSRF 无处理 | 全站 | client 统一 `toProblem()`；页面按 code 分支；Toast 显示 detail |
| V6 | **202 + Location + Retry-After** | 只认 body.jobId（`api.ts:4793`）；轮询两种实现（MyExports 好 / ChangeProfile 差） | Location-only 则创建失败；轮询无统一 | 导出域（试点）+ 未来 spider | 建 `useAsyncJob`（MyExports 为模板）；body 必含 id（00 总纲已写） |
| V7 | **CSRF 双提交 + Cookie 会话** | Cookie 已有（withCredentials）；无 CSRF | 所有写接口 403 | 全站写操作 | client 注入头；csrf_token 存内存（不落 localStorage） |
| V8 | **删除多形状解包（裸资源 + 状态码）** | S1-S7 七种；readBusinessFailure 依赖 code/success | 统一后「2xx 业务失败」判定失效（v2 本不应有） | api.ts 全量 | 阶段 A 拆完后每域切 client 时同步删分支 |
| V9 | **枚举 UPPER_SNAKE** | 平台值 LuoGu/CodeForces 参与 URL/比较/映射（`platform.ts`、`link.ts`、`task.ts:47`、`exportQuery.ts:21`）；状态小写 active/archived/pending；文化 category 小写 | 大小写不匹配 → 平台行消失、导出平台非法、状态文案「未知」 | 全站枚举映射 | 生成 enum + 统一常量；映射层做 upper→内部 key |
| V10 | **URL 全改**（/v1/core/task/list → /v2/tasks/{id}） | 126 处 URL 字面量在 api.ts；dev proxy /api→/v1（`vite.config.ts:41-44`）；Nginx 拼 /v1 | 代理/反代不匹配 → 全站 404 | 全站 | 阶段 B 每域切；dev proxy 加 /api→/v2 分流；Nginx 同步（部署例外 ADR） |
| V11 | **201 + Location 创建** | 创建类读 `response.data.id/taskId`（如 `api.ts:4462-4478`） | body 只给 Location 则拿不到 id | 任务/团队/文化/班级/名单 | v2 明确 body 含 id，或前端解析 Location 末段 |
| V12 | **未知 query 参数 400** | 会传 `pageNum`（`api.ts:3072`）与 `pageSize/limit` 混用 | v2 后多余参数直接 400 | 分页/筛选页 | 参数白名单常量 + 生成类型 |

### 8.2 影响面估算（用现存调用点计）

| 项 | 触点 |
| --- | --- |
| api.ts URL 字面量 | 126 处（全在 api.ts，页面 0 处 → 收口好） |
| 页面消费的字段（camelCase） | 35 页面 + 7 组件；仅 Profile 一个文件就引用 10+ 类型（spiderStatuses/platformPeriods/achievements/teamInfo/contests…） |
| 时间解析点 | 8 个 utils + 约 25 处页面内联 `new Date(x*1000)` |
| 分页器 | 10 个页面（Bulletin/Tasks/Culture/Honors/Favorites/Teams/Rank/Contest 两 Tab/Dashboard 5 页） |
| 错误提示 | ChangeProfile 20 处 Toast、Profile 18 处；全站 `Toast.stdResponse` 约 60 处 |
| 枚举字面量 | 平台 6 值 × 约 40 处；文化 category 5 × 20；状态值 7 类 × 约 50 |

### 8.3 建议迁移顺序（前端视角，与 00 总纲 P0~P7 对齐）

| 阶段 | 前端动作 | 出口条件 |
| --- | --- | --- |
| P0 | 阶段 A 机械拆 api.ts（§4.4）；落 `toTime/toId/toProblem` 三个 shim；建 `src/api/client.ts` 骨架；CI 加「生成物 diff + src/api 禁 any」 | 页面零改动、测试全绿 |
| **P1 导出试点** | export-jobs 改 v2：202→轮询（`useAsyncJob`）→下载；错误按 problem.code；删 exportPayload 六分支 | 演练库走通创建/轮询/下载/410/422（v1 现状 413）/429 |
| P2 身份/组织 | session/users/classes 切 v2；CSRF 头；AUTH_EXEMPT_PATHS 改 /v2/session；store ensureInitialized 改接口 | 登录闭环 + 401 + CSRF 回归 |
| P3 统计/排行 | rankings/classDetail/heatmap/period 切 v2；cursor 分页；时间 shim 收口到 query 层 | 与 v1 双读对账 |
| P4 任务/文化 | tasks/culture 切 v2；生成类型替换手写 DTO（该域先试）；枚举 UPPER_SNAKE 映射 | 任务判定回归 + 审核流 |
| P5 团队/消息/插件/后台 | teams/applications/messages/plugin/admin 切 v2；capabilities 替换前端权限矩阵 | 权限矩阵逐条回归 |
| P6 爬虫/系统 | spider-jobs/system/operation-logs/bulletins；旧后台三页决定去留 | 冒烟 |
| P7 删旧 | 删 `src/api/index.ts` 兼容层、utils/api.ts、pluginSync 归一、旧后台三页、死代码（10 方法 + anno + format） | 全站仅 /v2，0 any，0 手写 DTO |

### 8.4 「生成类型替换手写 DTO」步骤与回归面

| 步 | 动作 | 产物 | 回归面 |
| --- | --- | --- | --- |
| 1 | 后端 openapi 分域 YAML + 生成 `src/api/gen/types.ts`（openapi-typescript + CI diff） | 只读类型文件 | 无（未接页面） |
| 2 | 新增 `src/api/queries/<domain>.ts`：openapi-fetch + 生成类型包装，输出 **camelCase 视图模型**（适配层唯一允许映射处） | 新调用入口 | 新入口先只给新页面 |
| 3 | 同域旧方法与新 query 双跑（`FEATURE_V2_<domain>`），dev 环境同参数对账 | 对账脚本/开关 | 页面仍走旧实现 |
| 4 | 按页切到 query，删该页旧调用 | 页面 diff | 该页五态 + 交互全量手测 |
| 5 | 删该域旧 api 方法与 DTO、删 index signature | 净删代码 | tsc 全量编译 + 契约测试 |
| 6 | 契约测试从「断言手写实现」改为「类型编译 + fixture 符合生成 schema」 | 测试改造 | CI 绿 |
| 7 | 全域网关：`grep "utils/api" src`=0、`grep "any" src/api`=0、`grep "httpClient" src`=0 | 指标门禁 | P7 出口 |

**回归面清单（每域切换必须手测）**：登录态/401 跳转、五态（空/加载/错误/无权限/长文本）、权限按钮可见性、分页边界（首页/末页/空集合）、时间显示（Asia/Shanghai 三口径）、下载文件名与 Content-Disposition、CSRF 写操作、429/413/409/410 文案、KeepAlive 切回刷新、3 主题 × 2 宽度视觉不回归。

---

## 9. 优先级问题表（汇总）

### 9.1 P0（7 条，均属「动工前决策/骨架」）

| 编号 | 问题 | 归属阶段 | 责任 | 前置依赖 |
| --- | --- | --- | --- | --- |
| P0-1 | api.ts 拆分 + 解包/error 收敛 | P0 骨架 | 前端 | 无（可立即开工） |
| P0-2 | string ID 全链路（路由/转换/比较） | P0 骨架 + P2/P4 逐域 | 前端 | v2 ID 决议（00 总纲 §2 #10 已定 string） |
| P0-3 | 时间 shim（unix→RFC3339 兼容） | P0 骨架 | 前端 | 后端切时间格式的时点需对齐 |
| P0-4 | 分页模型（cursor/limit 页对象） | P0 骨架 + P1/P3 | 前端 | v2 页对象定稿（00 总纲 §3.4 已定） |
| P0-5 | 成就/永久解锁迁后端 | **业务重构**（独立于契约） | 后端+前端 | 需产品确认成就规则归属 |
| P0-6 | CSRF 注入 | P2 | 前端+后端 | v2 session 契约 |
| P0-7 | 202/Location 消费约定 | P1 试点 | 前后端共同 | 00 总纲 §3.7 明确 body 含 id |

### 9.2 P1（10 条）

| 编号 | 问题 | 归属阶段 |
| --- | --- | --- |
| P1-1 | 后端规则前端复制（§6 R1-R24） | 业务重构（分域） |
| P1-2 | 全站动态 N+1 | P6（动态/消息） |
| P1-3 | localStorage 当事件总线/状态 | P0（换 query 时一并） |
| P1-4 | 红点刷新策略 | P5（后台/消息） |
| P1-5 | 无服务端状态缓存 | P0/P1 起逐步 |
| P1-6 | 403 中文正则 | P4（任务） |
| P1-7 | 生产 IP 硬编码 | P0（1 行修复，可立即） |
| P1-8 | 本地开发登录被拦（待核实） | P0（1 行修复） |
| P1-9 | verdict 双套 | P4（展示层） |
| P1-10 | 时间格式化三套 | P0 骨架 |

### 9.3 P2（12 条，明细见 §5.3，归属阶段速查）

| 编号 | 问题 | 归属 |
| --- | --- | --- |
| P2-1 | ChangeProfile 阻塞轮询悬挂 | P5（插件/同步） |
| P2-2 | 1s interval 倒计时 | P3（主页/统计） |
| P2-3 | 任务 mine 静默截断 | P4 |
| P2-4 | 下拉复用排行榜接口 | P3 |
| P2-5 | 首页 7 并发 + 重复 list | P3 |
| P2-6 | 头像 base64 JSON | P2（身份） |
| P2-7 | 偏好/隐私占位、私信死 API | P5 / P7 |
| P2-8 | 死代码（10 API + anno + format） | P7 |
| P2-9 | 巨型页面拆分 | 贯穿 P3-P5 |
| P2-10 | 无权限态不统一 | P0（组件规范） |
| P2-11 | 激活刷新 60s 无失效语义 | P0（query 化后消失） |
| P2-12 | 45 处 index signature | P0/P4 |

---

## 附录 A：未覆盖与待核实

| # | 项 | 状态 | 说明 |
| --- | --- | --- | --- |
| A-1 | 本地开发如何登录 | **待核实** | `Login.vue:94-110` 要求 https，`vite.config.ts` 无 https；可能团队用线上环境联调，需 Lead 确认后再决定是否修 |
| A-2 | 助教能否管理荣誉长文/置顶 | **待核实** | 前端 `Culture/Form.vue:223-224` 排除助教，但审核允许助教（spec §9.2 补录只写「助教可审核文化投稿」） |
| A-3 | 后端是否有成就存储 | 待核实（后端审计员） | 前端只上报快照（`api.ts:4986-5020` snapshot.save）；36 表清单无成就表 → 推断无 |
| A-4 | openapi 是否覆盖全部前端调用 | 待核实（后端审计员） | 前端 125 方法 vs openapi 132 paths，需逐条对账 |
| A-5 | 运行时 401/CSRF/下载行为 | 未测 | 未连环境；结论来自静态代码 |
| A-6 | 视觉/响应式验收 | 未覆盖 | 归 DESIGN_SYSTEM 验收，本报告不评外观 |
| A-7 | public/userscript 脚本实现 | 未覆盖 | 只审了与其交互的 pluginSync 契约与授权页 |

## 附录 B：给 Lead 的合并建议（如何并入总计划）

1. **把 P0-1（api.ts 机械拆）提前到「契约 v2 的 P0 骨架」**：它是 7 个阶段的公共前置、0 行为变更、约 2 人日、可独立 PR；不做的话每域迁移成本 ×7。
2. **给业务重构单列「前端规则上移」清单（§6 R1-R24）**：R1/R2/R3/R4（训练画像/成就/AC 率口径）是真业务，必须后端化；R5/R6/R14（权限能力）应在 v2 以 capabilities 字段下发；R7/R13/R17-R19（输入约束）进 OpenAPI schema。
3. **在 00 总纲 §5.1 补 3 条适配层约定**：① 页面不直接读 snake_case（queries 层映射）；② ID 全 string；③ 时间只经 `toTime/formatDateTime`。
4. **把 MyExports 轮询实现列为 v2 异步任务（202）标准模板**，ChangeProfile 阻塞轮询列为反例写进实施清单（避免新代码照抄坏例子）。
5. **v2 P1 试点域选导出**：现状最乱、影响面最小，正好练 202+Location+游标+problem+json+CSRF 五件事；出口条件见 §8.3 P1。
6. **测试门禁前置**：P0 阶段就加「src/api/gen diff + src/api 禁 any + 页面禁 import http」三条 CI，否则 P4 切类型时无安全网。
7. **与后端业务拆分对齐**：R1/R4（画像/AC 率）需要后端在 statistics 域提供字段，属「业务边界」而非「契约形态」，应在 P3 前定稿，否则前端无法删 `trainingStatus.ts/v11Features.ts`。
8. **先做删除清单（可独立小 PR）**：10 个死 API 方法、utils/anno.ts、utils/format.ts、私信 4 接口、旧后台 3 页（待产品确认）；清理后再拆域，减少干扰。
