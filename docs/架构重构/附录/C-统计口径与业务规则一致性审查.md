# 附录 C · 统计口径与业务规则一致性审查

> ⚠️ **历史文档（2026-12-06 旧口径审查）**：口径定义已由 08-业务规则与流程规格 重新定稿（力扣口径/题目 key 等有变更）；本文只作旧实现证据与迁移对照。

> 审查基线：后端 `juxfe-algo-backend` @ `46e3289`，前端 `juxfe-algo-frontend` @ `ff574ef`（2026-12-06）。
> 审查方式：只读静态代码审查（逐文件读关键实现 + 全局 grep 交叉比对），未改源码、未跑集成测试、未连库。所有行号以当前工作区为准。
> 读者：重构负责人 / 后端与前端实现者。结论先行，证据全部带 `文件:行号`。

---

## 0. 结论速览

**P0 = 0**：统计域未发现会造成数据损坏、越权或全站数字整体错误的 P0。
**P1 = 7**：同一指标多套口径且已可见地自相矛盾（热力图 AC vs 本周 AC）、力扣例外在任务/成就/班级曲线三处泄漏、团队统计两套成员集合、全站成就分母未过滤非榜单用户、前端"全期"成就只扫最近 1000 条且 AC 率分子分母混源。
**P2 = 14 / P3 = 5**：多为可维护性、缓存诊断、分页边界、契约多义与性能隐患。

### 0.1 最该先修的 7 条（P1）

| # | 问题 | 一句话影响 | 关键证据 |
| --- | --- | --- | --- |
| P1-1 | **热力图 AC 模式统计的是"AC 提交次数"，全站其余 AC 指标统计"去重题数"** | 同一用户同一周：热力图 AC 合计 ≠ 本周 AC，页面两张图/两个卡片对不上 | `app/core_data/internal/data/dal/statistic.go:96-105`（COUNT(*)）对 `statistic.go:282-289`（COUNT DISTINCT）；前端 `src/views/Profile.vue:1654-1664,1694-1700` |
| P1-2 | **力扣刷题量 count 任务只统计采样流水** | 力扣学员 count 任务可判完成数远小于生涯/本周 AC；产品规则却把力扣用户导向 count/manual | `app/core_data/internal/service/task_rules.go:179-191`；`task_judge.go:6-9`；`app/core_data/internal/data/dal/task.go:495-504`；`app/core_data/internal/biz/service/spider.go:586-601` |
| P1-3 | **团队统计两套成员集合** | 团队详情/我的团队 与 团队榜/班级团队 的人数、人均 AC、合计 AC 不一致（含测试号/离校号时更明显） | `app/user/internal/service/team.go:1261-1292` + `app/user/internal/data/dal/team.go:299-313` 对 `app/user/org_bridge.go:205-215` + `app/core_data/internal/service/ranking.go:535-580` |
| P1-4 | **全站成就百分位/中位数/解锁率未做用户资格过滤** | 测试号、disabled/离校号、历史有数据的教师会进入分母与排行榜，成就是否解锁被拉偏 | `app/core_data/internal/service/statistic_ops.go:1041-1066,1079-1122`；对照 `ranking.go:372-379` |
| P1-5 | **前端成就二次计算只扫最近 ≤1000 条提交且 AC 率分子分母混源** | 所有"全期"成就（单日/连续/深夜/WA→AC 等）对活跃用户失真；服务器类成就 AC 率恒偏低 | `src/views/Profile.vue:1538-1570`；`src/utils/v11Features.ts:460-462`；`src/views/Profile.vue:1204-1220` |
| P1-6 | **力扣时间窗 AC（今日/本周/本周榜）系统性低估，且指标层无声明** | 力扣重度用户的本周榜/本周战报偏低；用户会认为数据错 | `dal/statistic.go:282-289,315-392,451-461`；`ranking_stats.go:168-205`；`biz/service/spider.go:586-601` |
| P1-7 | **班级 365 天"每日 AC"序列把力扣采样 AC 计入** | 与设计稿"力扣无逐日 AC，不计入每日 AC"及前端注释直接冲突 | `app/core_data/internal/service/ranking_stats.go:261-272` 对 `docs/教学组织与任务系统/01-设计规格.md:761`、`src/views/Rank.vue:1108` |

### 0.2 已核实的一致性（正向结论，别推翻）

| 项 | 结论 | 证据 |
| --- | --- | --- |
| 生涯 AC 公式 | 至少 6 处独立实现，**当前公式完全一致**：非力扣 `user_solved_problems` 行数 + `GREATEST(力扣 total_ac, 力扣 solved 行数)` | `biz/service/team_stats.go:94-112`；`service/ranking_stats.go:193-197,249-252`；`dal/statistic.go:372-378`；`dal/statistic.go:748-781`；`statistic_ops.go:1079-1089` |
| 本周 AC 公式 | 4 处实现（period / 用户榜 / class·team 轻量榜 / 任务 count）**均为** `COUNT(DISTINCT (platform,problem_key)) WHERE verdict='AC' AND time∈[周一00:00, now)` | `dal/statistic.go:283`；`ranking_stats.go:171-175,245-246`；`biz/service/team_stats.go:124-130`；`dal/task.go:500-504` |
| 周起点 | 3 份独立实现逻辑一致：周一 00:00、周日视为第 7 天、Asia/Shanghai | `dal/statistic.go:815-824`；`service/ranking.go:156-165`；`biz/service/team_stats.go:43-52` |
| 时区 | 按天聚合全部显式 `AT TIME ZONE 'Asia/Shanghai'` 或 Go 侧换算为 timestamptz 参数，未依赖 PG 会话时区 | `dal/statistic.go:27-51,92-98`；`ranking_stats.go:267-270`；`statistic_ops.go:1046-1058` |
| 区间语义 | 绝大多数时间窗是 `[start, end)`；热力图按自然日 `[start, end+1day)` | `dal/statistic.go:59-78,98`；`dal/task.go:500-503`；`dal/export.go:48-69` |
| 力扣零假行 | daily.ac_submits/ac_count 恒写 0；submit_logs 只写真实抓到的近 30/15 条；生涯用 GREATEST 防 300+20=320 | `biz/service/spider.go:541-601`；`dal/statistic.go:315-392` |
| 缓存 key 维度 | 抽查全部统计缓存 key：period 含 userId、heatmap 含 userId/start/end/isAc、ranking 含 mode/sort/scope、class-detail 含 classId、task 含 taskId+userId/target，**未发现串号** | `biz/service/statistic.go:79,108,153`；`ranking.go:256-275`；`task_rules.go:368-383`；`task_target_summary.go:263-289` |
| 无数据 0 vs null | ranking 空集返回 []；class-detail 365 天零填充；task stats 未完成名单 []；period 全 0 | `ranking.go:343-346,769-784`；`ranking_class.go:392-400`；`task_stats.go:218-256` |

> 但"公式一致"≠"单源"：6 处独立 SQL 意味着任何一次口径变更都会漏改。见 §4 单源化方案。

---

## 1. 审查范围与方法

| 项 | 内容 |
| --- | --- |
| 覆盖 | 后端统计/排行/班级/团队/任务/导出/比赛/力扣/成就/缓存 14 个文件组的全部关键实现；前端 Home / Profile / Rank / Dashboard·Statistics / Teams 的数据源与二次计算片段 |
| 方法 | 先 grep 指标公式与缓存 key 全站定位 → 逐文件读实现 → 对同一指标做矩阵比对 → 检查设计稿/AGENTS 声明的口径是否被实现 |
| 未覆盖 | 未读全部 `*_test.go` 与 `*.pb.go`；未跑 `go test`（纪律只读，且集成测试需共享 PG 容器）；未连库实测数字 |
| 不确定项 | 见 §5「待核实」 |

---

## 2. 指标目录矩阵（Metric Catalog，现状版）

