# J · 前端信息架构（IA）清单

> 状态：新增（2026-12-08，W0-06 定稿）。依据负责人裁决（`.tmp/lead/W0-06-DECISIONS.md`，17 项）从 IA 草案精炼落盘。
> 口径：本文是**前端页面/路由/守卫/feature/权限/API 的唯一清单**；与 03 §4（模块映射）、08 §0.1（权限）、08 §4（API 资源）、ADR-013（四层 + 生成客户端）一致。06 W0-06 的验收 = 本文落盘 + 03/08 回写 + 双副本 diff 0。
> 旧实现基线：`juxfe-algo-frontend` tag `legacy-before-greenfield`（ff574ef）；旧 `src/views` 42 个文件已在 W0-08 清场，本文「旧页面列」来自 tag 内只读读取。

---

## 0. 结论速览

| 项 | 结论 |
| --- | --- |
| 页面总数 | **43 个路由级页面** = 用户侧 P01~P32（32）+ 后台 A01~A11（11，A08 复用 P26 组件）；**另有 4 条已实现扩展路由**（`/teams/applications`、`/messages/notifications`、`/broadcasts/new`、`/dashboard/sync-jobs`），**不计入 43 页**；实现以 `src/app/router/index.ts` 为准（**53 条路由记录**） |
| pages 目录 | 43 个 `src/pages/<kebab>/`（`pages/admin/*` 11 个） |
| 全局态 | 4 个非路由态（500 异常 / 401 会话过期 / 维护降级 / 加载骨架） |
| features | **13 个（设计口径）**：auth / users / org / team / oj / stats / rank / contest / task / culture / content / export / admin（实现落地为 15 个目录，见下表注） |
| 旧页面覆盖 | 旧 42 个 view → 新 43 页，**无遗漏**（§7） |
| 复用资产 | components 38 → 3 类去向；utils 30 纯函数 → `shared/utils` 或废；CSS 5 → `shared/ui/styles`（§8） |
| 已定口径 | 原草案 7 问 + 10 缺口全部裁决为定论，见 §6（**无待定项**） |

**一句话 IA**：`/login|/register`（公开）→ 壳内 6 组（浏览 / 我的 / 全站 / 团队 / 管理 / 系统）→ `/dashboard/*` 管理员 11 页（+ 扩展 `/dashboard/sync-jobs`）；所有页面只经 `features/*/index.ts` 取数，页面自身不写 HTTP。**4 条扩展路由**（团队申请 / 通知中心 / 群发新建 / 同步作业）已实现但**不计入 43 页**，见 §1 表内 `—（扩展）` 行。

> 实现落地（2026-12-09，W6-01）：`src/features/` 为 15 个目录——`admin` 拆成 `admin-users/admin-roster/admin-classes/admin-ops`，`export` 目录名为 `exports`；§3 的 13 feature 是设计口径，页面-域归属不变。

---

## 1. 页面主表

> 角色 S=学生 A=助教 D=管理员 T=教师（08 §0）。五态 = 空/加载/错误/无权限/长文本（见 §5）。移动 = ≤640 断点要点。
> **路由口径**：43 页为目标 IA；实现以 `src/app/router/index.ts` 为准（**53 条路由记录**，含扩展路由、子路由与旧 `/admin/*` 永久 redirect）。扩展路由在表内以 `—（扩展）` 标注、**不计入 43 页**。

### 1.1 公开页（`meta.public`，无会话）

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API | 五态/移动 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P01 | 登录 | `/login` | `pages/login` | auth | 未登录 | `POST/GET/DELETE /api/auth/session` | 表单错误态 + 429 提示 / 单列卡片 |
| P02 | 注册（学生认领 / 教师邀请码 双 Tab） | `/register` | `pages/register` | auth | 未登录 | `POST /api/auth/claim-registrations`、`POST /api/auth/teacher-registrations` | 400/404/409/422 行内提示 / 单列 |
| P03 | 插件授权（**非弹窗上下文则阻断**） | `/plugin/authorize` | `pages/plugin-authorize` | oj | S A D（T 403） | `POST /api/plugin-authorizations`、`DELETE /api/plugin-authorizations/{id}` | 成功/失败/超时三态 / 单卡居中 |

> P03 是**前端私有页**（脚本 `window.open` 打开、用户确认后回传一次性 code），不是 userscript 本体；旧路径 `/plugin/sync/authorize` 作废。

