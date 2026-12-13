# G · 成就规则目录（旧实现 → 后端迁移）

> 状态：现行。来源：旧前端 `src/utils/v11Features.ts` 的 `buildAchievementBadges`（约 437–1051 行）与旧后端 `statistic_ops.go` 的成就/百分位 SQL。
> 原则：**规则与阈值全部迁后端 OJD（ojdata 读模型）**；前端只保留展示元数据（label/description/icon/tone/rarity/hidden/hiddenDescription）与解锁状态，不计算、不 localStorage 永久解锁。

## 0. 统计与口径

- 共 **48 条**徽章（不是早期估算的 ~30 条）；分为：总量 6、时序 29（含日聚合/连续）、全站百分位/排名 9、团队 3、账号 1。按**目录口径**：公开 35 条、隐藏 13 条；按**前端呈现**：公开 34 条、隐藏 14 条——差在 `today-lucky-ac`（目录公开、前端按隐藏处理，见 §4-6）。隐藏项未解锁不返回条件/描述，展示口径见 §4。
- 旧实现 29 条流水类规则只扫最近 ≤1000 条提交（Profile.vue:1538-1565），连续/时序/峰值类对活跃用户失真；新后端必须用全历史或日聚合。
- 团队类 3 条中，旧代码把成员 submitTotal/waTotal 硬编码为 0（Profile.vue:1149-1156），导致 little-jail-bro / ququ-chan 恒不可解锁；新后端由 TEAM Reader + OJD 聚合提供真实数据。
- 平台范围：时间窗/日聚合/连续类规则只对“完整流水”平台生效（力扣仅生涯汇总 + 最近采样流水，时间窗不可信）；生涯总量类允许力扣生涯汇总（GREATEST 防双计）。
- 全站类（34/37~44）必须读读模型快照（ojdata）/全站聚合，不允许在单用户请求里现算全站百分位。
- 百分位口径（沿用旧后端）：比例 = 严格小于该用户指标的人数 / 全站有效人数；阈值语义不变。最小样本量：night ≥90 需 ≥11 人、off-peak ≥95 需 ≥21 人、today-lucky ≥99 需 ≥101 人；样本不足时该条不产出（进度 0），不得用 `(n-1)/n` 伪造 100%。
- 全站分布不新增表：由 OJD reporting 作业按 ADR-019 直读 iam/org/team/ojdata 计算，解锁结果写 `ojdata.achievement_unlocks`；表数不变（44 表 + 2 视图 / 12 schema）。
- 解锁持久化：`ojdata.achievement_unlocks(user_id, achievement_key)`，写入幂等；删号由 OJD Purger 清理。

## 1. 规则表