> 列说明：**接口** 指 `juxfe-algo-backend/openapi.yaml` 行号（对外契约）；**实现** 指 Go/SQL 位置；**平台范围** 标出力扣例外；**缓存** 列出 key 与 TTL，失效见备注。
> 所有缓存统一由 `app/common/data/dal.go:62-107` 的 `GetCacheDalWithTTL` 读写（TTL≤0 收敛为 1 分钟，禁止吞错缓存假 0）。

### 2.1 用户 AC / 提交 / 热力图 / 明细

| # | 指标 | 接口 | 实现（file:line） | 数据表 / 公式 | 平台范围（力扣例外） | 窗口 / 时区 | 去重键 | 缓存 / 失效 | 前端消费 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A1 | 生涯 AC（用户） | `GET /v1/core/statistic/period`（openapi:440） | `dal/statistic.go:268-313`（窗口）+ `:315-392`（力扣生涯）+ `biz/service/statistic.go:104-150` | submit_logs 非力扣 COUNT(DISTINCT user+platform+problem_key) + ups.total_ac 与力扣 solved 行数取 GREATEST | 非力扣=真实流水去重；力扣=官方 total_ac 与已抓明细的 GREATEST | 全史（无窗口） | user_id+platform+problem_key | `statistic:period:<uid>` TTL 60s（biz:18,108）；抓取完成精准删（`biz/service/spider.go:980-996`）、删号清（`purge.go:60-92`） | Home.vue:555；Profile.vue:1945；Rank 周期徽章（statistics.ts:44-60） |
| A2 | 本周 AC | 同上 `data.ac.thisWeek` | `dal/statistic.go:283`（COUNT DISTINCT）+ `:451-461`（叠加力扣） | submit_logs verdict=AC 且 time∈[本周一00:00,now) 去重 + 力扣生涯 | 力扣只统计真实采样 AC 行（无全历史），见 P1-6 | 周一 00:00(Asia/Shanghai)→now | 单用户时等价 platform+problem_key | 同上；Rank week 排序（ranking.go:715-732） | Home.vue:295-299（"本周"战报）；Profile.vue:1836 |
| A3 | 今日 AC | 同上 `data.ac.today` | `dal/statistic.go:282` | 同上，窗口 [今天00:00, now) | 同上 | 上海自然日 | 同上 | 同上 | Profile.vue:1830；Home 战报"今日" |
| A4 | 提交次数（今日/本周/…/生涯） | 同上 `data.submit` | `dal/statistic.go:274-281` + 力扣日汇总 `:349-358` + 生涯 `:361-378` | 非力扣 COUNT(*) + 力扣 daily.submits 求和 + total_submits | 力扣提交数走日汇总（零假行），不数 submit_logs | 7 窗（today/thisWeek/lastWeek/thisMonth/lastMonth/thisYear/lastYear） | 无（按提交行计数） | 同上 | Home 战报；Dashboard/Statistics.vue:400-410（全站 -1） |
| A5 | 每日提交热力图 | `GET /v1/core/statistic/heatmap`（openapi:409） | `dal/statistic.go:85-114` + `HeatmapDailyStatsSQL:118-139` + `biz/service/statistic.go:67-102` | isAc=false：submit_logs 排除力扣后 COUNT(*) + 力扣日汇总 submits 合并 | 力扣日提交来自汇总表；力扣流水不参与 | [start, end+1day) 上海自然日；≤400 天（:34-35,74-77） | 无（按提交行） | `statistic:heatmap:<uid>:<start>:<end>:<isAc>` TTL 60s（biz:79）；管理端清前缀（statistic_ops.go:766-786）、删号清（purge.go:79-92）；抓取后仅靠 TTL | Home.vue:674（isAc=false）；Profile.vue:1654-1664；Dashboard/Statistics.vue:449 |
| A6 | 每日 AC 热力图 | 同上 `isAc=true` | `dal/statistic.go:96-105` | **submit_logs COUNT(*) + verdict='AC'**（=AC 提交次数，非题数）；力扣无日 AC 可补 | 含力扣真实采样 AC 行；不含力扣日 AC（恒 0） | 同上 | 无（按 AC 提交行） | 同 A5（key 含 isAc） | Profile 趋势图 AC 系列（`Profile.vue:1694-1700,1728-1745`）；Dashboard AC 曲线（Statistics.vue:449-461）→ **与 A2 口径冲突，见 P1-1** |
| A7 | 平台周期统计（6 平台） | `GET /v1/core/statistic/platform-period`（openapi:1204） | `biz/service/statistic.go:152-167`；`dal/statistic.go:483-613` | 每平台 submit_logs FILTER 窗口 + 力扣日汇总/生涯替换 | 力扣：提交窗走日汇总、生涯提交/AC 走 ups；ac 窗口保留真实采样 | 同 A4 7 窗 | 单用户时 per-platform COUNT DISTINCT(platform,problem_key) 等价 | `statistic:platform-period:<uid>` TTL 60s（biz:153） | Home.vue:570 平台行；ChangeProfile.vue:919；Profile.vue:1936 |
| A8 | 平台明细（审计级汇总+列表） | `GET /v1/core/statistic/platform-detail`（openapi:1308） | `statistic_ops.go:446-557`；汇总 SQL :473-483；题目列表 `platformSolvedListSQL:226-235` | 汇总：raw_submits / accepted_submits / distinct_submitted / distinct_ac / filtered_duplicate / filtered_invalid；力扣 3 个生涯值用 ups 覆盖（:591-606） | 力扣：生涯总数覆盖，列表只列真实已抓题目 | 全史（无窗口） | 题：platform+problem_key；提交：行 | 无缓存（每次直接查） | Profile 平台明细抽屉（旧功能） |
| A9 | 最近提交列表（前端画像/成就输入） | `GET /v1/core/submit-log/get-by-id`（openapi:459） | `dal/spider.go:24-52` | submit_logs ORDER BY time DESC，游标 time < ?，limit 收敛 | 含力扣真实采样行 | 无窗口 | (user_id, submit_id) 唯一行 | 3 批后直接查 DB（:24-30 注释），无缓存 | Home.vue:590；Profile.vue:1538-1570（最多 1000 条） |
| A10 | 首页战报条（今日/本周/本月/本年/生涯切换） | period + platform-period | `src/views/Home.vue:282-300,555,570` | 直接消费 A1-A7 的值 | 继承 | 继承 | 继承 | 继承 | Home |
| A11 | 训练状态徽章 | ranking row.period | `src/utils/statistics.ts:44-60`；`src/utils/trainingStatus.ts` | 前端用后端 period + lastSubmitTime 计算"活跃/沉睡" | 继承 period | 继承 | — | — | Rank 用户行、Dashboard |
| A12 | 成就·总量类（Hello AC/百题斩/千题修罗/OJ 流浪汉/跨服作战） | 前端计算（读 A1/A7） | `src/utils/v11Features.ts:487-545` | period.ac.total、platformPeriod 的 ac.total | 继承 A1（含力扣 GOOD） | 生涯 | — | — | Profile 成就卡 |
| A13 | 成就·时序类（WA 到天亮/罚坐/红温/单日屠榜/连续天数/深夜/跨年/退役失败…） | 前端计算（读 A9） | `src/utils/v11Features.ts:548-940` | **仅最近 ≤1000 条提交**（Profile.vue:1540） | 未排除力扣采样行（problemKey 只用 platform:problem/submitId，v11Features.ts:94-98） | 名义"全期"，实际采样窗口 | platform:problem_key（前端拼接） | — | Profile → **P1-5** |
| A14 | 成就·全站百分位类（夜间限定皮肤/卷王/孤品/今日欧皇/全站第一红/今日卷王） | `GET /v1/core/achievement/global-snapshot`（openapi:1368） | `statistic_ops.go:1041-1066`（全站指标 SQL）、`:1162-1289`（百分位）、`:237-249`（独享 AC 分钟） | submit_logs 全站（时序指标排除力扣）+ 力扣官方生涯 total_submits/ac_submits 合并（:1079-1089） | 时序成就显式 platform <> 'LeetCode'（:1044-1060）；力扣只并入生涯提交/AC 提交 | 全史；"今天"用 NOW() AT TIME ZONE 'Asia/Shanghai'（:1047-1048） | 按用户汇总，按分钟算独享 | DB `feature_snapshots(kind=achievement_global,user_id=-1)` 30 分钟（:216,1291-1307）+ singleflight（:251-253） | Profile.vue:1346-1390（存 siteContexts/percentiles） |
| A15 | 成就解锁率（全站） | 同上 rates | `statistic_ops.go:1162-1189` | 统计已保存 feature_snapshots 中 unlocked 数 / 快照数 | — | 快照生成时 | 成就 key | 30 分钟 DB 快照 | Profile 成就卡"全站 x%"（Profile.vue:1334-1341） |
| A16 | 独享 AC 分钟（孤品） | 同上 siteContexts.uniqueAcMinute | `statistic_ops.go:237-249,1235-1241` | DATE_TRUNC('minute', time) 全站恰 1 个用户 AC；排除力扣 | 排除力扣 | 全史 | 分钟+用户 | 30 分钟快照 | Profile one-of-a-kind（v11Features.ts:925） |

