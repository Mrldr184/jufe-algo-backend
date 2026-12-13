# J · 前端信息架构（IA）清单

> 状态：现行（2026-12-13）。
> 口径：本文是**前端页面/路由/守卫/feature/权限/API 的唯一清单**；与 03 §4（模块映射）、08 §0.1（权限）、08 §4（API 资源）、ADR-013（四层 + 生成客户端）一致。**进度表不随仓库维护**。
> 旧实现基线：`juxfe-algo-frontend` tag `legacy-before-greenfield`（ff574ef）；旧 `src/views` 42 个文件已清场，本文「旧页面列」来自 tag 内只读读取。

---

## 0. 结论速览

| 项 | 结论 |
| --- | --- |
| 页面总数 | **43 个路由级页面** = 用户侧 32（P01~P34；P22 赛历并入 P20、P29 私信已下线）+ 后台 11（A01~A12，A05 名单预览/确认页已取消，A08 复用 P26 组件）；**另有 2 条扩展路由**（`/teams/applications`、`/dashboard/sync-jobs`），**不计入 43 页**；实现以 `src/app/router/index.ts` 为准（按路由表中带页面组件的记录计 **50 条路由**）。P29 编号作废、不再复用，P30~P34 顺延 |
| pages 目录 | 顶层 22 个页面目录（另有 `__tests__`）；`pages/admin/*` 14 个页面目录；页面组件 49 个（47 个直接挂在路由上，其中 3 个被两条路由复用；另 2 个是系统页嵌入子页） |
| 外壳 | 无顶栏；侧栏 260px（>860 可折叠为 72px 图标栏，≤860 变抽屉）；6 组菜单可折叠；内容区最大 1200px 居中；页面标题由面包屑末级承担（`shared/ui/PageHeader`） |
| 全局态 | 4 个非路由态（500 异常 / 401 会话过期 / 维护降级 / 加载骨架） |
| features | **13 个（设计口径）**：auth / users / org / team / oj / stats / rank / contest / task / culture / content / export / admin（实现落地为 17 个目录，含后加的 `foundation`，见 §3.1） |
| 旧页面覆盖 | 旧 42 个 view → 新 43 页，**无遗漏**（§7） |
| 复用资产 | components 38 → 3 类去向；utils 30 纯函数 → `shared/utils` 或废；CSS 5 → `shared/ui/styles`（§8） |
| 已定口径 | 见 §6（**无待定项**） |

**一句话 IA**：`/login|/register`（公开）→ 壳内 6 组（主菜单 / 社区与内容 / 我的 / 内容管理 / 后台管理 / 游客）→ `/dashboard/*` 管理员 11 页（+ 扩展 `/dashboard/sync-jobs`）；所有页面只经 `features/*/index.ts` 取数，页面自身不写 HTTP。**2 条扩展路由**（团队申请 / 同步作业）已实现但**不计入 43 页**，见 §1 表内 `—（扩展）` 行；通知中心与群发新建已随消息中心下线删除，旧路径改为永久 redirect。

> 实现落地（2026-12-13）：`src/features/` 为 17 个目录——`admin` 拆成 `admin-users/admin-roster/admin-classes/admin-ops`，`home` 为首页卡片编排目录，`export` 目录名为 `exports`，`foundation` 为后加的赞助与经费目录（无后端域、无 API，见 §3.1）；§3 的 13 feature 是设计口径，页面-域归属不变。

---

## 1. 页面主表

> 角色 S=学生 A=助教 D=管理员 T=教师（08 §0）。五态 = 空/加载/错误/无权限/长文本（见 §5）。移动 = ≤640 断点要点。
> **路由口径**：43 页为目标 IA；实现以 `src/app/router/index.ts` 为准（路由表中带页面组件的记录 **50 条**，另有扩展路由、子路由与旧 `/admin/*` 永久 redirect）。扩展路由在表内以 `—（扩展）` 标注、**不计入 43 页**。

### 1.1 公开页（`meta.public`，无会话）

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API | 五态/移动 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P01 | 登录（含「记住我（最长 30 天）」复选框，默认勾选，ADR-030） | `/login` | `pages/login` | auth | 未登录 | `POST/GET/DELETE /api/auth/session`（`LoginRequest.remember`） | 表单错误态 / 单列卡片 |
| P02 | 注册（学生认领 / 教师邀请码 双 Tab） | `/register` | `pages/register` | auth | 未登录 | `POST /api/auth/claim-registrations`、`POST /api/auth/teacher-registrations` | 400/404/409/422 行内提示 / 单列 |
| P03 | 插件授权（**非弹窗上下文则阻断**） | `/plugin/authorize` | `pages/plugin-authorize` | oj | S A D（T 403） | `POST /api/plugin-authorizations`、`DELETE /api/plugin-authorizations/{id}` | 成功/失败/超时三态 / 单卡居中 |

> P03 是**前端私有页**（脚本 `window.open` 打开、用户确认后回传一次性 code），不是 userscript 本体；旧路径 `/plugin/sync/authorize` 作废。