| # | key | 名称 | 分类 | 触发条件 | 窗口 | 平台范围 | 进度 | 隐藏 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 1 | first-ac | Hello AC | 总量 | 累计真实 AC ≥ 1 | - | 6 平台（力扣含生涯汇总） | totalAc/1 | 否 |
| 2 | ten-ac | AC 小登 | 总量 | 累计真实 AC ≥ 10 | - | 同上 | totalAc/10 | 否 |
| 3 | hundred-ac | 百题斩 | 总量 | 累计真实 AC ≥ 100 | - | 同上 | totalAc/100 | 否 |
| 4 | thousand-ac | 千题修罗 | 总量 | 累计真实 AC ≥ 1000 | - | 同上 | totalAc/1000 | 否 |
| 5 | oj-wanderer | OJ 流浪汉 | 总量 | ≥3 个平台有 AC | - | 6 平台 | platformCount/3 | 否 |
| 6 | cross-server | 跨服作战 | 总量 | ≥5 个平台有 AC | - | 6 平台 | platformCount/5 | 否 |
| 7 | wa-until-dawn | WA 到天亮 | 时序 | 同一题 WA ≥10 次后最终 AC | 全期 | 完整流水平台（力扣采样不可信，建议排除） | 二值 | 否 |
| 8 | penalty-sitter | 罚坐选手 | 时序 | 同一题首次提交到 AC 间隔 >24h | 全期 | 完整流水平台 | 二值 | 否 |
| 9 | red-temperature | 红温战士 | 时序 | 30 分钟内同一题提交 ≥8 次 | 30min | 完整流水平台 | 二值 | 否 |
| 10 | rush-wa | 急急急急急 | 时序 | 任意 5 分钟内 WA ≥10 次 | 5min | 完整流水平台 | waIn5m/10 | 否 |
| 11 | compiler-victim | 编译器受害者 | 时序 | 全期 CE ≥10 次 | 全期 | 完整流水平台 | ce/10 | 否 |
| 12 | first-try-soul | 一发入魂 | 时序 | 某题首次提交直接 AC | 全期 | 完整流水平台 | 二值 | 是 |
| 13 | zero-legend | 零点传说 | 时序 | 任意一天 00:00–00:10 AC 一题 | 10min | 完整流水平台 | 二值 | 是 |
| 14 | luogu-at-four | 凌晨四点的武汉 | 时序 | 任意一天 04:00–05:00 有提交 | 1h | 完整流水平台 | 二值 | 是 |
| 15 | hands-on | 手感来了 | 时序 | 1 小时内 AC ≥5 题 | 1h | 完整流水平台 | acIn1h/5 | 否 |
| 16 | sus-opened | 疑似开了 | 时序 | 连续 AC ≥15 次 | 全期 | 完整流水平台 | consecutiveAc/15 | 否 |
| 17 | hands-off | 手感没了 | 时序 | 1 小时内 WA ≥8 次 | 1h | 完整流水平台 | waIn1h/8 | 否 |
| 18 | sus-cannot | 疑似不会 | 时序 | 连续 WA ≥15 次 | 全期 | 完整流水平台 | consecutiveWa/15 | 否 |
| 19 | last-stand | 绝地翻盘 | 时序 | 同一题连续失败 ≥7 次后最终 AC | 全期 | 完整流水平台 | 二值 | 是 |
| 20 | retirement-failed | 退役失败 | 时序 | >30 天无提交后重新 AC | 30d | 完整流水平台 | 二值 | 是 |
| 21 | seven-day-practice | 七日修行 | 时序 | 连续 7 天每天 ≥1 次 AC | 7d | 完整流水平台 | 二值 | 否 |
| 22 | monthly-ascetic | 月度苦行僧 | 时序 | 连续 30 天每天 ≥1 次提交 | 30d | 完整流水平台 | 二值 | 否 |
| 23 | streak-rehab | 断签复健 | 时序 | 连续 14 天无提交后再次 AC | 14d | 完整流水平台 | 二值 | 否 |
| 24 | retirement-edge | 退役边缘 | 时序 | 连续 30 天无 AC 后再次 AC | 30d | 完整流水平台 | 二值 | 否 |
| 25 | three-days-fishing | 三天打鱼 | 时序 | 一个月内提交 ≥10 天，但最长连续提交 ≤2 天 | 30d | 完整流水平台 | 二值 | 否 |
| 26 | daily-small-burst | 单日小爆发 | 日聚合 | 单日 AC ≥5 | 1d | 完整流水平台 | maxDailyAc/5 | 否 |
| 27 | daily-board-sweep | 单日屠榜 | 日聚合 | 单日 AC ≥20 | 1d | 完整流水平台 | maxDailyAc/20 | 否 |
| 28 | daily-redline | 单日红温 | 日聚合 | 单日 WA ≥20 | 1d | 完整流水平台 | maxDailyWa/20 | 否 |
| 29 | problem-marathon | 刷题马拉松 | 日聚合 | 单日提交 ≥50 | 1d | 完整流水平台 | maxDailySubmit/50 | 否 |
| 30 | high-intensity-training | 高强度训练 | 日聚合 | 连续 3 天每天提交 ≥20 | 3d | 完整流水平台 | 二值 | 否 |
| 31 | new-year-ac | 跨年 AC | 时序 | 1 月 1 日 00:00–01:00 AC | 1h/年 | 完整流水平台 | 二值 | 是 |
| 32 | three-line-love-letter | 三行情书 | 时序 | 同一年白色情人节/520/七夕均有 AC | 3d/年 | 完整流水平台 | 二值 | 是 |
| 33 | midnight-judge | 凌晨判官 | 时序 | 00:00–05:00 总提交 ≥100 | 全期 | 完整流水平台 | count/100 | 否 |
| 34 | night-limited-skin | 夜间限定皮肤 | 全站百分位 | 00:00–05:00 AC 数超全站 90% 用户 | 全期 | 完整流水平台 + 全站快照 | percentile/90 | 是 |
| 35 | undead-revival | 死者苏生 | 时序 | 同一题首次 WA 到首次 AC 间隔 ≥30 天 | 30d | 完整流水平台 | 二值 | 是 |
| 36 | not-bro | 不是哥们 | 时序 | 同一题首次 WA 到首次 AC 间隔 ≥100 天 | 100d | 完整流水平台 | 二值 | 是 |
| 37 | volume-king-trainee | 卷王预备役 | 全站百分位 | 总提交数超全站 80% 用户 | 全期 | 全站快照 | percentile/80 | 否 |
| 38 | reckless-submitter | 莽夫型选手 | 全站百分位 | 总提交百分位 ≥80 且 AC 率低于全站中位数 | 全期 | 全站快照 | 二值 | 否 |
| 39 | quiet-master | 低调高手 | 全站百分位 | AC 率百分位 ≥90 且提交数低于全站中位数 | 全期 | 全站快照 | 二值 | 否 |
| 40 | one-of-a-kind | 孤品 | 全站唯一 | 存在全站唯一的 AC 时间签名（分钟级） | 全期 | 全站快照 | 二值 | 是 |
| 41 | site-redest-day | 全站第一红 | 全站排名 | 单日 WA 数全站第一 | 1d | 全站快照 | 二值 | 否 |
| 42 | today-volume-king | 今日卷王 | 全站排名 | 今日提交数全站第一 | 1d | 全站快照 | 二值 | 否 |
| 43 | today-lucky-ac | 今日欧皇 | 全站百分位 | 今日提交 ≥10 且今日 AC 率全站前 1% | 1d | 全站快照 | 二值 | 否 |
| 44 | off-peak-master | 错峰高手 | 全站百分位 | 提交时间分布与全站平均差异前 5% | 全期 | 全站快照 | percentile/95 | 否 |
| 45 | solo-carry-double-pit | 一人牵俩狗 | 团队 | 团队内个人 AC 占团队总 AC ≥70% | 团队周期 | 团队上下文 | ratio/70 | 否 |
| 46 | little-jail-bro | 小牢弟 | 团队 | 团队内个人 WA 占团队总 WA ≥70%（团队 WA ≥10） | 团队周期 | 团队上下文 | ratio/70 | 否 |
| 47 | ququ-chan | ququ 酱 | 团队 | 团队总 AC ≥10、本人 ≥1 提交、个人 AC 占比 <10% | 团队周期 | 团队上下文 | 二值 | 是 |
| 48 | amnesia | 健忘症 | 账号 | 累计主动成功改密 >10 次 | 全期 | 账号事件 | count/11 | 是 |