### 2.2 排行榜 / 班级 / 团队

| # | 指标 | 接口 | 实现（file:line） | 数据表 / 公式 | 平台范围（力扣例外） | 窗口 / 时区 | 去重键 | 缓存 / 失效 | 前端消费 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| B1 | 用户榜（life/week） | `GET /v1/core/statistic/ranking`（openapi:787） | `service/ranking.go:279-431`；SQL `ranking_stats.go:152-232` | 4 CTE FULL JOIN：submit_agg（非力扣提交+窗口 AC）/lc_daily/lc_stats/solved；acCount=非力扣 solved+GREATEST；row.period 7 窗 | 力扣：生涯=官方 total_ac/提交=日汇总；窗口 AC=真实采样 | 7 窗，[周一00:00, now) | 窗口 platform+problem_key；生涯 user+platform+problem | `statistic:ranking:v3:<mode>:<sort>:<scope>` TTL 60s（:51-52,256-265）；管理端按前缀清（statistic_ops.go:773-786） | Rank.vue、Home.vue:647 排行预览、Dashboard/Statistics 旧页 |
| B2 | 班级榜（life/week，人均排序） | 同上 `mode=class` | `ranking.go:454-519`；成员资格 `:372-379`、`org_bridge.go:205-215` | Go 侧聚合 ΣTotalAC / ΣWeekAC / 人数；Avg=total/members 整数向下取整；life 按人均降序 | 继承 B1 | 继承 B1 | 成员=当前行政班/选班班 | 同 B1（key 含 mode/sort/scope） | Rank.vue 班级榜 |
| B3 | 团队榜（life/week，人均排序） | 同上 `mode=team` | `ranking.go:523-580` | 成员来自 snapshot.Users.TeamID（仅 active 队）；空队保留 0 行 | 继承 B1 | 继承 B1 | 成员=当前团队 | 同 B1 | Rank.vue 团队榜 |
| B4 | 班内/队内用户榜 | `ranking?mode=user&classId/teamId` | `ranking.go:382-431,215-235,645-670` | 全站用户榜过滤；classId/teamId 二选一，互斥 400 | 继承 B1 | 继承 B1 | 继承 B1 | key 含 scope | Rank.vue 指定班级/团队页 |
| B5 | 班级详情汇总条（人数/合计 AC/人均/本周 AC） | `GET /v1/core/statistic/class-detail`（openapi:737） | `ranking_class.go:130-176`；统计 `ranking_stats.go:236-258` | 成员=资格过滤后集合；ΣTotalAC、ΣWeekAC、Avg=floor；本周=loadBasicStats week_ac | 继承 B1 | 本周一→now；补 365 天序列 | user | `statistic:class-detail:v1:<classId>` TTL 60s（ranking.go:267-270） | Rank.vue:1065-1100 |
| B6 | 班级成员表（=班内榜） | 同上 `members` | `ranking_class.go:297-326` | 每成员 totalAc/weekAc/lastSubmit；按 totalAc 降序、userId 升序，rank=1..n | 继承 B1 | now | user | 同 B5 | Rank.vue 成员表 |
| B7 | 班级每日 AC 序列（近 365 天） | 同上 `dailyAc` | `ranking_stats.go:261-272` | COUNT(DISTINCT (user_id,platform,problem_key))，verdict=AC，按 (time AT TIME ZONE 'Asia/Shanghai')::date 分组 | **未排除力扣采样行**（P1-7） | [today-364, tomorrow) 上海自然日 | user+platform+problem_key | 同 B5 | Rank.vue 热力（1108 注释称"力扣不计入"） |
| B8 | 班级每日活跃人数 | 同上 `dailyActive` | `ranking_stats.go:274-289` | submit_logs 任意提交 ∪ user_platform_daily_stats.submits>0，UNION 去重后 COUNT(DISTINCT user) | 力扣日汇总并入（设计允许） | 同上 | (日期, user) | 同 B5 | Rank.vue 活跃曲线 |
| B9 | 班级团队列表（含团队统计） | `GET /v1/core/statistic/class-teams`（openapi:762） | `ranking_class.go:203-295` | 队长当前属于该班的 active 团队；成员统计用 loadBasicStats | 继承 B1 | now | user | `statistic:class-teams:v1:<classId>` TTL 60s（ranking.go:272-275） | Rank.vue 本班团队 |
| B10 | 团队详情 stats（本周 AC/人均/本周活跃/生涯 AC/人数） | `GET /v1/user/team/detail`（openapi:2680）、`/my`（2861） | `app/user/internal/service/team.go:1261-1292`；聚合 `team_rules.go:191-206`；数据 `contracts.CoreBridge.GetUserACStats` → `core_data/internal/biz/service/team_stats.go:76-156` | 成员=team_members 全量行（只经 users JOIN 排除 deleted，不筛 status/is_test/role）；TotalAC/WeekAC 来自 GetUserACStats；ActiveMembers=WeekSubmit>0（非力扣提交行+力扣日汇总） | 力扣：生涯 GREATEST；本周 AC 只算真实采样；WeekSubmit 含日汇总提交 | 本周一→now | 团队行 | **无缓存**（每次 2 条 SQL，team_stats.go:74-75） | Teams/Detail.vue:73-86；Teams.vue:43；Profile.vue:139-143 → **与 B3/B9 成员集合不一致，见 P1-3** |
| B11 | 团队成员行（totalAc/weekAc） | 同 B10 | `team.go:1277-1291` | GetUserACStats 批量按成员 | 继承 B10 | 继承 | user | 无 | Teams/Detail.vue:117+ |
| B12 | 后台班级列表人数 | `GET /v1/user/classes`（openapi:2412） | `app/user/internal/service/class.go:490-527` | COUNT(users) by class_id/elective_class_id，仅 GORM 软删过滤；**不筛 status/is_test/role** | — | — | user | 无 | Dashboard/Classes.vue:65 → 与 B2/B5 人数口径不同（P2-1） |
| B13 | 导出成员集合 | `POST /v1/core/export/job`（openapi:3894） | `app/core_data/internal/service/export_members.go:115-202` | 班级/团队当前成员；排除 is_test，保留非 active | — | 创建时固化 | user | job 内固化 | Rank 导出弹窗 / MyExports |

### 2.3 任务 / 导出 / 比赛 / 力扣 / 抓取审计

