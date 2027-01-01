# Golden 期望值推导（W3b-07）

> 本目录的 JSON **不是**跑一遍接口保存的输出，而是按固定 seed 手算的期望值。
> **禁止用 `-update` 自签**：期望值来自下面的逐条推导与 08 §1/§3.3 的口径，
> 改动前先按本文件重算，再对照变异自检（§9）说明这条期望确实会红。
> 运行方式见 ../README.md；种子数据在 ../fixture_test.go 与
> internal/ojdata/app/w3b07_achievement_golden_test.go。

固定时钟：**2026-12-08 12:00:00 +08:00（周二）**。因此本周 = 2026-12-07 00:00（周一）
至 now；今日 = 2026-12-08 00:00 至 now；本月 = 12-01 00:00；本年 = 2026-01-01 00:00。
所有期望 JSON 里的时间戳都规范化为 UTC（测试会把实际响应里的时间戳统一转 UTC 再比较，
+08:00 与 Z 表示同一瞬间）。

口径底座（ADR-029 / 08 §1）：库里只存事实，三数全部由视图现算。

- `ojdata.submissions`：五个有流水的平台（CF/AT/NC/洛谷/QOJ）的提交事实；
- `ojdata.platform_snapshots`：力扣官方汇总的追加型快照，视图取各列 `max`；
- `v_platform_totals`：逐平台 `solved`（distinct AC 题）/ `ac_submits`（AC 行数）/
  `submits`（全部行数）；力扣行再按 `greatest` 夹取保证 `solved <= ac_submits <= submits`；
- `v_solved_problems`：逐题最早 AC（任务判定/成就/导出用）；
- `bound` 由 OJI 的有效绑定规则判定，**不是**「有没有汇总行」：SERVER 渠道（CF/NC/LEETCODE）有 `oj.platform_accounts` 行即绑定；PLUGIN 渠道（AT/洛谷/QOJ）必须有 ACTIVE、未撤销、未过期的 `oj.plugin_authorizations`（scope `oj.sync`）才算，历史账号行只展示不产生 bound。

## 1. 用户与数据（fixture_test.go）

| 用户 | 角色/状态 | 班级 | 团队 | 已解决题数(CAREER) | 本周已解决 | 说明 |
| --- | --- | --- | --- | --- | --- | --- |
| alice | STUDENT/ACTIVE | c1 软件工程2401 | Alpha | 21 | 4 | 主样本：9 道非力扣 distinct AC + 力扣快照 total_ac=12 |
| bob | STUDENT/ACTIVE | c1 | Alpha | 19 | 1 | 18 道历史 AC（b-p-01..18）+ 1845-A |
| carol | STUDENT/ACTIVE | c2 计算机2402 | Gamma(队长) | 0 | 0 | 零贡献仍上榜 |
| dave | STUDENT/ACTIVE | c2 | Beta(队长) | 5 | 0 | 只有力扣快照 total_ac=5（ac_submits=3 被夹到 5） |
| erin | ASSISTANT/ACTIVE | c2 | Beta | 2 | 2 | 助教属于榜单资格 |
| frank | TEACHER/ACTIVE | c1 | — | 100 | 0 | 教师必须被排除（否则 class c1 合计会变成 140） |
| gina | STUDENT/is_test | c1 | — | 50 | 0 | 测试号必须被排除 |
| hank | STUDENT/LEFT | c1 | — | 30 | 0 | 非 ACTIVE 必须被排除 |
| ivan | 已删除(deleted_at) | c1 | — | 10 | 0 | 软删必须被排除 |
| judy | ADMIN/ACTIVE | c2 | Gamma | 5 | 0 | 管理员参与榜单；5 条历史 AC 落在 2025-06 |

alice 的原始事实（Asia/Shanghai）：