## 2. 后端所需数据（OJD/读模型）

| 数据 | 来源 | 用途 |
| --- | --- | --- |
| 全历史 `ojdata.submissions`（verdict/time/platform/problem_key） | OJD | 时序/连续/日聚合/WA→AC/时间分布 |
| 只读视图 `ojdata.v_platform_totals` / `ojdata.v_solved_problems`（力扣汇总来自快照 `ojdata.platform_snapshots`） | OJD | 已解决题数/平台数/日聚合（含力扣官方快照） |
| reporting 竞技快照 + 全站指标（百分位/中位数/日榜/今日榜/唯一 AC 分钟/错峰分布） | OJD reporting 作业 | 全站类 34/37~44 |
| 团队聚合（成员 AC/WA/提交） | TEAM Reader + OJD | 团队类 45~47 |
| 改密事件计数 | IAM | 48 健忘症 |

## 3. 迁移与验收

1. 08 §1.3 定义原则；本附录给规则表；实现按本表逐条断言。
2. 前端 `v11Features.ts` 的 `buildAchievementBadges` 删除计算逻辑，保留 `ACHIEVEMENT_META`（key/label/description/icon/tone/rarity/hidden/hiddenDescription）与解锁查询。
3. 阈值/窗口必须用 `platform/clock` 可注入时间；时区 Asia/Shanghai；周边界沿用 08 §1。
4. 验收：48 条规则逐条 fixture（含边界：8/9/10 次、23:59/00:00、跨年、跨平台、力扣只有汇总、团队恰好 70%）；解锁幂等；删号清理；无 localStorage 永久解锁。
5. 旧实现中依赖 `teamContext` 的字段若新后端暂不可得（如唯一 AC 分钟/错峰百分位），在 reporting 作业里补算；不得让前端临时现算。