### 1.2 登录后壳内页

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API |
| --- | --- | --- | --- | --- | --- | --- |
| P04 | 首页 | `/` | `pages/home` | stats + task + contest + oj | S A D T | `/api/users/{id}/statistics`、`/heatmap`、`/platforms`、`/api/tasks`、`/api/contests`、`/api/contest-calendar`、`/api/task-badge-counts` |
| P05 | 训练（热力图与趋势） | `/training` | `pages/training` | stats | S A D T | `/api/users/{id}/statistics`、`/heatmap`（`mode=submit|ac`、`from/to`） |
| P06 | 用户主页（他人） | `/users/:id` | `pages/user-profile` | stats + org + team | S A D T | `/api/users/{id}`、`/statistics*`、`/api/classes/{id}/statistics`、`/api/teams/{id}` |
| P07 | 我的资料（含**成就卡**） | `/me/profile` | `pages/me-profile` | auth + org + oj + stats | S A D（T 无 OJ 段） | `PATCH /api/users/{id}`、`/api/users/{id}/password-resets`、`/api/oj-accounts*`、`/api/users/{id}/statistics`、`GET /api/achievements` |
| P08 | OJ 绑定与同步进度 | `/me/oj` | `pages/me-oj` | oj | S A D（T 403/隐藏） | `/api/oj-accounts*`、`/api/oj-accounts/{id}/sync-state`、`/api/sync-jobs/{id}`、`/api/plugin-authorizations*` |
| P09 | 插件安装说明 | `/userscript` | `pages/userscript-help` | oj | S A D T（只读） | 无（静态，内容源 `pages/userscript-help`；展示脚本版本与协议要求） |
| P10 | 我的提交（动态流，游标分页） | `/me/submissions` | `pages/me-submissions` | stats | S A D T | `GET /api/submissions`（游标） |
| P11 | 我的导出 | `/me/exports` | `pages/my-exports` | export | S A D（T 无导出权限） | `GET /api/export-jobs`、`/api/export-jobs/{id}`、`/api/export-jobs/{id}/file` |
| P12 | 我的收藏 | `/me/favorites` | `pages/favorites` | culture | S A D T | `GET /api/culture/articles`（`favorited=me`） |

### 1.3 全站浏览

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API |
| --- | --- | --- | --- | --- | --- | --- |
| P13 | 排行榜（原 `/statistics` 已并入） | `/rank` | `pages/rank` | rank + org | S A D T | `GET /api/rankings?scope=GLOBAL|CLASS|TEAM&period=CAREER|WEEK&cursor` |
| P14 | 班级详情 | `/classes/:id` | `pages/class-detail` | stats + org + rank | S A D T（只读） | `GET /api/classes/{id}`、`/statistics`、`/members` |
| P15 | 团队列表 | `/teams` | `pages/teams` | team | S A D（T 只读） | `GET /api/teams`、`GET /api/team-applications` |
| —（扩展） | 我的入队申请（组长待审批） | `/teams/applications` | `pages/teams/TeamApplicationsPage.vue` | team | S A D | `GET /api/team-applications`、`PATCH /api/team-applications/{id}`、`POST /api/team-applications/{id}/viewed`、`DELETE /api/team-applications/{id}`（**扩展，不计入 43 页**） |
| P16 | 团队详情 | `/teams/:id` | `pages/team-detail` | team + stats + rank | S A D T（T 只读） | `/api/teams/{id}`、`/members`、`/statistics`、`/api/team-applications`、`/api/team-ownership-transfers` |
| P17 | 任务列表 | `/tasks` | `pages/tasks` | task | S A D T | `GET /api/tasks`（scope）、`/api/task-badge-counts` |
| P18 | 任务详情 | `/tasks/:id` | `pages/task-detail` | task + stats | 参与者/创建者/staff | `/api/tasks/{id}`、`/statistics`、`/checks`、`/progress`、`/api/task-targets/{type}/{id}/summary` |
| P19 | 任务表单（新建/编辑） | `/tasks/new`、`/tasks/:id/edit` | `pages/task-form` | task + org + team | 按 08 §0.1 `task.create_*` | `POST/PATCH /api/tasks*`、`/api/classes`、`/api/teams`、`POST /api/problems/resolve`（粘贴解析） |
| P20 | 比赛列表（我的比赛） | `/contests` | `pages/contests` | contest | S A D T | `GET /api/contests` |
| P21 | 比赛详情（站内榜） | `/contests/:id` | `pages/contest-detail` | contest + rank | S A D T | `GET /api/contests/{id}/matrix` |
| P22 | 赛历 | `/contest-calendar` | `pages/contest-calendar` | contest | S A D T | `GET /api/contest-calendar?phase&from&to&platform` |
| P23 | 文化列表 | `/culture` | `pages/culture` | culture | S A D T | `GET /api/culture/articles` |
| P24 | 文化详情 | `/culture/:id` | `pages/culture-detail` | culture | S A D T | `/api/culture/articles/{id}`、`/likes`、`/favorites` |
| P25 | 文化投稿/编辑 | `/culture/new`、`/culture/:id/edit` | `pages/culture-form` | culture | S（投稿）/A D T（直接发布） | `POST/PATCH /api/culture/articles*`、`POST /api/culture/assets` |
| P26 | 文化审核 | `/culture/review` | `pages/culture-review` | culture | A D T | `GET /api/culture/articles?status=PENDING`、`PATCH .../{id}` |
| P27 | 荣誉墙 | `/culture/honors` | `pages/culture-honors` | culture | S A D T（写 D/T） | `GET/POST/PATCH/DELETE /api/culture/honors` |
| P28 | 公告 | `/bulletins` | `pages/bulletins` | content | S A D T（写 A D T） | `GET /api/bulletins` |
| —（扩展） | 群发新建（异步投递 + 轮询确认） | `/broadcasts/new` | `pages/content/broadcasts/BroadcastComposePage.vue` | content | A D T（staff） | `POST /api/broadcasts`、`GET /api/broadcasts?scope=sent`（**扩展，不计入 43 页**） |
| —（扩展） | 通知中心（群发投递收件箱） | `/messages/notifications` | `pages/content/notifications/NotificationsPage.vue` | content | S A D T | `GET /api/broadcasts?scope=received`、`PATCH /api/broadcasts/{id}/read`、`GET /api/content/unread-counts`（**扩展，不计入 43 页**） |
| P29 | 消息中心（**完整会话**：列表+消息+已读+未读红点；W5 落地） | `/messages`、`/messages/:conversationId` | `pages/messages` | content | S A D T | `GET /api/conversations`、`/api/conversations/{id}/messages`、`POST /api/broadcasts`（staff） |
| P30 | 全组状态（CoachOverview） | `/coach/overview` | `pages/coach-overview` | stats + org | A D T（staff） | `GET /api/classes`、`/api/classes/{id}/statistics`、`/api/users/{id}/statistics`、`/api/rankings?scope=CLASS` |
| P31 | 403 无权限 | `/403` | `pages/forbidden` | 无（`shared/ui` NoPermission） | 全员 | 无 |
| P32 | 404 兜底 | `/:pathMatch(.*)*` | `pages/not-found` | 无 | 全员 | 无 |