| 提交 | 题 | 结果 | 时间 | 说明 |
| --- | --- | --- | --- | --- |
| a01 | cf-p1 | AC | 2026-12-06 23:59:59 | 周起点前 1 秒：只进生涯/月/年 |
| a02 | cf-p2 | AC | 2026-12-07 00:00:00 | 周起点正点：进本周 |
| a03 | cf-p3 | AC | 2026-12-07 23:59:59 | 周一最后一秒：进本周 |
| a04 | cf-p4 | AC | 2026-12-08 00:00:00 | 今日起点正点：进今日 |
| a05 | cf-p5 | AC | 2026-12-08 11:30:00 | 今日 |
| a06 | cf-p2 | WA | 2026-12-08 11:00:00 | 同一题重复提交，AC 去重后仍算 1 题 |
| a07 | cf-p6 | WA | 2026-12-08 11:45:00 | 最后提交时间 |
| a08/a09 | cf-1845-A/B | AC | 2026-11-20 | 比赛 1845 站内榜 |
| a10 | cf-1845-C | WA | 2026-11-20 | 站内榜问题列 AC=0 |
| a11 | at-p1 | AC | 2026-11-01 | AtCoder |
| a12 | nc-p1 | AC | 2026-11-02 | NowCoder |

力扣只有快照：`platform_snapshots(user=alice, LEETCODE) = (total_ac=12, ac_submits=12,
total_submits=30)`，视图夹取后仍是 12/12/30。**没有力扣流水、也没有力扣日汇总表**。
按 08 §1：CAREER 已解决题数 = 9（非力扣 distinct AC）+ 12（力扣 acTotal）= **21**。

Alice 的平台账号行（`oj.platform_accounts`）：CF/AT/NC/LEETCODE；其中 AT 的历史账号行不单独产生绑定，另有一条 ACTIVE、未撤销、未过期、scope `oj.sync` 的 ATCODER `oj.plugin_authorizations` 作为插件有效绑定。Dave = LEETCODE 账号。
有效绑定：alice = CF/AT/NC/LEETCODE；dave = LEETCODE。洛谷/QOJ 未绑定，因此分平台三数为 null（不是 0）。

「bob 的 18 条历史 AC」与 judy/frank/gina/hank/ivan 的历史行都写成 2025-06 的
**提交流水**（不是已删除的 solved 表行）：日期早于 365 天班级序列（2025-12-09 起）
且不在任何 2026 窗口内，所以只影响生涯口径，窗口与班级日序列仍可手算。
bob 的 b-p-01 有两条 AC 行（b01 今日 + 历史），因此 bob 的 solved=19 < ac_submits=20。

## 2. 个人统计（statistics_*.json）

三数均为**该周期**的值：CAREER 读 `v_platform_totals` 求和（含力扣）；窗口读窗口内
的 submission 行（力扣无流水、不参与）。

| 指标 | 公式 | career | week | today | month | year |
| --- | --- | --- | --- | --- | --- | --- |
| solved_problems | 窗口内 distinct(platform,problem) AC；CAREER 用视图 | 21 | a02,a03,a04,a05=4 | a04,a05=2 | a01..a05 的 p1..p5=5 | p1..p5 + 1845-A/B + at-p1 + nc-p1 = 9 |
| ac_submits | AC 提交行数；CAREER 含力扣 ac_submits=12 | 9+12=21 | 4 | 2 | 5 | 9 |
| submits | 全部提交行数；CAREER 含力扣 total_submits=30 | 12+30=42 | a02..a07=6 | a04..a07=4 | a01..a07=7 | a01..a12=12 |
| active_days | 窗口内有提交的上海自然日数 | 11-01/02/20、12-06/07/08 = 6 | 12-07、12-08 = 2 | 1 | 12-06/07/08 = 3 | 同 career = 6 |
| last_submit_at | 全历史最后一条 | a07 = 2026-12-08T03:45Z | 同左 | 同左 | 同左 | 同左 |

逐周期推导：

- CAREER：非力扣 AC 题 = cf-p1..p5、cf-1845-A/B、at-p1、nc-p1 = 9；AC 行同样是 9
  （没有重复 AC）；全部行 = 12。加力扣 12/12/30 → **21 / 21 / 42**。
- TODAY（12-08 00:00 起）：行 a04（正点）、a05、a06、a07 = 4；AC 行 a04、a05 = 2；
  distinct 题 cf-p4、cf-p5 = 2 → **2 / 2 / 4**。
- WEEK（12-07 00:00 起）：行 a02..a07 = 6；AC 行 a02..a05 = 4；distinct p2..p5 = 4
  → **4 / 4 / 6**。