## 4. 前端展示层口径（`features/stats` + `/me/achievements`）

1. **独立路由**：成就墙在 `/me/achievements`（P33，登录后只读，见附录 J §1.2），资料页 `/me/profile` 不再含成就卡；一次 `GET /api/achievements` 拉全量进度（48 条），筛选与排序都在前端本地纯函数里做，不重复请求。
2. **公开 / 隐藏**：前端包内只放**公开成就**的展示元数据（`achievementsMeta.ts`，**34 条**：名称 / 描述 / 分类 / 稀有度）；**14 条隐藏项**（目录隐藏 13 条 + `today-lucky-ac`）的 key / 名称 / 条件 / 稀有度**不进前端包**，未解锁一律显示「???」+「解锁后揭晓」，不带分类、稀有度、进度与解锁时间。
3. **分类与稀有度**：分类 5 个（总量 / 时序 / 全站 / 团队 / 账号），稀有度 4 档（初白 / 粉蕾 / 山红 / 金叶）；两者都是静态策展，同一成就对所有用户同档，不随后端进度变化。
4. **筛选与排序**：分类 × 解锁状态（全部 / 已解锁 / 未解锁）× 稀有度三条件取交集；排序三选（最近解锁 / 目录顺序 / 稀有度降序）。隐藏未解锁卡只归「全部」分类与「全部稀有度」，排序时恒排最后。
5. **进度只认后端**：解锁状态、进度与解锁时间一律来自 `GET /api/achievements`；前端不 import 任何阈值、不 localStorage 永久解锁（§3-4、§7-3）。未解锁的渐进项只在「目标 > 0 且进度是可信数字」时显示进度。
6. **`today-lucky-ac` 的口径差异（目录 35 公开 / 前端按隐藏处理）**：目录口径公开 **35 条**（48 − 目录隐藏 13），前端展示元数据只有 **34 条**，差的正是 `today-lucky-ac`（今日欧皇，#43）。因此前端实际是 **34 公开 + 14 隐藏 = 48**：本表把 #43 记为公开（规则已实现，`internal/ojdata/internal/achievement/rules_b.go`，golden 已覆盖），而前端 `achievementsMeta.ts` 未收录它的展示元数据，按隐藏项对待——未解锁显示「???」；一旦解锁，卡片回落到后端返回的 title / description，分类与稀有度为空，只在「全部」分类与「全部稀有度」下出现。处置：**以代码为准，本表不删该行、不改「隐藏」列**；前端要补齐时加一条 META（5 个字段），不改后端规则与本表。

## 5. 旧实现缺陷与迁移风险（实测）