### 1.4 后台（`meta.requiresRole: 'admin'`，管理员专属）

| # | 页面 | 路由 | pages 目录 | features | 依赖 API |
| --- | --- | --- | --- | --- | --- |
| A01 | 后台首页 | `/dashboard` | `pages/admin/home` | admin | `GET /api/culture/articles?status=PENDING`、`/api/roster-imports?status=FAILED` |
| A02 | 用户管理 | `/dashboard/users` | `pages/admin/users` | users + org | `GET/PATCH /api/users*`、`POST /api/users/{id}/password-resets`、`/api/classes`、`POST /api/broadcasts` |
| A03 | 教师账号 | `/dashboard/teachers` | `pages/admin/teachers` | users | `GET /api/users?role=TEACHER`、`PATCH /api/users/{id}`、`/password-resets` |
| A04 | 名单导入 | `/dashboard/roster` | `pages/admin/roster` | org | `POST /api/roster-imports`（multipart）、`GET /api/roster-imports`、`GET /api/roster-templates?kind=` |
| A05 | 名单预览/确认 | `/dashboard/roster/:batchId` | `pages/admin/roster-preview` | org | `GET /api/roster-imports/{id}`、`PATCH /api/roster-imports/{id}`（COMMITTED，CAS） |
| A06 | 班级管理 | `/dashboard/classes` | `pages/admin/classes` | org | `/api/classes*`、`/api/class-merges` |
| A07 | 团队管理 | `/dashboard/teams` | `pages/admin/teams` | team | `GET /api/teams`、`PATCH /api/teams/{id}`、`DELETE /api/teams/{id}/members/{uid}` |
| A08 | 文化审核（后台，复用 P26 组件） | `/dashboard/culture` | `pages/admin/culture` | culture | 同 P26 |
| A09 | 任务管理 | `/dashboard/tasks` | `pages/admin/tasks` | task | `GET /api/tasks?scope=ALL`、`PATCH /api/tasks/{id}` |
| A10 | 公告管理 | `/dashboard/bulletins` | `pages/admin/bulletins` | content | `/api/bulletins*` |
| A11 | 运维与系统 | `/dashboard/system` | `pages/admin/system` | admin | `GET /api/operation-logs`、`GET/PATCH /api/system-configs/{key}`、`GET /healthz` |
| —（扩展） | 同步作业（既有能力） | `/dashboard/sync-jobs` | `pages/admin/sync-jobs` | oj | `GET/POST /api/sync-jobs`（GET 列表/轮询，POST 触发重试或新建，409=已有活跃作业；W7-R36 补录；**扩展，不计入 43 页**） |

### 1.5 全局态（非路由页，ErrorBoundary / 守卫 / 拦截器渲染）

| 态 | 触发 | 组件 | 出口 |
| --- | --- | --- | --- |
| 500 / 渲染异常 | ErrorBoundary（W1-F07） | `shared/ui/ErrorState` 整页变体 | 刷新 / 回首页 |
| 会话过期 | 客户端 401 拦截（`/api/auth/session` 与登录接口豁免） | 跳 `/login?redirect=` + Toast | 登录后回跳 |
| 维护降级 | 后端 `/healthz` 503 或全局请求失败率 | **SPA 不做全局维护页**；停机页由 Nginx 静态页承担（W1-B27）；后台 A11 仅展示 `/healthz` 状态 | — |
| 加载骨架 | 路由懒加载 | `shared/ui/LoadingState`（不整页遮罩） | — |

---

## 2. 路由树与守卫