### 1.2 登录后壳内页

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API |
| --- | --- | --- | --- | --- | --- | --- |
| P04 | 首页（仪表盘 / 公告 / 我的提交 / 近期比赛 四张卡 + 新手引导） | `/` | `pages/home` | home | S A D T | `/api/users/{id}/statistics`（TODAY/WEEK）、`/api/submissions`（最新 5）、`/api/bulletins`（最新 3）、`/api/contests`（最近 3）、`/api/oj-accounts`（新手引导判定） |
| P05 | 训练（战报 / 热力图 / 趋势 / 平台维度） | `/training` | `pages/training` | stats | S A D T | `/api/users/{id}/statistics`、`/heatmap`（`mode=submit|ac`、`from/to`）、`/platforms` |
| P06 | 用户主页（他人） | `/users/:id` | `pages/user-profile` | stats + users（团队归属卡） | S A D T | `/api/users/{id}`、`/statistics*`、`/api/classes/{id}/statistics`、`/api/users/{id}/team` |
| P07 | 我的资料（资料编辑 / 改密 / OJ 段 / 统计摘要；**不含成就卡**） | `/me/profile` | `pages/me` | auth + org + oj + stats | S A D（T 无 OJ 段） | `PATCH /api/users/{id}`、`/api/users/{id}/password-resets`、`/api/oj-accounts*`、`/api/users/{id}/statistics` |
| P33 | 称号与成就（成就墙：已解锁计数、分类 / 解锁状态 / 稀有度三类筛选与排序；隐藏未解锁显示「???」） | `/me/achievements` | `pages/me/achievements` | stats | S A D T（登录后只读） | `GET /api/achievements`（一次拉全量；筛选与排序为前端本地纯函数，不重复请求） |
| P08 | OJ 绑定与同步进度 | `/me/oj` | `pages/me/oj` | oj | S A D（T 403/隐藏） | `/api/oj-accounts*`、`/api/oj-accounts/{id}/sync-state`、`/api/sync-jobs/{id}`、`/api/plugin-authorizations*` |
| P09 | 插件安装说明 | `/userscript` | `pages/userscript-help` | oj | S A D T（只读） | 无（静态，内容源 `pages/userscript-help`；展示脚本版本与协议要求） |
| P10 | 我的提交（动态流，游标分页） | `/me/submissions` | `pages/me/submissions` | stats | S A D T | `GET /api/submissions`（游标） |
| P11 | 我的导出 | `/me/exports` | `pages/exports` | export | S A D（T 无导出权限） | `GET /api/export-jobs`、`/api/export-jobs/{id}`、`/api/export-jobs/{id}/file` |
| P12 | 我的收藏 | `/me/favorites` | `pages/favorites` | culture | S A D T | `GET /api/culture/articles`（`favorited=me`） |

### 1.3 全站浏览