| # | 指标 | 接口 | 实现（file:line） | 数据表 / 公式 | 平台范围（力扣例外） | 窗口 / 时区 | 去重键 | 缓存 / 失效 | 前端消费 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| C1 | 任务 problem 判定 | 任务 list/detail（openapi:3411/3475） | `task_judge.go:45-82`；`dal/task.go:436-472` | user_solved_problems 存在 (user,platform,canonical key) 即完成；**布置前 AC 也算** | 力扣禁止作为指定题（task_rules.go:126-136） | 无窗口 | user+platform+problem_key | `task:progress:v1:<taskId>:<userId>` 60s（task_rules.go:368-370；失效 task_judge.go:255-271） | Tasks 页 / 首页 MyTasksCard |
| C2 | 任务 count 判定（刷题量） | 同上 | `task_judge.go:66-73,125-133`；`dal/task.go:481-521` | COUNT(DISTINCT (platform,problem_key)) WHERE verdict='AC' AND time∈[start_at,due_at) ≥ target | **不限定平台**（task_rules.go:179-191）→ 力扣只统计真实采样 AC（P1-2） | [start_at, due_at)（UTC 存储，绝对时刻）；不因过期延长 | platform+problem_key | 同 C1 | Tasks 详情/统计 |
| C3 | 任务 manual / 人工确认优先 | `POST /tasks/manual-check`（openapi:3669） | `task_judge.go:49-103` | task_item_checks 存在=完成（source=manual）；撤销回自动 | — | — | item+user | 删 progress/stats/target-summary 缓存（task_judge.go:255-285） | Tasks 详情 |
| C4 | 任务统计（完成率/未完成/每项/按对象） | `GET /v1/core/task/stats`（openapi:3708） | `task_stats.go:88-314` | 复用 judgeUsers 同一批进度；完成率=completed/members；0 分母→0（percentOf:317-324） | 继承 C1-C3 | 任务窗口 | user/item | `task:stats:v1:<taskId>:<targetType>:<targetId>` 60s（task_rules.go:372-383） | Tasks 统计、教师端 |
| C5 | 任务导出 CSV | `GET /v1/core/task/export`（openapi:3749） | `task_stats.go:325-404` | 与 stats 同一 scope+progress；列：学号/姓名/用户名/完成状态/完成项数/总项数/未完成项/每项是否 | 继承 C1-C3 | 任务窗口 | user | 无 | Tasks 导出 |
| C6 | 班级/团队任务汇总 target-summary | `GET /v1/core/task/target-summary`（openapi:4062） | `task_target_summary.go:66-237` | 目标当前成员（active-only 实时解析）+ judgeUsers；doneMembers/完成率 | 继承 C1-C3 | 任务窗口 | user | `task:target-summary:v1:<type>:<id>:<active/archived/all>` 60s（:263-289） | Rank.vue 班级任务块 |
| C7 | 历史做题记录导出（同步单人） | `GET /v1/core/export/records`（openapi:3783） | `export.go:214-283`；参数 `export_params.go:166-223`；SQL `dal/export.go:44-154` | submit_logs 6 列（时间/平台/题号/题名/链接/状态）；[from,to)；平台白名单；onlyAc | 力扣只导出真实流水（条数<生涯 AC 属预期，但 UI 未说明，P3-4） | from 缺省 0=全史；to 缺省 now；to≤now+60s | user+submit_id（行） | 无缓存 | MyExports / 各页导出 |
| C8 | 历史记录导出（异步 ZIP） | `POST /v1/core/export/job`（openapi:3894；状态 3970；列表 4018） | `export.go:397-560,669-870` | 同 C7 按成员逐文件；班级人数 ≤300、行数 ≤200000 双预检；Redis job 24h | 同 C7 | 同 C7 | 同 C7 | Redis `export:job:v1:<id>` 24h 等（AGENTS.md:322-331） | MyExports |
| C9 | 比赛参与（我参加的比赛/比赛榜） | `GET /v1/core/contest/list`（openapi:158）、`/history`（126）、`/ranking`（190） | `service/contest.go:32-149,231-258`；SQL `dal/spider.go:67-180` | contests JOIN contest_participations；AcCount 存值（力扣恒 0，保留 Rank/TotalCount） | 力扣周赛 AcCount=0（AGENTS.md:94），前端"通过"列应显示 "-"（待核实 Contest.vue） | 无窗口 | (platform,contest_id)+user | 无缓存（旧 ZSet 已下线） | Contest 页 |
| C10 | 平台赛历 | `GET /v1/core/contest/calendar`（openapi:218） | `service/contest_calendar.go:183-249`；`task/contest_calendar.go` | contest_calendar；phase 查询时现算；lastSyncedAt=筛选平台 MAX(last_seen_at) | 与"我参加的"分表；解绑不影响赛历 | from 缺省 now-7d / to now+30d；服务端 now | (platform,platform_contest_id) | 无（cron 只 upsert） | Home.vue:612（近期比赛）；Contest 页 |
| C11 | 力扣生涯/日汇总（total_ac/total_submits/ac_submits/recent_logs_source） | 无独立接口，被 A1/A7/A8/A14 消费 | 写入 `biz/service/spider.go:541-601`；抓取 `spider/platform/leetcode.go:477-568` | user_platform_stats + user_platform_daily_stats（ac_submits/ac_count 恒 0） | 只有真实数据；降级 15 条 AC 时 recent_logs_source 记录来源 | 日汇总增量 90 天/全量 365~700 活跃日 | (user,platform) / (user,platform,date) | 随统计缓存 | Profile/Home 平台行 |
| C12 | 抓取审计 spider audit | `GET /v1/core/spider/audit`（openapi:1510） | `statistic_ops.go:629-725` | 每平台 submit_logs 计数（同 A8 公式）+ 力扣 ups 覆盖；stale 阈值 24h；lastRawFetchedCount 与 lastFetchedCount 同值（假字段） | 同 A8 | 全史 | platform+problem_key | 无缓存 | 管理端 System.vue |
| C13 | 缓存状态/清理 | `GET/POST /v1/core/statistic/cache-status`、`cache-clear`（openapi:1658/1628） | `statistic_ops.go:733-916` | 精确 key + 有限前缀 SCAN/UNLINK；状态诊断不展示 ranking/class-detail（P2-4） | — | — | — | 自身 | Dashboard/System.vue |
| C14 | 平台同步状态（lastSuccessAt 等） | `GET /v1/core/spider/status`（openapi:364） | spider service / spider_sync_statuses | 每平台状态、last_success_at、pending_full_sync | 洛谷/QOJ 插件模式 | — | (user,platform) | 无 | Home.vue:690；ChangeProfile.vue |
| C15 | 资料页统计卡（含"全站平均"对比） | 前端组合 | `Profile.vue:1975-2020` | 自己=period(userId)；全站=period(-1)；AC 率=ac.total/submit.total；全站平均=global.total/userCount | 继承 A1/A4 | 继承 | — | — | Profile 统计卡 |
| C16 | 首页/资料页二次计算 | 前端组合 | `Home.vue:282-300`；`Profile.vue:1975-2020` | 战报条直接取 period 字段；资料页 AC 率/平均为前端二次计算（未发现与后端不一致，但属"前端可算"项） | — | — | — | — | Home/Profile |

> 矩阵中"力扣例外"共出现 4 种写法：①流水排除+汇总叠加（A1/A4/A7/A14）；②仅真实采样（A2/A3/A6/A9/C2/C7）；③仅日汇总提交（A5/A8/B10 的 WeekSubmit）；④官方生涯数直接覆盖（A8 summary、C12）。**这 4 种必须在指标目录里显式命名，否则实现者继续各写各的。**

---

## 3. 不一致与缺陷清单

### 3.1 P0（0 条）

未发现会导致数据损坏、越权或全站数字整体错误的 P0。理由：写入链路（零假行、GREATEST 防双计、upsert 幂等）核实无重复计数；缓存 key 未发现缺维度串号；统计接口无跨用户写操作。

### 3.2 P1（7 条，必须在本轮重构前定口径）

#### P1-1 热力图 AC = "AC 提交次数"，与全站 AC"去重题数"冲突