```text
/                            P04 首页（不设 /home、不重定向）
/login                       P01 (public)
/register                    P02 (public)
/plugin/authorize            P03 (authed，无壳，全屏)
/training                    P05
/users/:id                   P06
/me/profile                  P07   ← 含「成就」卡（GET /api/achievements，不建独立路由）
/me/oj                       P08
/userscript                  P09
/me/submissions              P10
/me/exports                  P11
/me/favorites                P12
/rank                        P13
/classes/:id                 P14
/teams                       P15
/teams/applications          —    （扩展：我的入队申请；不计入 43 页）
/teams/:id                   P16
/tasks                       P17
/tasks/new                   P19
/tasks/:id                   P18
/tasks/:id/edit              P19
/contests                    P20
/contest-calendar            P22
/contests/:id                P21
/culture                     P23
/culture/new                 P25
/culture/review              P26   (requiresRole: staff)
/culture/honors              P27
/culture/:id                 P24
/culture/:id/edit            P25
/bulletins                   P28
/broadcasts/new              —    （扩展：群发新建，requiresRole: staff；不计入 43 页）
/messages                    P29
/messages/notifications      —    （扩展：通知中心；不计入 43 页）
/messages/:conversationId    P29
/coach/overview              P30   (requiresRole: staff)
/dashboard                   A01  ┐
/dashboard/users             A02  │
/dashboard/teachers          A03  │
/dashboard/roster            A04  ├ requiresRole: admin
/dashboard/roster/:batchId   A05  │
/dashboard/classes           A06  │
/dashboard/teams             A07  │
/dashboard/culture           A08  │
/dashboard/tasks             A09  │
/dashboard/bulletins         A10  │
/dashboard/system            A11  ┘
/dashboard/sync-jobs         —    （扩展：同步作业；W7-R36 补录，不计入 43 页）
/403                         P31
/:pathMatch(.*)*             P32
```

**守卫规则（`src/app/router`，W1-F03）**

1. `meta.public = true` 仅 `/login`、`/register`；`/plugin/authorize` **不公开**（未登录 → 跳登录并带 `?redirect=`）。
2. 全局 `beforeEach`：非 public 先 `await userStore.ensureInitialized()`（并发去重、失败不缓存）；未登录 → `/login?redirect=<fullPath>`；回跳只接受站内相对路径（防开放重定向）。
3. 角色守卫统一 `meta.requiresRole: 'staff' | 'admin'`（不写两份 guard）：`staff`(A/D/T) → `/coach/overview`、`/culture/review`；`admin`(D) → `/dashboard/*`；不满足 → **`/403`**（显式渲染 P31，不静默回首页）。
4. 不越权渲染：角色只控制显示/入口；数据权限以服务端 403/404 为准（08 §0.1 末句）。
5. 401 统一拦截在 `shared/api/client.ts`：清 store → 跳登录。
6. 已登录访问 `/login`、`/register` → 重定向 `/`。
7. 路由全部懒加载：`() => import('@/pages/<x>/index.vue')`。
8. 侧栏菜单与路由同源：`src/app/nav.ts` 单一定义（label/icon/route/role），禁止页面内写死导航。

---

## 3. feature 目录职责（设计 13 域；当前实现 15 个目录见 §3.1）

统一结构（当前实现）`src/features/<domain>/{api.ts,use<X>.ts,components/,index.ts}`。**当前服务端状态由 feature composable（`use<X>.ts`）+ `ref/computed` + 显式轮询承载；@tanstack/vue-query 已于 2026-12-09 移除（代码从未使用）**。以下 13 域是设计目标口径，当前实现目录见 §3.1。**禁止**：features 之间互相 import；feature 内写页面编排；页面直接 import 生成类型；页面直接 fetch/axios。

| feature（设计） | 域 | api.ts（只做传输转换） | composable（设计：`use<X>.ts`；ref + 显式轮询） | components/ |
| --- | --- | --- | --- | --- |
| `auth` | IAM | 登录/登出/会话、认领注册、教师注册、改密 | `useSessionQuery`（staleTime 长、401 不重试）、`useLoginMutation` | 登录表单、注册双 Tab、改密卡 |
| `users` | IAM | 用户列表/详情/更新/重置密码/状态与角色 | `useUserQuery`、`useUsersQuery` | 用户卡、重置密码弹窗、角色/状态选择器 |
| `org` | ORG | 班级 CRUD/合并/成员、名单导入预览确认、模板下载 | `useClassesQuery`、`useClassMembersQuery`、`useRosterBatchQuery` | 班级选择器、名单差异表、上传组件 |
| `team` | TEAM | 团队 CRUD、成员、申请审批、转让 | `useTeamsQuery`、`useTeamDetailQuery`、`useMyApplicationQuery` | 团队卡、申请弹窗、成员表 |
| `oj` | OJI | OJ 绑定/换绑/解绑、sync-state、插件授权码、同步进度 | `useOjAccounts`、`useSyncState`（显式轮询 + 页面隐藏暂停） | OJ 绑定行、插件授权卡、进度条 |
| `stats` | OJD | 个人统计/热力图/平台、提交流、班级统计、成就 | `useUserStatisticsQuery`、`useHeatmapQuery`、`useSubmissionsInfiniteQuery`、`useAchievementsQuery` | 战报条、热力图卡、平台明细、趋势图、成就卡 |
| `rank` | OJD | 排行榜（游标）、班级/团队榜 | `useRankingsInfiniteQuery` | 排行榜表、范围切换 |
| `contest` | OJI+OJD | 比赛列表/详情矩阵、赛历 | `useContestsQuery`、`useContestMatrixQuery`、`useCalendarQuery` | 比赛卡、矩阵表、赛历项 |
| `task` | TASK | 任务 CRUD/统计/checks/progress/目标汇总/红点、**题目解析** | `useTasksQuery`、`useTaskDetailQuery`、`useTaskStatsQuery`、`useTaskBadgeQuery` | 任务卡、任务项编辑器、对象选择器、粘贴解析 |
| `culture` | CUL | 文章 CRUD/审核/点赞收藏、荣誉、图片上传 | `useArticlesQuery`、`useArticleQuery`、`useHonorsQuery` | 文章卡、审核队列、Markdown 编辑/渲染、图片上传、标签 |
| `content` | CNT | 公告 CRUD、会话/消息、群发 | `useBulletinsQuery`、`useConversationsQuery`、`useMessagesInfiniteQuery` | 公告卡、会话列表、消息气泡、群发表单 |
| `export` | EXP | 导出创建（Idempotency-Key）、状态轮询、列表、下载 | `useExportJobsQuery`、`useExportJobQuery`、`useCreateExportMutation` | 导出弹窗、状态徽章、下载按钮 |
| `admin` | ADM | operation-logs、system-configs、healthz | `useOperationLogs`、`useSystemConfigs` | 日志表、配置表单、后台卡 |