| # | 页面 | 路由 | pages 目录 | features | 角色 | 依赖 API |
| --- | --- | --- | --- | --- | --- | --- |
| P13 | 排行榜（范围下拉：全站 / 我的班级 / 我的团队；原 `/statistics` 已并入） | `/rank` | `pages/rank` | rank + org | S A D T | `GET /api/rankings?scope=GLOBAL|CLASS|TEAM&period=CAREER|WEEK&cursor`（`scope_id` 由下拉项带出，不手填 UUID） |
| P14 | 班级详情 | `/classes/:id` | `pages/class-detail` | stats + org + rank | S A D T（只读） | `GET /api/classes/{id}`、`/statistics`、`/members` |
| P15 | 团队列表 | `/teams` | `pages/teams` | team | S A D（T 只读） | `GET /api/teams`、`GET /api/team-applications` |
| —（扩展） | 我的入队申请（组长待审批） | `/teams/applications` | `pages/teams/TeamApplicationsPage.vue` | team | S A D | `GET /api/team-applications`、`PATCH /api/team-applications/{id}`、`POST /api/team-applications/{id}/viewed`、`DELETE /api/team-applications/{id}`（**扩展，不计入 43 页**） |
| P16 | 团队详情 | `/teams/:id` | `pages/teams` | team + stats + rank | S A D T（T 只读） | `/api/teams/{id}`、`/members`、`/statistics`、`/api/team-applications`、`/api/team-ownership-transfers` |
| P17 | 任务列表 | `/tasks` | `pages/tasks` | task | S A D T | `GET /api/tasks`（scope）、`/api/task-badge-counts` |
| P18 | 任务详情 | `/tasks/:id` | `pages/tasks` | task + stats | 参与者/创建者/staff | `/api/tasks/{id}`、`/statistics`、`/checks`、`/progress`、`/api/task-targets/{type}/{id}/summary` |
| P19 | 任务表单（新建/编辑） | `/tasks/new`、`/tasks/:id/edit` | `pages/tasks` | task + org + team | 按 08 §0.1 `task.create_*` | `POST/PATCH /api/tasks*`、`/api/classes`、`/api/teams`、`POST /api/problems/resolve`（粘贴解析） |
| P20 | 比赛（单页三 Tab：我参加过的 / 全部比赛 / 赛历） | `/contests`（`?tab=`：joined / all / calendar） | `pages/contests` | contest | S A D T | `GET /api/contests`、`GET /api/contest-calendar` |
| P21 | 比赛详情（排行榜） | `/contests/:id` | `pages/contests` | contest + rank | S A D T | `GET /api/contests/{id}/matrix` |
| P23 | 文化列表 | `/culture` | `pages/culture` | culture | S A D T | `GET /api/culture/articles` |
| P24 | 文化详情 | `/culture/:id` | `pages/culture` | culture | S A D T | `/api/culture/articles/{id}`、`/likes`、`/favorites`、`DELETE /api/culture/articles/{id}?confirm_title=`（作者或 staff，硬删除） |
| P25 | 文化投稿/编辑 | `/culture/new`、`/culture/:id/edit` | `pages/culture` | culture | S（投稿）/A D T（直接发布） | `POST/PATCH /api/culture/articles*`、`POST /api/culture/assets` |
| P26 | 文化审核 | `/culture/review` | `pages/culture` | culture | A D T | `GET /api/culture/articles?status=PENDING`、`PATCH .../{id}`、`DELETE .../{id}?confirm_title=`（逐行删除） |
| P27 | 荣誉墙 | `/culture/honors` | `pages/culture` | culture | S A D T（写 D/T） | `GET/POST/PATCH/DELETE /api/culture/honors` |
| P28 | 公告 | `/bulletins` | `pages/content/bulletins` | content | S A D T（写 A D T） | `GET /api/bulletins` |
| P30 | 全组状态（CoachOverview） | `/coach/overview` | `pages/coach-overview` | stats + org | A D T（staff） | `GET /api/classes`、`/api/classes/{id}/statistics`、`/api/users/{id}/statistics`、`/api/rankings?scope=CLASS` |
| P31 | 403 无权限 | `/403` | `pages/forbidden` | 无（`shared/ui` NoPermission） | 全员 | 无 |
| P32 | 404 兜底 | `/:pathMatch(.*)*` | `pages/not-found` | 无 | 全员 | 无 |
| P34 | 赞助与经费（枫零基金公示：档位 / 鸣谢墙 / 支出台账 / 赞助流程） | `/support` | `pages/support` | foundation | S A D T（登录后只读） | **无后端 API**：本期为前端示例数据（`IS_DEMO`），接契约后由 `features/foundation/api.ts` 替换 |

> P22（赛历）不再是独立页面：已并入 P20 的「赛历」Tab；`/contest-calendar` 保留永久 redirect 到 `/contests?tab=calendar`，**不计入 43 页**。
>
> P29（私信）已下线：页面与两个路由删除，`/messages` 与 `/messages/:conversationId` 永久 redirect 到 `/`（主页），`/messages/notifications` 仍到公告页；后端 5 个私信 operation 标 `deprecated` 过渡保留，下一版本删除（08 §2.14-2）。P29 编号作废、不复用。
>
> P33/P34/A12 为后加页：`/me/achievements`（P33）有后端接口 `GET /api/achievements`；`/support`（P34）与后台 `/dashboard/foundation`（A12）**当前无后端 API**，数据来自 `features/foundation/data.ts` 的示例种子（`IS_DEMO=true`，虚构化名），接契约后只替换 feature 的 api 层。

### 1.4 后台（`meta.requiresRole: 'admin'`，管理员专属）

| # | 页面 | 路由 | pages 目录 | features | 依赖 API |
| --- | --- | --- | --- | --- | --- |
| A01 | 后台首页 | `/dashboard` | `pages/admin/home` | admin | `GET /api/culture/articles?status=PENDING`、`/api/roster-imports?status=FAILED` |
| A02 | 用户管理 | `/dashboard/users` | `pages/admin/users` | users + org | `GET/PATCH /api/users*`、`POST /api/users/{id}/password-resets`、`/api/classes` |
| A03 | 教师账号 | `/dashboard/teachers` | `pages/admin/teachers` | users | `GET /api/users?role=TEACHER`、`PATCH /api/users/{id}`、`/password-resets` |
| A04 | 名单导入（上传即生效）+ 导入记录 + 学生名单（浏览 / **单条新增** / 改删 / 按班型清空） | `/dashboard/roster`（`?tab=students` 切学生名单） | `pages/admin/roster` | org | `POST /api/roster-imports`（multipart：kind/source/file）、`GET /api/roster-imports`（游标，kind/status 过滤）、`GET /api/roster-templates?kind=`、`GET/POST /api/roster-students`、`PUT/DELETE /api/roster-students/{studentId}`、`POST /api/roster-clear` |
| A06 | 班级管理 | `/dashboard/classes` | `pages/admin/classes` | org | `/api/classes*`、`/api/class-merges` |
| A07 | 团队管理 | `/dashboard/teams` | `pages/admin/teams` | team | `GET /api/teams`、`PATCH /api/teams/{id}`、`DELETE /api/teams/{id}/members/{uid}` |
| A08 | 文化管理（后台，复用 P26 组件并开 adminMode） | `/dashboard/culture` | `pages/admin/culture` | culture | 同 P26；另有状态 Tab（待审核 / 已发布 / 已驳回）与逐行删除（硬删除，`confirm_title`） |
| A09 | 任务管理 | `/dashboard/tasks` | `pages/admin/tasks` | task | `GET /api/tasks?scope=ALL`、`PATCH /api/tasks/{id}` |
| A10 | 公告管理 | `/dashboard/bulletins` | `pages/admin/bulletins` | content | `/api/bulletins*` |
| A11 | 运维与系统 | `/dashboard/system` | `pages/admin/system` | admin | `GET /api/operation-logs`、`GET/PATCH /api/system-configs/{key}`、`GET /api/admin/system/health`（服务状态卡；`/healthz` 只给本机探针，页面不读它） |
| A12 | 枫零基金（赞助记录 / 支出台账，只读台账） | `/dashboard/foundation` | `pages/admin/foundation` | foundation | **无后端 API**：与公示页同源示例数据（`IS_DEMO`）；录入 / 审核 / 撤销待接入契约 |
| —（扩展） | 同步作业（既有能力） | `/dashboard/sync-jobs` | `pages/admin/sync-jobs` | oj | `GET/POST /api/sync-jobs`（GET 列表/轮询，POST 触发重试或新建，409=已有活跃作业；**扩展，不计入 43 页**） |