- **现象**：`GET /statistic/heatmap?isAc=true` 每个自然日返回 `COUNT(*)`（该日 AC 提交条数）；而 `period.ac.today/thisWeek`、排行榜 `period.ac.*`、班级每日 AC、任务 count 全部是"按 platform+problem_key 去重后的题数"。同一题当天 AC 两次，热力图记 2，本周 AC 记 1。
- **证据**：
  - 热力图 AC：`app/core_data/internal/data/dal/statistic.go:92-105`（`SELECT ... COUNT(*) AS cnt ... AND verdict='AC'`；`:100-105` 只决定是否追加 verdict 条件，没有 DISTINCT）。
  - 去重 AC：`dal/statistic.go:282-289`（`COUNT(DISTINCT CASE WHEN verdict='AC' ... THEN user_id ｜｜ platform ｜｜ ...`）；`ranking_stats.go:171-175`；`ranking_stats.go:264-272`。
  - 前端把两条曲线画在一起：`src/views/Profile.vue:1654-1664`（并行请求 isAc=false/true）、`:1694-1700`（同一 chartOption 的 legend `["AC","提交"]`）；`src/views/Dashboard/Statistics.vue:449-461` 同样。
- **影响**：同一页面"本周 AC 卡片"与"近 30 天 AC 曲线合计"不相等；教师 Dashboard 用 AC 曲线做趋势判断会被重复提交放大。
- **建议**：指标目录把二者命名为不同指标：`ac_submits_daily`（提交次数，展示用）与 `ac_problems_daily`（去重题数，统计/榜单用）。短期可把 isAc=true 改为 DISTINCT，但会改变历史曲线语义，需产品拍板；契约 v2 必须写清单位（"题" vs "次"）。

#### P1-2 力扣刷题量 count 任务只能统计采样流水

- **现象**：count 任务判定 `COUNT(DISTINCT (platform,problem_key))` 直接扫 `submit_logs`，不区分平台；而力扣在 `submit_logs` 只有"每次抓取最近 30 条真实提交（降级 15 条 AC）+ 历次累积"的采样行，没有全历史；`user_platform_daily_stats` 只有每日提交数（ac 恒 0），无法补 AC 题数。
- **证据**：
  - count 判定不限平台：`app/core_data/internal/service/task_rules.go:107-111,179-191`；判定 SQL：`task_judge.go:6-9,125-133`、`dal/task.go:495-521`。
  - 力扣落库边界：`biz/service/spider.go:558-584`（日汇总只写 submits，ac=0）、`:586-601`（submit_logs 只写最近 30/15 条，不删历史、自然累积）。
  - 产品规则：力扣"只能用于刷题量或手动项"（`task_rules.go:132-133`、`app/core_data/internal/data/model/task.go:38-48`），即系统主动把力扣用户导向 count，但 count 恰恰是最不准的口径。
- **影响**：纯力扣学员的 count 任务完成数取决于"最近是否被同步过、采样行里是否含那几题"，**可能一直不达标或提前达标**；教师端统计/导出与个人生涯数字不一致。
- **建议**（三选一，需产品裁决）：① 力扣学员的 count 判定改用"日汇总 submits 累计"（提交量而非题量，需改任务语义）；② count 任务对力扣学员仅提示"数据不完整，请人工确认"，并在统计/导出标注；③ 任务创建时禁止把力扣学员纳入 count 自动判定（按 target 成员平台组成校验）。

#### P1-3 团队统计两套成员集合：团队详情 vs 团队榜/班级团队

- **现象**：`/user/team/detail`（及 `/my`）的 stats 以 `team_members` 全量行计算（`ListMemberRows` 仅 JOIN users 过滤 deleted_at，不筛 status/is_test/role），成员数、ΣTotalAC、AvgAC 都含 disabled/离校/测试号；而团队榜 `mode=team` 与 class-teams 用 `ListRankingSnapshot` 的"资格用户"集合（未删除 + role≠3 + is_test=false + status=active）。同一团队在两个页面人数/人均可不同。
- **证据**：
  - 详情：`app/user/internal/service/team.go:1261-1292`（memberCount=len(rows)）、`team_rules.go:191-206`（Avg=TotalAC/memberCount、ActiveMembers=WeekSubmit>0）；成员行 SQL `app/user/internal/data/dal/team.go:299-313`（JOIN users ... AND u.deleted_at IS NULL，无 status/is_test/role 条件）；`CountMembers`（`dal/team.go:293-299`）同样不过滤。
  - 榜单：`app/user/org_bridge.go:205-215`（`role_id <> 3 AND is_test=false AND status='active'`）；`ranking.go:535-580`（membersByTeam 只来自 snapshot.Users）；class-teams `ranking_class.go:259-295`。
  - 团队详情的 AC 数据 `GetUserACStats` 对 disabled 用户也照算（`biz/service/team_stats.go:95-144`，无用户状态过滤）。
- **影响**：同一团队页与团队榜的"人数/人均 AC/合计 AC"分叉；测试号/离校号残留时更明显；导出成员集合又是第三套（排除 is_test、保留非 active，`export_members.go:176-202`）。
- **建议**：在指标目录中定义 `team_members_scope`（榜单口径 / 展示口径 / 导出口径）并在契约 v2 写清；团队详情若保留"全量成员"展示，另给 `ranking_members` 与 `ranking_total_ac` 两个显式字段，避免同名 stats 混用。
#### P1-4 全站成就百分位/中位数/解锁率未按用户资格过滤

- **现象**：`achievementUserMetrics` 直接 `SELECT user_id, ... FROM submit_logs GROUP BY user_id`，并 `FROM user_platform_stats WHERE platform='LeetCode'` 合并生涯数；**没有任何用户状态/角色/测试号过滤**。因此测试号、disabled/离校号、历史有数据的教师都会进入全站百分位母体与中位数；而排行榜/班级/团队统计统一排除这些用户。
- **证据**：`statistic_ops.go:1041-1066`（全站指标 SQL）、`:1079-1089`（力扣生涯合并）、`:1091-1122`（构建 metrics）、`:1162-1289`（百分位/中位数/leader）；对照 `ranking.go:372-379`、`org_bridge.go:205-215` 的资格定义。
- **影响**：`夜间限定皮肤`（night ≥90 百分位）、`卷王预备役`（提交数 ≥80 百分位）、`今日卷王`、`全站第一红` 等 server 稀有成就的解锁判定会被测试号/离校号污染；同时 `achievement/global-snapshot` 登录即可读全区 userId 的 percentiles（路由无 staff 校验）→ 低敏隐私问题。
- **建议**：把"榜单资格用户集合"抽成唯一谓词（见 §4），成就聚合在 SQL 层 `WHERE user_id IN (SELECT ...)` 或 Go 层过滤；同时给 global-snapshot 加 staff/本人限制。

#### P1-5 前端成就二次计算：只扫最近 ≤1000 条 + AC 率分子分母混源

- **现象**：Profile 为渲染成就，先分页拉最近提交（`maxLogs = 1000`，`Profile.vue:1538-1570`），再在浏览器里算"单日最大 AC/WA、连续 AC/WA、深夜 AC 数、WA→AC、跨年、七夕三行、退役失败"等时序成就；这些成就文案多数写"全期"。更严重的是 `acceptRatePercent`：分子来自最近 1000 条里的 AC 条数，分母用 `period.submit.total`（生涯总提交，含力扣官方 total_submits），两个不同量纲相除。
- **证据**：`Profile.vue:1540,1542-1570`（1000 条上限）；`src/utils/v11Features.ts:460-462`（`totalSubmit = period.submit.total || submitLogs.length`；`acceptedSubmit = submitLogs.filter(AC).length`；`acceptRatePercent`）；`v11Features.ts:593-625`（"全期 CE/凌晨/跨年"等条件）；前端把结果反写快照 `Profile.vue:1204-1220` → 后端 `feature_snapshots` 再算"全站解锁率"（`statistic_ops.go:1162-1189`）。
- **影响**：① 提交量 >1000 的用户，单日/连续类成就永远判不到真实峰值（或误判）；② 提交量越大 AC 率越低 → `莽夫型选手`（要求 AC 率低于中位数）容易误解锁，`低调高手` 几乎不可能解锁；③ "全站解锁率"分母是"访问过个人页并成功写快照的人数"，不是全站用户，指标定义本身失效。
- **建议**：把时序成就全部下沉到后端 `achievement/global-snapshot`（已有全史 SQL），前端只展示；若必须前端算，则改为调用后端分页接口并显式标注"仅最近 N 条样本"，且 AC 率统一用 `ac.total/submit.total`（两个都是生涯口径）。解锁率改为"全站资格用户"为分母（与 P1-4 同源）。