| # | 缺陷 | 证据 | 迁移处置 |
| --- | --- | --- | --- |
| 1 | 29 条流水类只扫最近 ≤1000 条提交，连续/峰值/首末次/日历类失真 | Profile.vue:1538-1565 | 新后端用全历史 `ojdata.submissions` 或日聚合；golden 覆盖活跃用户 |
| 2 | 团队成就 members 的 submitTotal/waTotal 恒 0，little-jail-bro/ququ-chan 恒不解锁 | Profile.vue:1149-1156 | TEAM Reader + OJD 聚合真实成员 AC/WA/提交；验收覆盖 |
| 3 | 全站类快照 hash 不含 nightAcPercentile/siteContexts，server 成就解锁不写快照，解锁率系统性偏低 | Profile.vue:1183-1200 vs 1101-1168 | reporting 作业统一计算 9 条全站规则并写 unlocks |
| 4 | localStorage 永久解锁覆盖全部 48 条（不只 permanent:true），无版本/审计，换设备丢历史 | Profile.vue:1097-1127 | greenfield 不导入旧 localStorage（ADR-016）；后端表为准，首次上线按全历史补算一次 |
| 5 | AC 率混源：分子=窗口 AC 条数、分母=生涯提交 | v11:460-462 | 统一用 reporting 口径（AC 率 = AC 提交/总提交，窗口与全期分列）；成就阈值按新口径重算并 golden |
| 6 | 全站 SQL 无 status/role/is_test 过滤；解锁率分母=访问过个人页的快照数；global-snapshot 登录即可读全区 userId | http.go:246-254 | 资格统一用 08 §1（ACTIVE/deleted_at NULL/非教师/非测试号）；全局接口按角色返回，禁止泄露全站 userId |

## 6. 后端字段与口径决策

1. `ojdata.achievement_unlocks` 增列：`rule_version int`、`progress int`、`source text`（ALGO/ADMIN/BACKFILL）、`computed_at timestamptz`；`context jsonb` 存中间量（百分位/排名/窗口）。仍为同一张表，表数不变。
2. `iam.users` 增列 `password_change_count int NOT NULL DEFAULT 0`（健忘症 #48）；改密用例 +1。
3. 全站分布不落表：每个 reporting 周期从 iam/org/team/ojdata 计算（ADR-019 白名单），写 unlocks；需要调试时可临时导出 JSON，不建长期缓存表。
4. 隐藏成就 API：未解锁不返回条件/描述；已解锁返回名称+描述+解锁时间；非隐藏返回进度。前端只存展示元数据。
5. 旧 localStorage 不导入；如需展示“历史解锁”，由后端按全历史重算后补录（source=BACKFILL）。

## 7. 产品决策（默认）

1. 48 条全部保留；团队 3 条修数据后保留；amnesia 保留并补 `password_change_count`。
2. 百分位最小样本量按 §0；样本不足时规则不产出，不伪造。
3. 隐藏成就按 §6-4 暴露；不做“前端永久解锁”。
4. 成就不做运营后台（本期）；下一期可加“手动授予/撤销”但不改表（source/ADMIN）。

## 8. 验收

1. 48 条规则正例/反例/阈值 ±1；目录隐藏 13 条（前端包内按 14 条呈现，见 §4-6）；团队 3 条；全站 9 条。
2. 时区边界（Asia/Shanghai 周边界、00:00/04:00/05:00 边界、跨年 1 月 1 日 00:00-01:00）。
3. 力扣：生涯总量可含汇总；时间窗/连续/日聚合排除力扣采样。
4. 百分位契约：严格小于、最小 n、样本不足不产出；不得出现 (n-1)/n=100%。
5. 解锁幂等；可重算（同一 fixture 两次结果一致）；删号清理 achievement_unlocks。
6. 无 localStorage 永久解锁；前端不 import 任何阈值；hidden 未解锁不泄露条件。
7. 性能：500 用户/20 万提交下成就作业 ≤60s；单用户查询走 unlocks 表不现算全站。

## 9. 待核实

- 旧实现的 `hiddenDescription`、稀有度/颜色只是展示元数据，不参与规则；迁移时原样保留即可。
- 部分全站指标旧后端已有 `achievement/global-snapshot`；新 reporting 作业需覆盖：全站提交/AC 率百分位、中位数、日 WA/提交第一、今日提交第一/AC 率前 1%、夜间 AC 百分位、错峰百分位、唯一 AC 分钟。
- 成就解锁是否“补发历史”待定：建议首次上线按全历史计算一次并补录，不写前端。