- MONTH（12-01 00:00 起）：行 a01..a07 = 7；AC 行 a01..a05 = 5；distinct p1..p5 = 5
  → **5 / 5 / 7**。
- YEAR（2026-01-01 起）：行 a01..a12 = 12；AC 行 9；distinct 9 → **9 / 9 / 12**。

保序自检：五期都满足 `solved_problems <= ac_submits <= submits`，CAREER 的
21 <= 21 <= 42 也把「力扣只有汇总」这一幂等事实包含在内——不存在「已解决 > 提交」。

`period_ac_rate` / `career_ac` / `period_ac` / `period_submits` 已按 ADR-029 删除，
不再出现在契约与 golden 里；通过率整条链路不做。

## 3. 热力图（heatmap_submit.json / heatmap_ac.json，2026-12-01..12-08）

热力图只读 `ojdata.submissions`（力扣没有流水，日汇总表已删除）。

SUBMIT（行数）：
- 12-01：0（**旧期望的 5 来自已删除的力扣日汇总**）；12-06：a01=1；12-07：a02+a03=2；
  12-08：a04..a07=4；合计 7。其余日 0。AC 字段在 SUBMIT 模式为 null（不是 0）。

AC（distinct 题目）：
- 12-06：p1=1；12-07：p2,p3=2；12-08：p4,p5=2；合计 5。数值不变（力扣本来就不参与）。

## 4. 分平台（platforms.json）

顺序 = ojcatalog.Codes()：CF / AT / NC / Luogu / QOJ / LeetCode。
字段是 `solved` / `ac_submits` / `submits`（三数）与 `observed_at`（只有快照平台有值），
快照平台另有 24h 增量三元组 `previous_observed_at` / `previous_solved` / `delta_24h`。

- CF 7/7/10（七道题全 AC 一次、共 10 行）；AT 1/1/1；NC 1/1/1。
- `bound` 来自有效绑定：CF/NC/LEETCODE 由 SERVER 账号行，AT 由 ACTIVE、未撤销、未过期的插件授权；Luogu/QOJ = false → 三数 **null**
  （不是 0，未绑定 ≠ 零贡献）。Alice 的 AT 历史账号行与有效授权同时存在只算一次绑定。
- `observed_at`：只有 LEETCODE 有快照（固定时钟 = 2026-12-08T04:00Z）；其余 null。
- LeetCode 12/12/30，`submit_history_available=false`、`daily_ac_available=false`
  （力扣没有流水与日 AC 明细，用 availability 说明而不是画 0）。
- 24h 增量：alice 的力扣快照有两条——12-06T04:00Z（total_ac=10）与 12-08T04:00Z（total_ac=12）。
  基线 = 最近一次 ≤（固定时钟 − 24h = 12-07T04:00Z）的快照 = 12-06T04:00Z，所以
  `previous_observed_at=2026-12-06T04:00Z`、`previous_solved=10`、`delta_24h=12−10=2`。
  其余平台没有快照，三项一律 **null**（不是 0）；dave 只有一条观测，同理没有基线。
  视图按列取 max，旧快照的 10/10/20 不影响当前三数 12/12/30。

## 5. 班级/团队（class_*.json / team_*.json）

班级 c1 成员 = alice(21/4) + bob(19/1)，教师/测试号/离校/删号全部被过滤：
- member_count=2，total_ac=40，week_ac=5，avg_ac=40/2=20，active_members=2（两人本周都有提交）。
- 365 天序列（2025-12-09..2026-12-08）非零日：
  - 11-01：alice at-p1 → ac=1, active=1
  - 11-02：alice nc-p1 → 1/1
  - 11-20：alice 1845-A/B + bob 1845-A → distinct AC=2，提交人=2
  - 12-06：1/1；12-07：alice p2,p3 → 2 AC / 1 人；12-08：alice p4,p5 + bob b-p-01 → 3 AC / 2 人
  - 2025-06 的历史行不在序列窗口内（序列从 2025-12-09 起），因此不出现。
- 本班团队：队长 alice 的 Alpha；Alpha 合计 = 40，week = 5，avg = 20，members = 2。