#### P1-6 力扣时间窗 AC 系统性低估，且指标层无声明

- **现象**：`period.ac.today/thisWeek/lastWeek/...`、排行榜 `period.ac.*` 与 week 排序、`platform-period` 的力扣 AC 窗口，都从 `submit_logs` 取"力扣真实采样 AC 行"；力扣 `user_platform_daily_stats.ac_count` 恒 0，无法补。新绑定用户只有最近 30 条采样，旧用户靠历次抓取自然累积——窗口内 AC 可能远低于力扣官网。
- **证据**：`dal/statistic.go:282-289`（窗口 AC 无平台排除/汇总补充）、`:315-392`（力扣汇总只补 `ac_total`，不补窗口）、`:451-461`（只加总生涯，不加窗口 AC）；`ranking_stats.go:171-175,195-205`（用户榜窗口 AC 同样只取 submit_logs）、`:236-258`（week_ac 同）；`biz/service/spider.go:586-601`（采样边界）。
- **影响**：力扣重度用户的本周榜排名与"本周战报"偏低；学生对照官网会怀疑数据。AGENTS 仅在"统计口径"一节笼统声明"时序成就排除力扣"，**没有**在指标/契约层声明"力扣时间窗 AC 为采样值"。属"业务规则未落到指标定义"的典型。
- **建议**：在指标目录中把 `ac_window` 的力扣实现标注为 `partial_sample`，前端在力扣行/曲线加"采样"提示；榜单 week 排序如面向全校，需产品决定是否对力扣-only 用户加标记或改用"提交量"榜。

#### P1-7 班级每日 AC 序列含力扣采样 AC，与设计稿/前端注释冲突

- **现象**：class-detail 的 `dailyAc` 用 `COUNT(DISTINCT (user_id,platform,problem_key)) WHERE verdict='AC'`，未排除 `platform='LeetCode'`；设计稿明确"每日 AC 序列只统计 submit_logs 真实明细（力扣无历史逐日 AC，不计入每日 AC）"，前端 Rank.vue 注释也写"力扣无逐日 AC，不计入"。
- **证据**：实现 `app/core_data/internal/service/ranking_stats.go:261-272`（无 platform 条件；注释只说"力扣无历史逐日 AC，只能依赖真实明细…与本周 AC 口径一致"）；设计 `docs/教学组织与任务系统/01-设计规格.md:761`；前端 `src/views/Rank.vue:1108`。
- **影响**：班级热力图/每日 AC 曲线在力扣用户活跃的日期出现"额外"AC，与汇总条"本周 AC"逐日求和不可解释；三处文档/实现各说各话，后续重构必然再踩。
- **建议**：以设计稿为准排除力扣（与 A6 的"提交热力图"分开），或反过来修改设计稿并在指标目录写明"含力扣真实采样 AC"。无论哪种，必须只保留一个定义。


### 3.3 P2（14 条）

| # | 问题 | 证据 | 建议 |
| --- | --- | --- | --- |
| P2-1 | **"班级人数"四种口径**：后台 `classes.members`=全部未删用户；榜单/班级详情=资格过滤后；导出=排除测试号但保留离校；class-teams 用榜单口径 | `app/user/internal/service/class.go:490-527`；`ranking.go:486-518`；`ranking_class.go:137-163`；`export_members.go:176-202` | 指标目录定义 `class_members_total` / `class_members_ranking` / `class_members_export` 三个 id，不再复用 "members" |
| P2-2 | **周起点/时区 4 份重复实现**：dal / ranking / team_stats / 前端 heatmap range；目前一致但无共享常量与单测锁定 | `dal/statistic.go:815-824`；`ranking.go:156-165`；`team_stats.go:43-52`；前端 `utils/statistics.ts` heatmap range | 抽 `timeutil.WeekStartShanghai(now)` 单源 + 固定时钟单测（跨日/跨年/周日/夏令时无关） |
| P2-3 | **userId 缺省 sentinel 不一致**：heatmap `0=全站`；period/platform-period `-1=全站`；platform-detail 要求 >0；team-period 用 CSV | `openapi.yaml:409-457,1204-1281`；`dal/statistic.go:106-108,308-311`；`server/http.go:126-183`；`biz/statistic.go:152-167` | v2 用 `scope=all/self` 显式枚举或 user_id 省略=本人，禁止魔法值 |
| P2-4 | **缓存诊断/失效盲区**：抓取后不主动清 heatmap（只靠 60s TTL，注释明确）；ranking/class-detail/class-teams 也只在 TTL 过期刷新；管理端 cache-status 不展示 ranking/class-detail keys（只有 clear 覆盖） | `biz/service/spider.go:974-1002`；`biz/statistic.go:18,79`；`ranking.go:51-52,267-275`；`statistic_ops.go:733-746,773-786` | 统一 `stats.CacheOwner`：每次写后按依赖清；状态页列出全部统计 key 前缀 |
| P2-5 | **class-teams 每次回源把全站用户 ID 全量下推**（ids 收集 snapshot.Users 全部，而非本班团队成员工会）→ 大用户量时 IN 列表巨大、单次查询变慢（有 60s 缓存兜底） | `ranking_class.go:229-247` | 只下推"这些团队的成员 ID"（usersByTeam 并集）；或复用团队榜缓存 |
| P2-6 | **提交记录游标分页会漏同秒记录**：SQL 用 `time < ?`，前端以 `lastLog.time` 作 cursor；同一秒多条提交会被跳过；ranking page>100000 静默钳制而非 400 | `dal/spider.go:35-51`；`Profile.vue:1563-1566`；`ranking.go:237-252` | cursor 用 `(time,id)` 复合；v2 非法分页参数 400 |
| P2-7 | **人均 AC 整数除法后排序**：Avg=total/members（floor）再按 Avg 排序；3.9 与 3.1 可能并列，排序退化为合计 AC 比较；前端展示也是 floor | `ranking.go:508-517,569-578,742-767` | 保留精确余数（cross-multiply 比较）或存 float/borrow 小数 |
| P2-8 | **spider audit 与 platform-detail 计数 SQL 两套重复**；lastRawFetchedCount 与 lastFetchedCount 同值（v1 无独立数据源仍对外暴露）；FilteredAbnormalCount 含恒 0 的 skipped | `statistic_ops.go:473-483` 对 `:690-700`；`:673-680`；`:709` | 抽 `repo.PlatformCounts(user,platform)`；契约 v2 删除假字段或标 deprecated |
| P2-9 | **"今日提交/今日 AC"两套口径**：成就全站指标用 submit_logs 非力扣（TodaySubmit/TodayAc）；period 今日提交=非力扣+力扣日汇总。同一"今日"数字在两个页面不同 | `statistic_ops.go:1046-1048` 对 `dal/statistic.go:274-290,451-461` | 指标目录命名 `today_submit_flow`（全站成就口径）与 `today_submit_all`（展示口径） |
| P2-10 | **同名字段多义**：ranking 行 acCount 在 user 行=个人生涯 AC，在 class/team 行=合计 AC；totalAc 只 class/team 行有；members 语义随 mode 变化。契约 v2 若沿用会直接带病 | `ranking.go:86-108,405-424,491-507,553-568` | v2 拆成 user.ac_count / class.total_ac / team.total_ac 等判别式联合类型 |
| P2-11 | **全站视图下 platform-period 各平台 AC 合计 ≠ period 全站 AC**：per-platform COUNT(DISTINCT (platform,problem_key)) 丢了 user 维度；单用户时等价，userId=-1 时高估 | `dal/statistic.go:523-530` 对 `:282-289`；`Home.vue:570`（userId=0/-1 时全站） | 全站平台行改用 COUNT(DISTINCT (user_id,platform,problem_key)) 或明确标注"平台题量榜"不可加 |
| P2-12 | **抓取后 60s 内榜单/班级页陈旧**：ranking/class-detail/class-teams 无主动失效；同步成功提示后用户刷新仍看到旧排名 | `ranking.go:51-52,267-275`；`biz/spider.go:974-1002`（不含 ranking key） | 抓取成功事件里增删 `statistic:ranking:v3:*` 等（或缩短 TTL 并加 stale-while-revalidate） |
| P2-13 | **归档班级语义分歧**：`ranking?mode=class&classId=<archived>` 返回 404（只列 active），但 class-detail 对归档班可查历史；同一 classId 两个接口一个 404 一个 200 | `ranking.go:454-467`；`ranking_class.go:130-137`；设计 `docs/…/01-设计规格.md:761` | v2 契约写清并统一：archived 作为资源状态返回 200+status，或都 404 |
| P2-14 | **`/statistic/team-period` 无前端消费**（api.ts 有定义但无页面调用），却维护一套独立 SQL（与 GetPeriodCount/GetUserACStats 重复），属"漂移温床" | `app/core_data/internal/service/statistic.go:106-142`；`openapi.yaml:1247`；前端 grep 只有 `src/utils/api.ts:5529-5544` | v2 前确认删除或纳入指标目录（否则删接口） |