### 1.5 全局态（非路由页，ErrorBoundary / 守卫 / 拦截器渲染）

| 态 | 触发 | 组件 | 出口 |
| --- | --- | --- | --- |
| 500 / 渲染异常 | ErrorBoundary | `shared/ui/ErrorState` 整页变体 | 刷新 / 回首页 |
| 会话过期 | 客户端 401 拦截（`/api/auth/session` 与登录接口豁免） | 跳 `/login?redirect=` + Toast | 登录后回跳 |
| 维护降级 | 后端 `/healthz` 503 或全局请求失败率 | **SPA 不做全局维护页**；停机页由 Nginx 静态页承担；后台 A11 展示 `GET /api/admin/system/health` 的快照（`/healthz` 只给本机探针，浏览器读不到） | — |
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
/me/profile                  P07
/me/achievements             P33   （登录后只读；一次 GET /api/achievements）
/me/oj                       P08
/userscript                  P09
/me/submissions              P10
/me/exports                  P11
/me/favorites                P12
/rank                        P13
/classes/:id                 P14
/support                     P34   （登录后只读；无后端 API，示例数据）
/teams                       P15
/teams/applications          —    （扩展：我的入队申请；不计入 43 页）
/teams/:id                   P16
/tasks                       P17
/tasks/new                   P19   (requiresRole: staff)
/tasks/:id                   P18
/tasks/:id/edit              P19   (requiresRole: staff)
/contests                    P20   （单页三 Tab：我参加过的 / 全部比赛 / 赛历）
/contest-calendar            →     （永久 redirect 到 /contests?tab=calendar；赛历已并入 P20，不计入 43 页）
/contests/:id                P21
/culture                     P23
/culture/new                 P25
/culture/review              P26   (requiresRole: staff)
/culture/honors              P27
/culture/:id                 P24
/culture/:id/edit            P25
/bulletins                   P28
/broadcasts/new              →     （永久 redirect 到 /bulletins/new：群发新建已下线，目标路由仍走 staff 守卫）
/messages                    →     （永久 redirect 到 /：私信已下线）
/messages/notifications      →     （永久 redirect 到 /bulletins：通知中心已下线）
/messages/:conversationId    →     （永久 redirect 到 /：私信已下线）
/coach/overview              P30   (requiresRole: staff)
/dashboard                   A01  ┐
/dashboard/users             A02  │
/dashboard/teachers          A03  │
/dashboard/roster            A04  ├ requiresRole: admin
/dashboard/classes           A06  │
/dashboard/teams             A07  │
/dashboard/culture           A08  │
/dashboard/tasks             A09  │
/dashboard/bulletins         A10  │
/dashboard/system            A11  ┘
/dashboard/sync-jobs         —    （扩展：同步作业；不计入 43 页）
/dashboard/foundation        A12   （仅管理员；只读台账，无后端 API）
/403                         P31
/:pathMatch(.*)*             P32
```

**守卫规则（`src/app/router`）**

1. `meta.public = true` 仅 `/login`、`/register`；`/plugin/authorize` **不公开**（未登录 → 跳登录并带 `?redirect=`）。
2. 全局 `beforeEach`：非 public 先 `await userStore.ensureInitialized()`（并发去重、失败不缓存）；未登录 → `/login?redirect=<fullPath>`；回跳只接受站内相对路径（防开放重定向）。
3. 角色守卫统一 `meta.requiresRole: 'staff' | 'admin'`（不写两份 guard）：`staff`(A/D/T) → `/coach/overview`、`/culture/review`、`/tasks/new`、`/tasks/:id/edit`、`/bulletins/new`、`/bulletins/:id/edit`；`admin`(D) → `/dashboard/*`；不满足 → **`/403`**（显式渲染 P31，不静默回首页）。
4. 不越权渲染：角色只控制显示/入口；数据权限以服务端 403/404 为准（08 §0.1 末句）。
5. 401 统一拦截在 `shared/api/client.ts`：清 store → 跳登录。
6. 已登录访问 `/login`、`/register` → 重定向 `/`。
7. 路由全部懒加载：`() => import('@/pages/<x>/index.vue')`。
8. 侧栏菜单与路由同源：`src/app/nav.ts` 单一定义（label/route/role/badge；6 组可折叠），禁止页面内写死导航。

---

## 3. feature 目录职责（设计 13 域 + 后加的 `foundation`；当前实现 17 个目录见 §3.1）

统一结构（当前实现）`src/features/<domain>/{api.ts,use<X>.ts,components/,index.ts}`。**当前服务端状态由 feature composable（`use<X>.ts`）+ `ref/computed` + 显式轮询承载；@tanstack/vue-query 已于 2026-12-09 移除（代码从未使用）**。以下 13 域是设计目标口径，当前实现目录见 §3.1。**禁止**：features 之间互相 import；feature 内写页面编排；页面直接 import 生成类型；页面直接 fetch/axios。

| feature（设计） | 域 | api.ts（只做传输转换） | composable（当前实现：`use<X>.ts`；ref + 显式轮询；无则写 api/组件） | components/ |
| --- | --- | --- | --- | --- |
| `auth` | IAM | 登录/登出/会话、认领注册、教师注册、改密 | `useAuthStore`（`shared/stores/auth`：会话与登录态）；提交用 `claimRegister`/`teacherRegister`/`changePassword` | 登录表单、注册双 Tab、改密卡 |
| `users` | IAM | 用户列表/详情/更新/重置密码/状态与角色、他人团队归属卡 | `fetchUser`/`updateUser`（页面直接调用 api）、`useUserTeam`（团队归属卡） | 用户卡、资料卡、团队归属卡、重置密码弹窗、角色/状态选择器 |
| `org` | ORG | 班级 CRUD/合并/成员、名单导入（上传即生效）、导入记录、模板下载 | `useAdminClasses`（班级）、`useRosterImports`（导入日志） | 班级选择器、导入记录表、上传组件 |
| `team` | TEAM | 团队 CRUD、成员、申请审批、转让 | `useTeamList`、`useTeamDetail`、`useTeamApplications`、`useTeamBadge`、`useAdminTeams` | 团队卡、申请弹窗、成员表 |
| `oj` | OJI | OJ 绑定/换绑/解绑、sync-state、插件授权码、同步进度 | `useOjAccounts`、`useSyncState`（显式轮询 + 页面隐藏暂停）、`usePluginAuthorizations`、`useSyncJobs` | OJ 绑定行、插件授权卡、进度条 |
| `stats` | OJD | 个人统计/热力图/平台、提交流、班级统计、**称号与成就墙** | `useUserStats`、`useSubmissions`、`useAchievements` | 战报条、热力图卡、平台明细、趋势图、成就卡 / 成就墙 |
| `rank` | OJD | 排行榜（游标）、班级/团队榜 | `useRankings` | 排行榜表、范围切换 |
| `contest` | OJI+OJD | 比赛列表/详情矩阵、赛历 | `useContests`、`useContestCalendar` | 比赛卡、矩阵表、赛历项 |
| `task` | TASK | 任务 CRUD/统计/checks/progress/目标汇总/红点、**题目解析** | `useTasks`、`useTaskDetail`、`useTaskTargets`；题目解析与红点计数走 api（`resolveProblems`、`getTaskBadgeCounts`） | 任务卡、任务项编辑器、对象选择器、粘贴解析 |
| `culture` | CUL | 文章 CRUD/审核/点赞收藏、荣誉、图片上传 | `useCultureArticles`、`useCultureArticle`、`useCultureEditor`、`useHonors` | 文章卡、审核队列、Markdown 编辑/渲染、图片上传、标签 |
| `content` | CNT | 公告 CRUD（私信/群发接口已弃用，前端不调用） | `useBulletins` | 公告卡 |
| `export` | EXP | 导出创建（Idempotency-Key）、状态轮询、列表、下载 | `useExportJobs`（`features/exports`） | 导出弹窗、状态徽章、下载按钮 |
| `admin` | ADM | operation-logs、system-configs、系统健康快照（`GET /api/admin/system/health`） | `useOperationLogs`、`useSystemConfigs`（`features/admin-ops`） | 日志表、配置表单、后台卡 |
| `foundation` | —（无后端域） | 赞助与经费公示（档位 / 鸣谢墙 / 支出台账）与后台只读台账；本期示例种子，**无 API** | `useFoundationLedger`（`features/foundation`） | 档位卡、鸣谢墙、台账表、示例数据横幅 |

> 上表 13 域是设计口径（末行 `foundation` 为后加的、无后端域的目录）；composable 名称按当前实现（`src/features/<domain>/`）填写，目录差异见 §3.1。当前实现没有 vue-query，服务端状态用 `ref/computed` + 显式轮询。

### 3.1 当前实现目录（代码事实：17 个，以 `src/features` 为准）

| 当前目录 | 对应设计域 | 说明 |
| --- | --- | --- |
| `auth` | auth | 会话 / 登录 / 注册 / 改密 |
| `users` | users（含 org 个人侧） | 资料 / 用户列表；org 的班级个人侧能力落此 |
| `admin-users` | admin（用户） | 后台用户 / 教师管理 |
| `admin-roster` | org（管理员侧） | 名单导入（上传即生效）/ 导入记录（失败原因仅后台可见） |
| `admin-classes` | org（管理员侧） | 班级 CRUD / 合并 / 成员 |
| `admin-ops` | admin（运维） | operation-logs / system-configs |
| `team` | team | 团队 / 申请审批 / 转让 |
| `oj` | oj | OJ 绑定 / 同步进度 / 插件授权 |
| `stats` | stats | 统计 / 热力图 / 提交 / 称号与成就墙 |
| `rank` | rank | 排行榜（游标） |
| `contest` | contest | 比赛 / 矩阵 / 赛历 |
| `task` | task | 任务 / 判定 / 统计 / 题目解析 |
| `culture` | culture | 文章 / 审核 / 删除确认 / 荣誉 / 图片 |
| `content` | content | 公告 |
| `home` | —（页面聚合） | 首页四张卡与新手引导；经各域 `index.ts` 公开出口取数 |
| `exports` | export（设计名 `export`） | 导出创建 / 轮询 / 下载；目录名为复数 |
| `foundation` | —（后加，无设计域） | 赞助与经费公示 / 后台只读台账；示例种子，无 API |

> 当前 **17 个目录** 与设计 **13 域** 的差异：`admin` 拆成 4 个目录，`home` 是首页卡片编排目录（无独立设计域），`org` 无独立目录，`export` 落为 `exports`，`foundation` 是后加目录（赞助与经费，无后端域、无 API）。新增代码按 13 域边界收口，不扩大拆分；目录 / 路由冲突以代码（`src/features`、router）为准。

**shared（跨 feature，不属于任何域）**

| 目录 | 内容 |
| --- | --- |
| `shared/ui` | 五态（Empty/Loading/Error/NoPermission/LongText）、AppButton、AppModal、表格、分页、Toast、主题切换 |
| `shared/utils` | date / verdict / platform / role / pagination / format / validate / markdown / link / imageCompress |
| `shared/stores` | auth（用户/角色）、theme |
| `shared/api` | `client.ts`（openapi-fetch：credentials/CSRF/problem/request-id/401）、`types.ts`（openapi-typescript 生成） |
| `shared/testing` | MSW handlers 基座 |

---

## 4. 权限矩阵 → 前端映射（对齐 08 §0.1）

标记：**显** = 入口显示；**隐** = 入口隐藏（不显式 403）；**禁** = 页面内控件禁用 + 后端 403。

| 08 §0.1 动作 | S | A | D | T | 前端落点 |
| --- | --- | --- | --- | --- | --- |
| users.read | 显 | 显 | 显 | 显 | P06；无 email 字段；字段边界见 08 §0.1 |
| users.update_self | 显 | 显 | 显 | 显 | P07 资料编辑区 |
| users.update_other / delete / role_status | 隐 | 隐 | 显 | 隐 | A02；A03 教师禁用/启用 |
| classes.read | 显 | 显 | 显 | 显 | P14；A06 |
| classes.write / roster.write | 隐 | 隐 | 显 | 隐 | A06 / A04 |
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
| conversation.read_write | 隐 | 隐 | 隐 | 隐 | 私信整块下线（08 §2.14-2）：无入口、无页面；后端 5 个 operation 标 `deprecated` 过渡保留 |
| broadcast.send | 隐 | 隐 | 隐 | 隐 | 前端无入口、无页面（消息中心已下线）；后端 `/api/broadcasts*` 标 `deprecated` 过渡保留（08 §2.14） |
| statistics.read | 显 | 显 | 显 | 显 | P04/P05/P06/P13/P14 |
| export.create_self | 显 | 显 | 显 | **隐** | P11/P07（T 不显示） |
| export.create_class_team_task | 隐 | 显（自班） | 显 | 显 | 导出弹窗（P18、A06） |
| export.download | 发起人 | 发起人 | 发起人 | 发起人 | P11 仅本人 job |
| admin.roster/classes/users/teams/logs/config | 隐 | 隐 | 显 | 隐 | A02/A04/A06/A07/A11 |
| admin.system_health | 隐 | 隐 | 显 | 隐 | A11 服务状态卡（`GET /api/admin/system/health`；恒 200，降级写在 body） |

**导航可见性**：侧栏「后台管理」仅 ADMIN（含「枫零基金」只读台账）；「内容管理」仅 staff；「我的 → OJ 绑定」「我的 → 插件安装说明」仅非教师（「我的导出」对教师保留）；「任务」全员（教师可建个人任务）；「社区与内容 → 赞助与经费」登录即可（只读公示）。

---

## 5. 与 08 §4 的 API 资源对齐

> 规则：每页只经 feature api 调用；**分页**一律游标（`cursor`+`limit`，composable 内手写 `nextCursorOf` + 加载更多；vue-query 已移除）；**轮询**仅导出/同步进度，用显式 `setTimeout` 且页面隐藏暂停（未读轮询已随私信与消息中心下线移除）。

| 08 §4 资源 | 页面 | 分页 | 轮询 | 备注 |
| --- | --- | --- | --- | --- |
| `/api/auth/session` | P01、全局守卫 | 否 | 否 | GET 恢复会话 |
| `/api/auth/claim-registrations`、`/api/auth/teacher-registrations` | P02 | 否 | 否 | 201 后引导登录 |
| `/api/plugin-authorizations*`（私有） | P03、P08 | 否 | 否 | Session+CSRF |
| `/api/plugin/*`（公开） | **无页面** | — | — | 仅油猴脚本调用 |
| `/api/users*`、`/password-resets` | P06、P07、A02、A03 | 是 | 否 | 改 student_id → 422 |
| `/api/classes*`、`/class-merges`、`/roster-imports`（列表/导入）、`/roster-templates` | P14、P19、P30、A01、A04、A06 | 是 | 否 | 模板下载走 Blob；导入一次完成，无预览/提交页 |
| `/api/teams*`、`/team-applications`、`/team-ownership-transfers` | P15、P16、P17(对象)、A07 | 是 | 否 | 审批并发 409 |
| `/api/oj-accounts*`、`/sync-jobs*` | P04、P05、P08 | 否 | **是** | 隐藏暂停；失败带 error_code |
| `/api/users/{id}/statistics*` | P04、P05、P06、P30 | 否 | 否 | 周期参数化 |
| `/api/achievements` | **P33（成就墙）** | 否 | 否 | 一次拉全量；只渲染后端结果，筛选 / 排序在前端本地完成，前端不算成就 |
| `/api/rankings` | P13、P30 | **是** | 否 | 60s 快照 |
| `/api/classes/{id}/statistics`、`/teams/{id}/statistics` | P06、P14、P16、P30 | 否 | 否 | 力扣日 AC 说明 |
| `/api/submissions` | **P10**、P04（首页最近 5 条） | **是** | 否 | 无限滚动 |
| `/api/contests`、`/api/contests/{id}/matrix` | P04、P20、P21 | 否 | 否 | 6h 缓存 |
| `/api/contest-calendar` | **P20（赛历 Tab）** | 是 | 否 | phase/from/to/platform |
| `POST /api/problems/resolve` | **P19**（任务项粘贴解析） | 否 | 否 | 纯函数解析，无写库 |
| `/api/tasks*`、`/api/task-targets/*`、`/api/task-badge-counts` | P17、P18、P19、A09 | 是 | 否 | ARCHIVED 只读快照 |
| `/api/culture/*` | P12、P23、P24、P25、P26、A01、A08 | 是 | 否 | 图片 ≤2MB |
| `/api/bulletins*` | P04（首页最新 3 条）、P28、A02、A10 | 是 | 否 | 公告；`/api/conversations*`（私信）与 `/api/broadcasts*`（群发）已弃用且前端不调用 |
| `/api/export-jobs*` | P11、P18、A06 | 是 | **是** | job 轮询 + Retry-After；Idempotency-Key 必填 |
| `/api/operation-logs`、`/api/system-configs/{key}` | A11 | 是（日志） | 否 | 配置保存确认 |
| `/api/admin/system/health` | A11（服务状态卡） | 否 | 否 | 仅 ADMIN；恒 200，降级写在 body（08 §2.17-3） |
| `/healthz` | **无页面**（本机探针/部署脚本） | — | — | 不进私有契约；生产 Nginx 对非本机 404，浏览器不调用 |

**无前端调用方的资源**：全部 `/api/plugin/*`（公开，仅脚本）、`/api/conversations*`（私信，已弃用）、`/api/broadcasts*`（群发，已弃用）、`GET /api/content/unread-counts`（未弃用，但未读徽标整套下线后没有调用方）。**无资源对应的页面**：P09、P31、P32、P34（`/support`）与 A12（`/dashboard/foundation`）——后两者本期只有前端示例数据，无接口可调。

---

## 6. 已定口径

| 项 | 已定口径 |
| --- | --- |
| 首页路由 | `/` 即首页（P04，四张卡：仪表盘 / 公告 / 我的提交 / 近期比赛；统计与热力图在 P05）；不设 `/home`、不做重定向。 |
| 旧 `/statistics` 概览页 | **删除**，信息并入 `/rank`（P13）。 |
| 排行榜范围 | 下拉选择全站 / 我的班级 / 我的团队；`scope_id` 取自本人资料与团队，不手填 UUID。 |
| 班级详情 | 独立页 `/classes/:id`（P14），可深链。 |
| 私信 | 已下线（08 §2.14-2）：会话列表/详情页、侧栏入口、未读徽标与「发私信」按钮全部移除，旧链接永久 redirect 到主页；后端接口 `deprecated` 过渡保留，下一版本删除。 |
| 教师任务入口 | **显示**（教师可建个人任务，08 §0.1 `task.create_personal`=✅）。 |
| 403/404 | 新增 `/403`（P31）与 404 兜底（P32）；守卫**跳转** `/403` 而非静默回首页。 |
| 用户主页路径 | `/users/:id`（与 `/api/users/{id}` 同形）。 |
| 成就展示 | **独立路由** `/me/achievements`（P33，登录后只读）：只渲染 `GET /api/achievements` 的结果，分类 / 解锁状态 / 稀有度三类筛选与三种排序都在前端本地完成；资料页 `/me/profile`（P07）不再含成就卡。 |
| 赞助与经费 | `/support`（P34，登录后只读公示：档位 / 鸣谢墙 / 支出台账 / 赞助流程）与后台 `/dashboard/foundation`（A12，仅管理员、只读台账）共用 `features/foundation`；本期为示例数据（`IS_DEMO=true`，虚构化名），**无后端 API**，接契约后只替换 feature api 层。 |
| 提交流 | `/me/submissions`（P10），游标分页。 |
| 题目解析 | 新增私有资源 `POST /api/problems/resolve`（OJD；入参 urls[]/text，出参 平台+题目 key+题名+规范化 URL；**纯函数无写库**），P19 粘贴解析依赖它（08 §4 已列）。 |
| 维护页 | SPA **不做**全局维护页；停机维护由 Nginx 静态页承担；后台 A11 展示 `GET /api/admin/system/health`（ADMIN 鉴权），`/healthz` 只给本机探针。 |
| 赛历 | 并入 `/contests` 的「赛历」Tab（P20）；`/contest-calendar` 保留永久 redirect 到 `/contests?tab=calendar`，不再单列页面。 |
| 插件授权页 | `/plugin/authorize`（P03，SPA 内部路由）；旧 `/plugin/sync/authorize` 作废。 |
| userscript 说明页 | 保留 `/userscript`（P09），内容源 `pages/userscript-help`（版本/协议要求来自运行时常量）。 |
| 用户公开字段 | 公开：id/username/name/avatar_url/role/班级名/团队名/统计数字；非公开：student_id（仅本人，ADMIN/staff 按需）、OJ 账号名（仅本人与 ADMIN）；**不存在 email 字段**；密码与令牌永不返回（08 §0.1）。 |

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
| Contest.vue / Contest/Details.vue | `/contest*` | P20/P21（复数化；赛历并入 P20 三 Tab） |
| Bulletin.vue | `/bulletin` | P28（公告；私信 P29 已下线） |
| plugin/SyncAuthorize.vue | `/plugin/sync/authorize` | P03（`/plugin/authorize`） |
| NotFound.vue | `/:pathMatch(.*)*` | P32 |
| Dashboard/*.vue（12） | `/dashboard/*` | A01~A11（A05 名单预览并入 A04；Layout 归 `app/layout`） |
| （无） | — | P08、P09、P31、P33、P34、A12（6 个新增页）+ §1.5 四个全局态 |

**结论**：旧 42 个 view 100% 有归属，无未归属页面。

---

## 8. 旧资产复用落点

### 8.1 components（38 个文件 = 31 SFC + 7 ts/test）

| 旧文件 | 去向 |
| --- | --- |
| `ui/AppButton.vue`、`ui/AppModal.vue` | `shared/ui`（v11 基线） |
| `states/{EmptyState,ErrorState,LoadingState,NoPermission}.vue` | `shared/ui/states`（补 LongText） |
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
| `__tests__/*`（3 个） | 随组件迁移或删除，测试按附录 I §3 独立化重写 |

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
| `pluginSync.ts` \*（627 行，最大） | `features/oj/utils`；与脚本协议耦合，重写时处理 |
| `problemPaste.ts` \* | `features/task/utils`（依赖 `POST /api/problems/resolve`） |
| `bulletinEditor.ts`、`type.ts` | **删除**（00 §6-7；旧 stdResponse 类型由生成类型替代） |

### 8.3 CSS / 静态资源

| 旧文件 | 去向 |
| --- | --- |
| `assets/css/theme.css`（三主题 token） | `shared/ui/styles/theme.css`（v11 基线，不动色值） |
| `assets/css/design-system.css` | `shared/ui/styles/design-system.css` |
| `assets/css/{table,navagation,fontsize}.css` | `shared/ui/styles/`（fontsize 仅老页兜底，新页不引） |
| `public/userscript/*.js`（2 个，101KB bundle） | **保持不动**（已确认源码缺失）；以 bundle 为 oracle 在 `packages/userscript/` 重写 |
| `deploy/nginx/locations.inc` | 已重写为新 `/api/` 直通 |