班级 c2 = carol(0) + dave(5) + erin(2) + judy(5)：total=12，week=2（erin），avg=12/4=3，
active=1；365 天唯一非零日 12-08：erin 两题 AC → ac=2, active=1（dave 的力扣快照没有
也不会产生日 AC）。
本班团队：Beta（dave 队长）total=7/week=2/avg=3.5；Gamma（carol 队长）total=5/week=0/avg=2.5。

团队 t1/t2/t3 与班级成员行同源，数值见上表；active_members = 本周有提交的成员数
（alice+bob=2；Beta 只有 erin=1；Gamma 0——judy 的提交在 2025-06，不是本周）。
judy 的 `last_submit_at` 因此从 null 变为 2025-06-15T02:00Z（最后一条历史 AC 10:00 +08）。

availability（班级 c1/c2）：365 天序列提供的是**完整的非力扣日 AC**（AC 模式按
distinct(platform,problem_key) 聚合，力扣无日 AC 明细），因此 `ac_detail_available=true`；
力扣以 `excluded_platforms=["LEETCODE"]` 显式声明，不用 0 冒充（08 §1 力扣例外）。

## 6. 排行榜（rank_*.json，按固定时钟生成快照）

GLOBAL CAREER：alice 21、bob 19、dave 5、judy 5、erin 2、carol 0
（dave 与 judy 同为 5，按 user_id ASC 排序：0004 在 0010 前）。
**dave 的 7 是旧口径**（solved 明细行 7 > 力扣汇总 5 时 GREATEST 取明细）；明细表删除后
生涯只能来自快照 total_ac=5。
GLOBAL WEEK（降序，并列按 user_id ASC）：alice 4、erin 2、bob 1、carol/dave/judy 0
（0 分并列顺序 0003/0004/0010）；row 里的 `score` 仍是生涯分。
CLASS c1：alice、bob；CLASS c2：dave、judy、erin、carol；TEAM Alpha：alice、bob。
页面元数据：generated_at = 固定时钟，expires_at = +2min（07 §6 快照 TTL），
self/first/last 由 handler 用 url.Values 排序生成（limit, period, scope），next/prev 为 null
（未满一页）。分页/空页/非法游标在 rankings_test.go 里动态断言，不写入 golden。

`my_rank` 由 golden 调用者身份决定：`principalResolver` 与 `goldenSessions` 都把本次调用
固定为 Alice（eligible 的 ACTIVE STUDENT，班级 c1、团队 Alpha）。逐份推导：

| golden | 调用者在快照里的行 | my_rank |
| --- | --- | --- |
| rank_global_career.json | Alice rank 1（score 21、week_score 4） | 完整 Alice 行（与 items[0] 相同） |
| rank_global_week.json | Alice rank 1（WEEK 按 week_score 排；score 仍是生涯 21） | 完整 Alice 行（与 items[0] 相同） |
| rank_class_c1.json | Alice 是 c1 成员，rank 1 | 完整 Alice 行（与 items[0] 相同） |
| rank_class_c2.json | Alice 不是 c2 成员，快照没有她的行 | null |
| rank_team_alpha.json | Alice 是 Alpha 成员，rank 1 | 完整 Alice 行（与 items[0] 相同） |

完整行就是同一快照里按 `(snapshot_id, user_id)` 点查的 `RankingRow`：rank、user_id、
username、name、role、class/team 及名字、score、week_score、last_submit_at 全部保留，
不是从当前页 items 扫描，也不是只给 `{rank}`。这 5 份 golden 的调用者不包含教师/非成员/
零分学生的 my_rank 变体；这些由 test/api/rankings_my_rank_http_test.go 的 L3 HTTP 用例
和 test/ojd/rankings_test.go 的 fake 用例单独覆盖（教师/非成员显式 null、零分 ACTIVE 学生有行）。
golden 中的 `my_rank` 是按上述调用者身份与 fixture 手算补的，没有跑 `-update` 自签。

## 7. 比赛/赛历（contests_*.json / matrix.json / calendar*.json）

- 比赛列表按 C0（固定时钟快照 12-08 12:00 +08）：未结束桶（含 RUNNING/UPCOMING）按 start_at ASC，
  已结束桶按 start_at DESC：cC(12-08 RUNNING) → cB(12-10 UPCOMING) → cA(12-01 FINISHED)；
  alice 只在 cA 有参与：rank=120、ac_count=2、total_count=6；其余 rank/ac_count 为 null。