> 上表是**设计口径**（13 域）；表中 `use*Query` 为设计期命名。当前实现没有 vue-query，目录与 composable 命名以 `src/features/` 为准（见 §3.1）。

### 3.1 当前实现目录（代码事实：15 个，以 `src/features` 为准）

| 当前目录 | 对应设计域 | 说明 |
| --- | --- | --- |
| `auth` | auth | 会话 / 登录 / 注册 / 改密 |
| `users` | users（含 org 个人侧） | 资料 / 用户列表；org 的班级个人侧能力落此 |
| `admin-users` | admin（用户） | 后台用户 / 教师管理 |
| `admin-roster` | org（管理员侧） | 名单批次 / 导入预览 / 差异确认 |
| `admin-classes` | org（管理员侧） | 班级 CRUD / 合并 / 成员 |
| `admin-ops` | admin（运维） | operation-logs / system-configs |
| `team` | team | 团队 / 申请审批 / 转让 |
| `oj` | oj | OJ 绑定 / 同步进度 / 插件授权 |
| `stats` | stats | 统计 / 热力图 / 提交 / 成就 |
| `rank` | rank | 排行榜（游标） |
| `contest` | contest | 比赛 / 矩阵 / 赛历 |
| `task` | task | 任务 / 判定 / 统计 / 题目解析 |
| `culture` | culture | 文章 / 审核 / 荣誉 / 图片 |
| `content` | content | 公告 / 会话 / 消息 / 群发 |
| `exports` | export（设计名 `export`） | 导出创建 / 轮询 / 下载；目录名为复数 |

> 当前 **15 个目录** 与设计 **13 域** 的差异是收口期状态：`admin` 拆成 4 个目录，`org` 无独立目录，`export` 落为 `exports`。新增代码按 13 域边界收口，不扩大拆分；目录 / 路由冲突以代码（`src/features`、router）为准。

**shared（跨 feature，不属于任何域）**

| 目录 | 内容 |
| --- | --- |
| `shared/ui` | 五态（Empty/Loading/Error/NoPermission/LongText）、AppButton、AppModal、表格、分页、Toast、主题切换 |
| `shared/utils` | date / verdict / platform / role / pagination / format / validate / markdown / link / imageCompress |
| `shared/stores` | auth（用户/角色）、theme |
| `shared/api` | `client.ts`（openapi-fetch：credentials/CSRF/problem/request-id/401）、`types.ts`（openapi-typescript 生成） |
| `shared/testing` | MSW handlers 基座（W1-F01） |

---

## 4. 权限矩阵 → 前端映射（对齐 08 §0.1）

标记：**显** = 入口显示；**隐** = 入口隐藏（不显式 403）；**禁** = 页面内控件禁用 + 后端 403。