### 3.4 P3（5 条）

| # | 问题 | 证据 | 建议 |
| --- | --- | --- | --- |
| P3-1 | **核心公式常量散落**：AC 去重键表达式在 dal 内两份（period/team），周起点三份，AC SQL `verdict='AC'` 字面量十余处 | `dal/statistic.go:226-228,282-289,660`；`ranking_stats.go:171-175`；`task_judge.go:1-14` | 统一为 metric 包常量/表达式（见 §4） |
| P3-2 | **注释与实现漂移**：buildClassDailyAcSQL 注释称"与本周 AC 口径一致"，实际含力扣采样（本周 AC 也含，但设计稿要求排除）；buildRankingBasicStatsSQL 注释称"同首页本周战报"——口径确实同，但代码重复 | `ranking_stats.go:234-236,261-263` | 注释引用指标目录 ID，不再描述口径 |
| P3-3 | **userId 非正未校验**：period/heatmap 对 userId=0/-2 返回全 0 或全站，语义取决于 DAL 判断（userId != -1 / userId != 0），负值行为未定义 | `dal/statistic.go:106-108,308-311`；`server/http.go:126-183` parseQueryInt64 默认值 | v2 显式 400 或归一 |
| P3-4 | **导出与页面口径差异未在 UI 说明**：导出只含 submit_logs，力扣用户导出条数/AC 数会小于"生涯 AC"（后者含官方 total_ac） | `dal/export.go:44-51`；`biz/spider.go:541-601` | 导出说明/文件头加"力扣仅含真实抓取明细" |
| P3-5 | **前端 Rank 对班内 week top10 再排序**（与后端排序规则重复实现；当前规则一致，但任一改动即漂移） | `src/views/Rank.vue:1085-1094`；后端 `ranking.go:715-732` | 由后端在 class-detail 返回已排序列表或提供 sort=week 参数 |


---

## 4. 「指标目录 + 单一实现」重构方案（让口径只有一个定义、一个实现）

### 4.1 指标定义：Metric Catalog（代码 + 文档双落）

在 `app/core_data/internal/metrics/`（或 `domain/metric`）建只读目录，禁止业务代码再写魔法值：

```go
type MetricID string // 稳定的对外 ID，v2 契约/文档引用同一字符串

type PlatformScope uint8 // 力扣例外的 4 种已命名形态
const (
    ScopeFlowExclLC        PlatformScope = iota // 流水排除力扣，生涯/窗口 AC 由汇总补（A1/A2 生涯）
    ScopeFlowRealOnly                           // 只用真实流水（窗口 AC/任务 count/A6 热力图 AC 提交）
    ScopeDailySubmitsOnly                       // 只取力扣日汇总提交数（A5/A4 提交）
    ScopeOfficialCareer                         // 力扣官方生涯数直接覆盖（A8 summary/C12）
)

type Window uint8 // lifetime / today / this_week / last_week / this_month / last_month / this_year / last_year / custom

type DistinctKey uint8 // user_platform_problem / platform_problem / submit_row / user_day

type CacheSpec struct {
    KeyFn      func(args Args) string
    TTL        time.Duration
    Invalidate []Invalidation // e.g. OnSpiderSync(user), OnManualCheck(task,user), OnArchive(task)
}

type MetricSpec struct {
    ID        MetricID
    Label     string // 中文名（文档/前端统一）
    Unit      string // 题 / 次 / 人 / %
    Window    Window
    Platform  PlatformScope
    Distinct  DistinctKey
    Tables    []string
    Cache     CacheSpec
    Owner     string // 唯一实现所在文件/方法
}

var Catalog = map[MetricID]MetricSpec{ /* A1..C14 一行一个 */ }
```

文档侧：本文升级为 Metric Catalog 的权威表；`00-契约与架构重构总纲` 引用 metric id，不重复描述公式。CI 用 `go test` 断言 Catalog 覆盖 v2 OpenAPI 中每个统计字段（字段名→metric_id 映射表）。

### 4.2 唯一实现位置：analytics repo 的 6 个复用方法

当前 6 处生涯 AC 重复、4 处本周 AC 重复、2 处计数汇总重复。收敛为 **core_data/analytics/repo 的只读方法**（v1/v2 及其它域全部调用同一方法）：

| 复用方法（建议签名） | 覆盖指标 | 取代的实现 |
| --- | --- | --- |
| `GetUserACStats(ctx, userIDs []int64, at time.Time) (map[int64]UserACStat, error)` | 生涯 AC、本周 AC、本周提交（含力扣 4 形态） | `biz/service/team_stats.go:76-156`；`ranking_stats.go:236-258` 的生涯/本周部分 |
| `GetUserPeriodStats(ctx, userIDs []int64, at time.Time) (map[int64]UserPeriodStat, error)` | 7 窗口 submit/ac（用户榜、period、首页） | `dal/statistic.go:268-313,315-392`；`ranking_stats.go:152-232` |
| `GetDailyActivity(ctx, userIDs []int64, fromDay, toDay string, kind ActivityKind) (map[string]DailyPoint, error)` | 热力图（提交/AC 两种单位）、班级每日 AC、每日活跃 | `dal/statistic.go:85-187`；`ranking_stats.go:261-289` |
| `GetGroupDailySeries(ctx, memberIDs []int64, from, to time.Time, metric MetricID)` | 班级 365 天序列 | `ranking_stats.go:127-150` |
| `CountWindowDistinctAC(ctx, userIDs []int64, from, to time.Time, platformScope PlatformScope)` | 任务 count 判定 | `dal/task.go:481-521` |
| `GetPlatformCounts(ctx, userID int64, platform string) (PlatformCounts, error)` | spider audit / platform-detail 汇总 | `statistic_ops.go:473-483` 与 `:690-700` |

规则：**handler/usecase 不得写 SQL 拼公式**；公式只在 repo 出现一次；ranking/task/achievement 只做"取数 + 排序/聚合展示"。班级/团队/榜单的 Go 侧求和可保留（它们是对同一 member stats map 的求和，属展示聚合，不重复口径）。

### 4.3 缓存归属

- 每个 metric 的缓存 key 由 `MetricSpec.Cache.KeyFn` 生成（含 metric id 版本），禁止手写字符串；
- 失效事件表化：`OnSpiderSync(user)` → 用户级 period/heatmap/ranking/class-detail/class-teams/task-progress 相关 key；`OnManualCheck(task,user)` → task progress/stats/target-summary；`OnArchive(task)` → 同上；`OnRosterChange(class)`/transfer → ranking/class-detail/class-teams 前缀；
- key 版本统一 `metric.v1.<id>.<dims>`；版本由 Catalog 升版，旧 key 自然过期（无需 SCAN）；
- 管理端 cache-status 展示 Catalog 全表（当前缺 ranking/class-detail，见 P2-4）。