- cA 站内榜：题列按 problem_key：1845-A AC=2（alice+bob）、1845-B=1（alice）、1845-C=0（两次 WA 不算 AC）；
  行按 ac_count DESC：alice 2 题 rank1、bob 1 题 rank2；**official_rank_available=false**（本 golden 不接外部源，恒为 false；官方名次由 OJI 单测/集成测试覆盖，见 08 §2.16-3）。
- 赛历 from=12-01 to=12-10 按 C0：未结束桶按 (start_at, platform, external_contest_id) ASC：
  lc-cal-1(12-08 09:00 LC RUNNING)、abc400(12-08 10:00 AT RUNNING，end_at==now 仍非已结束)、
  cal-2(12-09 CF UPCOMING)，然后已结束桶 cal-1(12-01 CF FINISHED)。
  RUNNING 过滤只含 lc-cal-1 与 abc400（08 §2.16-2 闭区间：结束瞬间仍算进行中）。
- 页面链接保留原过滤参数：contests 的 phase 过滤链接带 phase/user_id/limit，
  calendar 的 from/to（及 phase）过滤链接原样带回（时间格式 RFC3339 UTC，%3A 为 query 编码）。

## 8. 成就（achievements.json / achievements_rules.json / achievements_signals.json / achievements_distribution.json）

- achievements.json：alice 的 48 条 API 投影。种子只写 6 条解锁（first-ac/ten-ac/oj-wanderer/
  first-try-soul/night-limited-skin/amnesia），其余为未解锁；13 条 hidden 中 hidden+locked 的
  target/description 必须为 null。target 值来自附录 G 的进度分母，二元徽章为 null。
- achievements.json 的 `progress`：**已解锁项**回读库里的值（只增，见 `ListUnlocks`），
  **未解锁项**由 GET /api/achievements 读时用同一份 `domain.ComputeUser` +
  `achievement.EvaluateAll` 现算（与每小时 Signals 作业同口径）。alice 的现算值（其余为 0）：
  hundred-ac/thousand-ac=21（生涯 21 题）、cross-server=4（4 平台）、rush-wa=1（5 分钟内最多 1 次 WA）、
  hands-off=2 / sus-cannot=1（1 小时内 2 次 WA、连续 WA 最多 1 次）、hands-on=2 / sus-opened=4
  （11-20 20:10/20:40 两连 AC；12-06 起 4 连 AC）、midnight-judge=2（12-07 00:00、12-08 00:00 两次 0 点提交）、
  streak-rehab=1（11-20→12-06 停更 16 天后 AC，二元规则当前为真）、daily-small-burst=2 /
  daily-board-sweep=2（12-08 单日 2 题）、daily-redline=2（12-08 两次 WA）、problem-marathon=4
  （12-08 四条提交）、solo-carry-double-pit=52（成员 21 / 团队 40 = 52%，团队 = alice 21 + bob 19）。
- 「已解锁项只认库值」的判别样本是 **ten-ac**：种子故意写 5（低于阈值 10 的库值），
  而现算「21 题封顶 target 10」得 10 —— 接口给 5 才说明库值优先；回退到现算会变 10。
  `oj-wanderer` 不能当判别样本：它的现算平台数是 4，但 `countResult(4, 3)` 封顶到
  target 3，现算进度同样是 3，与库里的 3 相同（只能验证「不回退」，验证不了「库值优先」）。
- 全站类（`CategorySite`）未解锁时读路径不给进度：`target=null`、`progress=0`——
  分布样本只有每小时作业有，读路径的 0/N 是假分母（附录 G §4-5）；已解锁的全站项
  照常给库里的 progress 与 target。因此 json 里 `volume-king-trainee` /
  `off-peak-master` 的 target 是 null。
- hidden+locked 一律 0 且 target=null，即使规则当前为真（例如 zero-legend 的 00:00 AC）。
- achievements_rules.json：48 条规则 × 正/反/±1 共 103 例，直接喂 achievement.Signals，
  期望 unlocked/progress 手算自附录 G 阈值（例如 rush-wa 9→false/9、10→true/10；
  amnesia 10→false/10、11→true/11；team 规则恰好 70%）。