| 08 §0.1 动作 | S | A | D | T | 前端落点 |
| --- | --- | --- | --- | --- | --- |
| users.read | 显 | 显 | 显（含 email） | 显 | P06；email 仅 A02/A03；字段边界见 08 §0.1 |
| users.update_self | 显 | 显 | 显 | 显 | P07 资料编辑区 |
| users.update_other / delete / role_status | 隐 | 隐 | 显 | 隐 | A02；A03 教师禁用/启用 |
| classes.read | 显 | 显 | 显 | 显 | P14；A06 |
| classes.write / roster.write | 隐 | 隐 | 显 | 隐 | A06 / A04·A05 |
| team.create/apply | 显 | 显 | 显 | 隐 | P15/P16 建队/申请入口 |
| team.review/remove/transfer/disband | 组长 | 组长 | 显 | 隐 | P16 组长操作区；A07 强制解散 |
| oj_account.bind/sync | 显 | 显 | 显 | 隐 | P08；P07 OJ 段对 T 隐藏 |
| oj_account.manage_other | 隐 | 隐 | 显 | 隐 | A02 用户详情内 OJ 概览 |
| task.create_personal | 显 | 显 | 显 | **显**（可建个人任务） | P19 target=self |
| task.create_class | 隐 | 显（自班） | 显 | 显 | P19 班级对象选择器 |
| task.create_team | 组长 | 组长 | 显 | 显 | P19 团队对象选择器 |
| task.update_archive | 创建者 | 创建者 | 显 | 创建者 | P18/P19 归档 |
| task.manual_check | 隐 | 显 | 显 | 显 | P18 人工确认/撤销 |
| task.stats_export | 隐 | 显（自班） | 显 | 显 | P18 统计与导出 |
| culture.publish_direct | 隐（投稿） | 显 | 显 | 显 | P25 按钮文案与状态提示 |
| culture.review | 隐 | 显 | 显 | 显 | P26 / A08 |
| culture.pin | 隐 | 隐 | 显 | 显 | P24 置顶开关（>3 禁用并提示） |
| culture.honor_write | 隐 | 隐 | 显 | 显 | P27 |
| bulletin.write | 隐 | 显 | 显 | 显 | P28；A10 |
| conversation.read_write | 显 | 显 | 显 | 显 | P29（仅本人会话） |
| broadcast.send | 隐 | 显 | 显 | 显 | P29；A02 页头群发 |
| statistics.read | 显 | 显 | 显 | 显 | P04/P05/P06/P13/P14 |
| export.create_self | 显 | 显 | 显 | **隐** | P11/P07（T 不显示） |
| export.create_class_team_task | 隐 | 显（自班） | 显 | 显 | 导出弹窗（P18、A06） |
| export.download | 发起人 | 发起人 | 发起人 | 发起人 | P11 仅本人 job |
| admin.roster/classes/users/teams/logs/config | 隐 | 隐 | 显 | 隐 | A02/A04/A06/A07/A11 |

**导航可见性**：侧栏「管理」仅 ADMIN；「全组状态」仅 staff；「我的 → OJ 绑定」「我的 → 导出」仅非教师；「任务」全员（教师可建个人任务）。

---

## 5. 与 08 §4 的 API 资源对齐

> 规则：每页只经 feature api 调用；**分页**一律游标（`cursor`+`limit`，composable 内手写 `nextCursorOf` + 加载更多；vue-query 已移除）；**轮询**仅导出/同步进度/消息未读，用显式 `setTimeout` 且页面隐藏暂停。

| 08 §4 资源 | 页面 | 分页 | 轮询 | 备注 |
| --- | --- | --- | --- | --- |
| `/api/auth/session` | P01、全局守卫 | 否 | 否 | GET 恢复会话 |
| `/api/auth/claim-registrations`、`/api/auth/teacher-registrations` | P02 | 否 | 否 | 201 后引导登录 |
| `/api/plugin-authorizations*`（私有） | P03、P08 | 否 | 否 | Session+CSRF |
| `/api/plugin/*`（公开） | **无页面** | — | — | 仅油猴脚本调用（W3d-08） |
| `/api/users*`、`/password-resets` | P06、P07、A02、A03 | 是 | 否 | 改 student_id → 422 |
| `/api/classes*`、`/class-merges`、`/roster-imports*`、`/roster-templates` | P14、P19、P30、A01、A04、A05、A06 | 是 | 否 | 模板下载走 Blob |
| `/api/teams*`、`/team-applications`、`/team-ownership-transfers` | P15、P16、P17(对象)、A07 | 是 | 否 | 审批并发 409 |
| `/api/oj-accounts*`、`/sync-jobs*` | P04、P05、P08 | 否 | **是** | 隐藏暂停；失败带 error_code |
| `/api/users/{id}/statistics*` | P04、P05、P06、P30 | 否 | 否 | 周期参数化 |
| `/api/achievements` | **P07（成就卡）** | 否 | 否 | 只渲染后端结果，前端不算成就 |
| `/api/rankings` | P04、P13、P14、P30 | **是** | 否 | 60s 快照 |
| `/api/classes/{id}/statistics`、`/teams/{id}/statistics` | P06、P14、P16、P30 | 否 | 否 | 力扣日 AC 说明 |
| `/api/submissions` | **P10** | **是** | 否 | 无限滚动 |
| `/api/contests`、`/api/contests/{id}/matrix` | P04、P20、P21 | 否 | 否 | 6h 缓存 |
| `/api/contest-calendar` | P04、**P22** | 是 | 否 | phase/from/to/platform |
| `POST /api/problems/resolve` | **P19**（任务项粘贴解析） | 否 | 否 | 纯函数解析，无写库 |
| `/api/tasks*`、`/api/task-targets/*`、`/api/task-badge-counts` | P04、P17、P18、P19、A09 | 是 | 否 | ARCHIVED 只读快照 |
| `/api/culture/*` | P12、P23、P24、P25、P26、A01、A08 | 是 | 否 | 图片 ≤2MB |
| `/api/bulletins*`、`/api/conversations*`、`/api/broadcasts` | P28、P29、A02、A10 | 是（消息） | 可选（未读轮询） | 私信 W5 完整落地 |
| `/api/export-jobs*` | P11、P18、A06 | 是 | **是** | job 轮询 + Retry-After；Idempotency-Key 必填 |
| `/api/operation-logs`、`/api/system-configs/{key}` | A11 | 是（日志） | 否 | 配置保存确认 |
| `/healthz` | A11、全局维护态判定 | 否 | 否 | 仅本机/内网；前端只读 |