### 4.4 golden / 对账测试设计（重构安全网）

1. **SQL golden 测试（无 DB）**：每个 repo 方法已有部分"占位符数=参数数"断言（如 `statistic_perf_test.go:59-115,240-259`），补"字段→metric id"映射断言，SQL 文本变更必须同步改 golden。
2. **真实 PG fixture 集成测试**（在现有 `127.0.0.1:15433` 集成库跑，串行）：固定 8 类用户 fixture——0 提交、仅力扣(有 ups 无流水)、仅力扣(有流水无 ups)、力扣+其它平台、教师、测试号、disabled、删号；每类断言 A1~C14 期望值；用固定 `at`（注入 clock）避免时钟抖动。
3. **不变量测试**：`0 ≤ today ≤ thisWeek ≤ thisMonth ≤ thisYear ≤ total`；`class.summary.totalAc == Σ member.totalAc`；`ranking class total == class-detail total`；`team detail total == ranking team total`（在成员集合统一后）；`热力图 AC 去重版 == 每日去重题数`。
4. **双跑对账（新旧实现）**：见 4.5。
5. **前端 golden**：禁止页面二次计算 server 指标；对"AC 率/平均"等必须调后端字段；组件测试断言显示值直接来自接口。

### 4.5 迁移时如何保证新旧口径逐位一致（双跑 SQL 对账 + 抽样）

**原则：先搬形状，不搬公式；v2 内部先复用 v1 的 repository 方法，等对账通过再改实现。**

1. **影子双读**：v2 handler 内部调用 `repo.GetXxx`（即 v1 同一个 SQL），响应同时组装 v1 老结构（内存中），integration test 用固定 clock 对比两个结构里每个数值 `==`；缓存不参与对账（绕过 cache 直读 DB）。
2. **生产/演练库双跑 SQL 对账**：为每个 metric 写 `reconcile_<metric>.sql`（旧公式）与 `reconcile_<metric>_new.sql`（新实现），在备份库/演练库同事务快照下跑：
   - 全量：`EXCEPT` 双向求差，期望 0 行；对 SUM 型指标比较聚合值；
   - 抽样：随机 5% 用户 + 边界集合（0 提交、仅力扣、教师、测试号、同秒多提交、跨年、周日夜）+ 全部班级/团队；
   - 输出 `diff 行数 / 最大绝对差 / 受影响 user_id 列表`，作为 PR 验收附件。
3. **在线抽样对账（灰度期）**：新增内部只读接口 `GET /v1/internal/metrics/reconcile?metric=<id>&ids=...`（仅管理员/内网），前端切换前每天跑一次，diff≠0 阻断切换；用后台缓存状态页展示最近一次对账时间与结果。
4. **时钟固定**：所有 "now" 通过 `Clock` 接口注入（当前非测试 `time.Now()` 66 处，统计域先收敛），测试用固定 now，避免跨秒/跨日导致"假 diff"。
5. **缓存隔离**：对账期间 v1/v2 用不同 key 版本，避免互相污染；切换完成后 bump 版本、观察 1 周再删旧。
6. **退出条件**：连续 3 天对账 diff=0 且抽样 1000 用户逐位一致；前端切 v2 后旧接口标 Deprecation 并观察一周；期间保留"回滚到 v1"开关（按域 feature flag）。

---

## 5. 未覆盖 / 待核实

| # | 事项 | 说明 |
| --- | --- | --- |
| 1 | 未跑集成测试/未连库 | 只读纪律；矩阵数值均为静态推导，未用真实数据验证 |
| 2 | 前端只覆盖关键页面 | Home/Profile/Rank/Dashboard·Statistics/Teams/ChangeProfile 的数据源与二次计算；未逐页检查 Contest.vue、Tasks/Detail.vue、后台各页展示数字是否还有前端重算（建议前端审计员补） |
| 3 | 力扣周赛 AcCount=0 的前端展示 | AGENTS 称前端"通过"列显示 "-"，本次未读 Contest.vue 确认（待核实） |
| 4 | `user_platform_stats.total_ac` 的接口语义 | 代码按"总过题数"使用（GREATEST 防重），字段名像"总 AC 提交数"；需以 leetcode.cn GraphQL 实测字段为准（待核实） |
| 5 | 成就 todaySubmit 是否应含力扣日汇总 | 产品未定义；当前后端成就不含（P2-9），前端"今日战报"含 |
| 6 | `/statistic/team-period` 是否仍被外部客户端（油猴脚本/第三方）使用 | 前端无调用；删除前需查 nginx access log/审计（待核实） |
| 7 | `achievement/global-snapshot` 的权限口径 | 当前登录即可读全区 userId percentiles；是否接受需安全审计确认 |
| 8 | `target-summary` 的 IDOR | 登录即可读任意 class/team 的完成率（仅计数、无姓名），低敏；是否加对象范围校验需产品/安全拍板 |
| 9 | 性能数据 | 未实测 ranking 全量聚合、class-teams 全站 IN、成就全表扫描在 2C/3.5G 上的耗时；API-11 已知 500 用户 413ms（命中 9ms） |

---

## 6. 附：关键公式原文（便于逐条核对）

1. 生涯 AC（周期/平台）：`dal/statistic.go:372-378` —— `COALESCE(SUM(GREATEST(COALESCE(ups.total_ac,0), COALESCE(lc_solved.solved_cnt,0))),0)`；用户榜：`ranking_stats.go:195` —— `COALESCE(v.non_lc_ac,0) + GREATEST(COALESCE(l.total_ac,0), COALESCE(v.lc_ac,0))`。
2. 窗口 AC：`dal/statistic.go:282-289` —— `COUNT(DISTINCT CASE WHEN verdict='AC' AND time>=? AND time<? THEN user_id ｜｜ platform ｜｜ problem_key END)`。
3. 热力图 AC（提交次数）：`dal/statistic.go:96-105` —— `COUNT(*) ... AND verdict='AC'`。
4. 班级每日 AC：`ranking_stats.go:264-272` —— `COUNT(DISTINCT (user_id, platform, problem_key)) ... WHERE verdict='AC' AND time>=? AND time<? GROUP BY to_char((time AT TIME ZONE 'Asia/Shanghai')::date)`。
5. 任务 count：`dal/task.go:500-504` —— `SELECT user_id, COUNT(DISTINCT (platform,problem_key)) ... WHERE verdict='AC' AND time>=? AND time<?`。
6. 本周存活（WeekSubmit）：`biz/service/team_stats.go:124-144` —— 非力扣 `COUNT(*)` + 力扣 daily `SUM(submits)`。
7. 独享 AC 分钟：`statistic_ops.go:240-249` —— `GROUP BY DATE_TRUNC('minute', time) HAVING COUNT(DISTINCT user_id)=1`，且 `platform <> 'LeetCode'`。
8. 成就今日：`statistic_ops.go:1047-1048` —— `DATE(time AT TIME ZONE 'Asia/Shanghai') = (NOW() AT TIME ZONE 'Asia/Shanghai')::date`（排除力扣）。
9. 导出窗口：`dal/export.go:48-69` —— `WHERE user_id = ? AND time >= ? AND time < ? [AND platform IN (...)] [AND verdict='AC']`。
10. 赛历默认窗口：`service/contest_calendar.go:109-127` —— from 缺省 now-7d、to 缺省 now+30d；phase 比较用服务端 now（:183-193）。

---

> 维护约定：后续任何指标口径变更，先改本文 Catalog 表 → 再改 §4.1 的 MetricSpec → 再改 repo 唯一实现 → 跑 golden/对账 → 最后改契约与前端。禁止在 handler/前端新增口径实现。