- achievements_signals.json：真实 PG 历史 → Signals 的全量期望（原部分期望已收口）。
  sig-a 的 adversarial 历史覆盖：周/日/时区边界、5m/1h/30m 滑窗、WA→AC 120 天、
  7 天 AC/30 天提交/3×20 提交、fishing month、100 次凌晨提交、25 AC 单日。
  旧实现缺陷（SubmitAt4、TotalCE、WRONG_ANSWER 未归一、totalWA/totalCE 未累计等）
  已修复，原 knownGaps 已并入 expect 并在 internal/ojdata/app/w3b07_achievement_golden_test.go
  逐字段断言（不再 skip），缺陷背景见 .tmp/w3/GOLDEN-REPORT.md。逐值推导：
  SubmitAt4=true（2026-11-01 04:30 有一条提交，G#14 只要求 04:00–05:00 有提交）；
  TotalCE=10（2026-11-21 的 10 条 COMPILE_ERROR）；MaxWAIn5m=15（11-04 的 15 连败在 5 分钟内）；
  **MaxWAIn1h=35**（2026-09-10 10:00–10:34 每分钟 1 条 WRONG_ANSWER，任一 1h 窗口含 35 条；
  旧值 31 只按 06-01 的两分钟一条凌晨批次手算，漏了这段 35 连发，已更正）；
  MaxDailyWA=100（2026-06-01 单日 100 条凌晨 WRONG_ANSWER）；HadWA10ThenAC / HadWA7ThenAC
  来自 p-rush / p-last；WAtoACOver24h/30d/100d 来自 p-old 2025-11-01 WA → 2026-03-01 AC。
- achievements_distribution.json：101 个有效用户的受控分布（提交数 0..100、AC 率只在 u000
  为 100、夜间 AC 只在 u100、u100 只在 03:00 提交、u099 全站单日 WA 最大、u098 今日提交最大），
  手算严格小于百分位，覆盖 night≥90/off-peak≥95/today-lucky≥99 的 11/21/101 最小样本。

## 9. 变异自检（禁止 -update 自签）

本批期望值全部按上文手算，没有跑 -update 生成。为证明这些期望真的会红，分两组做变异自检。

### 9.1 本机实际执行过（改一处 → 断言红 → 还原）

1. platforms.json 的 CF solved 7→8：TestGoldenPlatformsSumToCareer 立即报
   「CODEFORCES 分平台三数倒挂：8/7/10」，因为分平台合计必须等于生涯三数。
2. class_c2.json 的 total_ac 12→14：TestGoldenRankingsAgreeWithStatistics 报
   「班级 c2 汇总 14/2 != 成员求和 12/2」。
3. 契约负例（test/contract/statistics_contract_test.go 本身就是变异）：响应缺 ac_submits、
   带 career_ac、submits 写成字符串、平台行缺 bound、带 total_ac/total_submits —— 五种都被
   schema 拒绝。

两次 JSON 变异还原后重跑恢复绿色（derivation_test.go 与契约用例都不需要 PG）。

### 9.2 CI 上由 L3 用例钉住（本机无 PostgreSQL，写好后在 PR 档 skip）

test/integration/qa_stats_facts_views_test.go 直接读视图，逐条对应：

- 快照追加一条 0 观测不回退（TestStatsFactsOnlySnapshotZeroDoesNotRegress）；
- 重复页 / 重放不翻倍（TestStatsFactsOnlyReplayIsIdempotent）；
- 同题多次 AC 只算 1 题（同上，以及 TestStatsFactsOnlySolvedViewTakesEarliestAC 的
  first_ac_at = 最早 AC）；
- 解绑清掉事实后视图无行（TestStatsFactsOnlyLuoguFlowOnly 尾部）；
- 力扣快照夹取（total_ac=5 / ac_submits=7 / total_submits=3 → 5/7/7）。

fixture 侧也留了一个能在 golden 里看到的去重样本：bob 的 b-p-01 有两条 AC 行
（2025-06 历史 + 12-08 今日），因此 bob 生涯 solved=19 < ac_submits=20；
如果视图按行数算 solved，bob 会变 20，榜单/班级/团队的全部期望都会跟着错。