**无前端调用方的资源**：全部 `/api/plugin/*`（公开，仅脚本）。**无资源对应的页面**：P09、P31、P32。

---

## 6. 已定口径（原草案 7 问 + 10 缺口，均为最终裁决）

| 项 | 已定口径 |
| --- | --- |
| 首页路由（Q1） | `/` 即首页（P04）；不设 `/home`、不做重定向。 |
| 旧 `/statistics` 概览页（Q2） | **删除**，信息并入 `/rank`（P13）。 |
| 班级详情（Q3） | 独立页 `/classes/:id`（P14），可深链。 |
| 私信 UI 范围（Q4 / G4） | **完整会话**（列表+消息+已读+未读红点），W5 落地；W1~W4 只做公告与群发投递收件箱。 |
| 教师任务入口（Q5） | **显示**（教师可建个人任务，08 §0.1 `task.create_personal`=✅）。 |
| 403/404（Q6 / G6） | 新增 `/403`（P31）与 404 兜底（P32）；守卫**跳转** `/403` 而非静默回首页。 |
| 用户主页路径（Q7） | `/users/:id`（与 `/api/users/{id}` 同形）。 |
| 成就展示（G1） | 并入资料页 `/me/profile`（P07）的「成就」卡，只渲染 `GET /api/achievements`，**不建独立路由**。 |
| 提交流（G2） | `/me/submissions`（P10），游标分页。 |
| 题目解析（G3） | 新增私有资源 `POST /api/problems/resolve`（OJD，W3a-06；入参 urls[]/text，出参 平台+题目 key+题名+规范化 URL；**纯函数无写库**），P19 粘贴解析依赖它（08 §4 已列）。 |
| 维护页（G5） | SPA **不做**全局维护页；停机维护由 Nginx 静态页承担（W1-B27）；后台 A11 仅展示 `/healthz`。 |
| 赛历（G7） | 拆两页：`/contests`（我的比赛，P20）与 `/contest-calendar`（赛历，P22）。 |
| 插件授权页（G8） | `/plugin/authorize`（P03，SPA 内部路由）；旧 `/plugin/sync/authorize` 作废，W3d-08 按此改。 |
| userscript 说明页（G9） | 保留 `/userscript`（P09），内容源 `pages/userscript-help`（版本/协议要求来自运行时常量），W1-F 起实现。 |
| 用户公开字段（G10） | 公开：id/username/name/avatar_url/role/班级名/团队名/统计数字；非公开：student_id（仅本人，ADMIN/staff 按需）、email（仅 ADMIN）、OJ 账号名（仅本人与 ADMIN）；密码与令牌永不返回（08 §0.1）。 |

---

## 7. 旧 → 新覆盖自检（无未归属页面）

| 旧 view（tag 内） | 旧路由 | 新页面 |
| --- | --- | --- |
| Login.vue / Register.vue | `/login`、`/register` | P01 / P02 |
| Home.vue | `/` | P04（保持 `/`） |
| Training.vue | `/training` | P05 |
| Profile.vue | `/profile?id=` | P06（改 `/users/:id`） |
| ChangeProfile.vue | `/changeProfile` | P07（拆出 OJ 段 → P08） |
| AllActivities.vue | `/allActivities` | P10（`/me/submissions`） |
| StatisticsOverview.vue | `/statistics` | 删除，并入 P13 |
| Rank.vue | `/rank` | P13 + P14 |
| Teams.vue / Teams/Detail.vue | `/teams`、`/teams/:id` | P15 / P16 |
| MyExports.vue | `/my-exports` | P11（`/me/exports`） |
| CoachOverview.vue | `/coach/overview` | P30 |
| Culture*.vue（5） | `/culture*` | P23/P24/P25/P26/P27 |
| Favorites.vue | `/favorites` | P12（`/me/favorites`） |
| Tasks*.vue（3） | `/tasks*` | P17/P18/P19 |
| Contest.vue / Contest/Details.vue | `/contest*` | P20/P21（复数化） |
| Bulletin.vue | `/bulletin` | P28 + P29（公告与私信拆分） |
| plugin/SyncAuthorize.vue | `/plugin/sync/authorize` | P03（`/plugin/authorize`） |
| NotFound.vue | `/:pathMatch(.*)*` | P32 |
| Dashboard/*.vue（12） | `/dashboard/*` | A01~A11（Layout 归 `pages/admin/layout`） |
| （无） | — | P08、P09、P22、P31（4 个新增页）+ §1.5 四个全局态 |

**结论**：旧 42 个 view 100% 有归属，无未归属页面。

---

## 8. 旧资产复用落点

### 8.1 components（38 个文件 = 31 SFC + 7 ts/test）

| 旧文件 | 去向 |
| --- | --- |
| `ui/AppButton.vue`、`ui/AppModal.vue` | `shared/ui`（v11 基线，W1-F06） |
| `states/{EmptyState,ErrorState,LoadingState,NoPermission}.vue` | `shared/ui/states`（补 LongText，W1-F05） |
| `ToastNotification.vue`、`toastIds.ts` | `shared/ui/toast`（事件总线改 store/composable） |
| `BaseLayout.vue`、`Footer.vue` | `src/app/layout`（壳拆分 + 主题切换） |
| `HeatmapCard.vue`、`heatmapUtils.ts`、`AsyncLineChart.vue`、`PlatformRows.vue` | `features/stats/components`（依赖 `utils/api` 的部分改 props） |
| `home/{MyTasksCard.vue,datetime.ts,heatmapYear.ts,verdict.ts}` | `features/task/components` + `shared/utils` |
| `task/{TaskItemEditor,TaskItemPasteModal,TaskTargetPicker}.vue` | `features/task/components`（去内部 API 调用，改 emit + hook） |
| `culture/{CultureCard,CultureReviewQueue,HonorCard,ImageUploader,MarkdownEditor,MarkdownView,TagInput}.vue` | `features/culture/components` |
| `export/ExportDialog.vue` | `features/export/components` |
| `admin/ResetPasswordDialog.vue` | `features/users/components` |
| `auth/AuthBrand.vue` | `features/auth/components` |
| `confirm.vue`、`LoadingOverlay.vue` | `shared/ui`（并入 AppModal / LoadingState） |
| `__tests__/*`（3 个） | 随组件迁移或删除，由 W1-F0x 重写（附录 I §3 测试独立化） |

### 8.2 utils（30 个非测试文件；\* = 依赖已删 api.ts，需改签名）

| 旧文件 | 去向 |
| --- | --- |
| `date.ts`、`verdict.ts`、`platform.ts`、`role.ts`、`validate.ts`、`link.ts`、`markdown.ts`、`imageCompress.ts` | `shared/utils/`（直接迁移；role 枚举改后端字符串） |
| `pagination.ts`、`format.ts` | `shared/utils/`（迁移后改游标语义 / 需评审） |
| `theme.ts` | `shared/stores/theme.ts`（改 store） |
| `toast.ts` \* | `shared/ui/toast`（去 stdResponse 依赖） |
| `cookie.ts` | **废弃**（会话 Cookie 由后端 HttpOnly，前端不做可用性探测） |
| `hash.ts`（crypto-js） | **删除**（ADR-017：无客户端预哈希） |
| `http.ts`（axios） | **删除**，由 `shared/api/client.ts`（openapi-fetch）替代 |
| `trainingStatus.ts` \*、`rank.ts` \*、`statistics.ts` \* | `features/stats/utils`、`features/rank/utils` |
| `exportQuery.ts` \*、`task.ts` \*、`taskDraft.ts` \* | `features/export/utils`、`features/task/utils` |
| `team.ts` \*、`culture.ts` \*、`admin.ts` \*、`anno.ts` \*、`syncTime.ts` \*、`activationRefresh.ts` \* | 相应 `features/*/utils` |
| `pluginSync.ts` \*（627 行，最大） | `features/oj/utils`；与脚本协议耦合，随 W3d-08 重写 |
| `problemPaste.ts` \* | `features/task/utils`（依赖 `POST /api/problems/resolve`） |
| `bulletinEditor.ts`、`type.ts` | **删除**（00 §6-7；旧 stdResponse 类型由生成类型替代） |

### 8.3 CSS / 静态资源

| 旧文件 | 去向 |
| --- | --- |
| `assets/css/theme.css`（三主题 token） | `shared/ui/styles/theme.css`（v11 基线，不动色值） |
| `assets/css/design-system.css` | `shared/ui/styles/design-system.css` |
| `assets/css/{table,navagation,fontsize}.css` | `shared/ui/styles/`（fontsize 仅老页兜底，新页不引） |
| `public/userscript/*.js`（2 个，101KB bundle） | **保持不动**（W0-08 已确认源码缺失）；W3d-08 以 bundle 为 oracle 在 `packages/userscript/` 重写 |
| `deploy/nginx/locations.inc` | 留到 W1-B27 重写 |

---

## 9. 验收自检（对照 06 W0-06）

| 验收项 | 结果 |
| --- | --- |
| 页面-路由-域-权限-API 清单齐备 | §1（43 页）+ §3（13 个设计 feature）+ §4（权限）+ §5（API） |
| 含 `src/pages` 分层 | §1 pages 列 + §3 shared/features 划分 + ADR-013 四层 |
| 含 CoachOverview 全组页 | P30 |
| 含油猴脚本页面 | P03（授权页）+ P09（说明页）+ §5「`/api/plugin/*` 仅脚本调用」 |
| 无未归属页面 | §7：旧 42 view 100% 归属；§6 全部口径已定，无待定项 |
| 双副本一致 | `diff -rq docs/架构重构 juxfe-algo-backend/docs/架构重构` 0 输出 |
