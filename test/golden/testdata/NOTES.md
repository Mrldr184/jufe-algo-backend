# Golden 期望值推导（W3b-07）

> 本目录的 JSON **不是**跑一遍接口保存的输出，而是按固定 seed 手算的期望值。
> 运行方式见 ../README.md；种子数据在 ../fixture_test.go 与
> internal/ojdata/app/w3b07_achievement_golden_test.go。

固定时钟：**2026-12-08 12:00:00 +08:00（周二）**。因此本周 = 2026-12-07 00:00（周一）
至 now；今日 = 2026-12-08 00:00 至 now。所有期望 JSON 里的时间戳都规范化为 UTC
（测试会把实际响应里的时间戳统一转 UTC 再比较，+08:00 与 Z 表示同一瞬间）。

## 1. 用户与数据（fixture_test.go）

| 用户 | 角色/状态 | 班级 | 团队 | 生涯 AC | 本周 AC | 说明 |
| --- | --- | --- | --- | --- | --- | --- |
| alice | STUDENT/ACTIVE | c1 软件工程2401 | Alpha | 21 | 4 | 主样本：9 道非力扣 solved + 力扣 GREATEST(12,2)=12 |
| bob | STUDENT/ACTIVE | c1 | Alpha | 19 | 1 | 19 道 CF solved；与 alice 同班同队 |
| carol | STUDENT/ACTIVE | c2 计算机2402 | Gamma(队长) | 0 | 0 | 零贡献仍上榜 |
| dave | STUDENT/ACTIVE | c2 | Beta(队长) | 7 | 0 | 只有力扣：solved 行 7 > 汇总 5 → GREATEST 取 7 |
| erin | ASSISTANT/ACTIVE | c2 | Beta | 2 | 2 | 助教属于榜单资格 |
| frank | TEACHER/ACTIVE | c1 | — | 100 | 0 | 教师必须被排除（否则 class c1 合计会变成 140） |
| gina | STUDENT/is_test | c1 | — | 50 | 0 | 测试号必须被排除 |
| hank | STUDENT/LEFT | c1 | — | 30 | 0 | 非 ACTIVE 必须被排除 |
| ivan | 已删除(deleted_at) | c1 | — | 10 | 0 | 软删必须被排除 |
| judy | ADMIN/ACTIVE | c2 | Gamma | 5 | 0 | 管理员参与榜单 |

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

力扣只有汇总行：platform_stats = (LEETCODE, total_ac=12, total_submits=30, ac_submits=12)，
另有 2 条力扣 solved 明细；按 08 §1 生涯 AC = 9 + GREATEST(12,2) = **21**。

## 2. 个人统计（statistics_*.json）

| 指标 | 公式 | career | week | today | month | year |
| --- | --- | --- | --- | --- | --- | --- |
| career_ac | 9 + GREATEST(12,2) | 21 | 21 | 21 | 21 | 21 |
| period_ac | 窗口内 distinct(platform,problem) AC，排除力扣 | 21（=career） | a02,a03,a04,a05=4 | a04,a05=2 | a01..a05 的 p1..p5=5 | p1..p5 + 1845-A/B + at-p1 + nc-p1 = 9 |
| period_submits | 窗口内提交流水 + 力扣平台日汇总 | 平台汇总 10+1+1+30=42 | 6 条流水 + 12-08 力扣日汇总 3 = 9 | 4 条流水 + 3 = 7 | 7 条流水 + 12-01(5)+12-08(3)=15 | 12 条流水 + 8 = 20 |
| period_ac_rate | 窗口内 AC **提交行数**（排除力扣）÷ 同窗口**提交行数**（排除力扣） | 9/12 = 0.75 | 4/6 = 0.6666666666666666 | 2/4 = 0.5 | 5/7 = 0.7142857142857143 | 9/12 = 0.75 |
| active_days | 窗口内有提交的上海自然日数 | 11-01/02/20、12-06/07/08 = 6 | 12-07、12-08 = 2 | 1 | 12-06/07/08 = 3 | 11-01/02/20、12-06/07/08 = 6 |
| solved_problems | solved 明细行数（含力扣 2 行） | 11 | 11 | 11 | 11 | 11 |
| last_submit_at | 全历史最后一条 | a07 = 2026-12-08T03:45Z | 同左 | 同左 | 同左 | 同左 |

period_ac_rate 是**提交级**比率（08 §1）：分子 = 窗口内 verdict=AC 的提交行数（排除力扣），
分母 = 同窗口提交行数（同样排除力扣，**不是** period_submits——后者含力扣平台日汇总会把率算低）。
alice 的窗口提交行数：今日 4（a04..a07）、本周 6（a02..a07）、本月 7（a01..a07）、生涯/本年 12（a01..a12）。
**不能用 period_ac 当分子**——period_ac 是 distinct 题目数，与提交数不同量纲。分母为 0 时返回 null
（本 fixture 的用户都有提交，该分支由 internal/ojdata/app 的 AC 率集成测试覆盖）。
CAREER 与 YEAR 在本 fixture 上同为 0.75 是巧合（Alice 的 12 条提交全部落在 2026 年）；
CAREER 的窗口是 [零值, now) 全历史，不是复制 YEAR 的期望值。

career 的 active_days=6 按 08 §1「窗口内有提交的上海自然日数」手算：CAREER 窗口 = 全历史，
alice 的 6 个提交日 11-01、11-02、11-20、12-06、12-07、12-08 各算一天。力扣只有平台日汇总
（12-01/12-08）且无提交流水，按既有口径不进入 active_days，因此 12-01 不计。
（旧期望 0 是「CAREER 不填该字段」的 known-gap，不是口径；GOLDEN-REPORT D9 已修复。）

## 3. 热力图（heatmap_submit.json / heatmap_ac.json，2026-12-01..12-08）

SUBMIT（流水 + 力扣日汇总）：
- 12-01：力扣日汇总 5；12-06：a01=1；12-07：a02+a03=2；12-08：a04..a07=4 + 力扣 3 = 7；合计 15。
- 其余日 0。AC 字段在 SUBMIT 模式为 null（不是 0）。

AC（只算完整流水平台，distinct 题目）：
- 12-06：p1=1；12-07：p2,p3=2；12-08：p4,p5=2；合计 5。
- 力扣日汇总**不进入** AC 模式（12-01 为 0，证明没有拿汇总冒充日 AC）。

## 4. 分平台（platforms.json）

顺序 = ojkit.Platforms()：CF / AT / NC / Luogu / QOJ / LeetCode。
- CF 7/10/7，AT 1/1/1，NC 1/1/1（total_ac/total_submits/ac_submits）；
- Luogu/QOJ 未绑定 → bound=false，数值 null；
- LeetCode 12/30/12，bound=true，但 submit_history_available=false、daily_ac_available=false；
- updated_at = 固定时钟（固定 fixture 写入的 now）。

## 5. 班级/团队（class_*.json / team_*.json）

班级 c1 成员 = alice(21/4) + bob(19/1)，教师/测试号/离校/删号全部被过滤：
- member_count=2，total_ac=40，week_ac=5，avg_ac=40/2=20，active_members=2（两人本周都有提交）。
- 365 天序列（2025-12-09..2026-12-08）非零日：
  - 11-01：alice at-p1 → ac=1, active=1
  - 11-02：alice nc-p1 → 1/1
  - 11-20：alice 1845-A/B + bob 1845-A → distinct AC=2，提交人=2
  - 12-06：1/1；12-07：alice p2,p3 → 2 AC / 1 人；12-08：alice p4,p5 + bob b-p-01 → 3 AC / 2 人
- 本班团队：队长 alice 的 Alpha；Alpha 合计 = 40，week = 5，avg = 20，members = 2。

班级 c2 = carol(0) + dave(7) + erin(2) + judy(5)：total=14，week=2（erin），avg=3.5，
active=1；365 天唯一非零日 12-08：erin 两题 AC → ac=2, active=1（dave 的力扣日 AC 排除）。
本班团队：Beta（dave 队长）total=9/week=2/avg=4.5；Gamma（carol 队长）total=5/week=0/avg=2.5。

团队 t1/t2/t3 与班级成员行同源，数值见上表；active_members = 本周有提交的成员数
（alice+bob=2；Beta 只有 erin=1；Gamma 0）。

availability（班级 c1/c2）：365 天序列提供的是**完整的非力扣日 AC**（AC 模式按
distinct(platform,problem_key) 聚合，力扣无日 AC 明细），因此 `ac_detail_available=true`；
力扣以 `excluded_platforms=["LEETCODE"]` 显式声明，不用 0 冒充（08 §1 力扣例外；GOLDEN-REPORT D8）。
旧期望 `false` 是把 known-gap 写进了期望，语义上与随响应返回的完整序列自相矛盾。

## 6. 排行榜（rank_*.json，按固定时钟生成快照）

GLOBAL CAREER：alice 21、bob 19、dave 7、judy 5、erin 2、carol 0。
GLOBAL WEEK（降序，并列按 user_id ASC）：alice 4、erin 2、bob 1、carol/dave/judy 0
（0 分并列顺序 0003/0004/0010）。
CLASS c1：alice、bob；CLASS c2：dave、judy、erin、carol；TEAM Alpha：alice、bob。
页面元数据：generated_at = 固定时钟，expires_at = +2min（07 §6 快照 TTL），
self/first/last 由 handler 用 url.Values 排序生成（limit, period, scope），next/prev 为 null
（未满一页）。分页/空页/非法游标在 rankings_test.go 里动态断言，不写入 golden。

## 7. 比赛/赛历（contests_*.json / matrix.json / calendar*.json）

- 比赛列表按 start_at DESC：cB(12-10 UPCOMING) → cC(12-08 RUNNING) → cA(12-01 FINISHED)；
  alice 只在 cA 有参与：rank=120、ac_count=2、total_count=6；其余 rank/ac_count 为 null。
- cA 站内榜：题列按 problem_key：1845-A AC=2（alice+bob）、1845-B=1（alice）、1845-C=0（两次 WA 不算 AC）；
  行按 ac_count DESC：alice 2 题 rank1、bob 1 题 rank2；**official_rank_available=false**（本 golden 不接外部源，恒为 false；官方名次由 OJI 单测/集成测试覆盖，见 08 §2.16-3）。
- 赛历 from=12-01 to=12-10：按 start_at ASC：cal-1(12-01 CF FINISHED)、lc-cal-1(12-08 09:00 LC)、
  abc400(12-08 10:00 AT，end_at==now)、cal-2(12-09 CF UPCOMING)；RUNNING 过滤包含 end_at==now 的两条
  （08 §2.16-2 闭区间：结束瞬间仍算进行中）。

## 8. 成就（achievements.json / achievements_rules.json / achievements_signals.json / achievements_distribution.json）

- achievements.json：alice 的 48 条 API 投影。种子只写 6 条解锁（first-ac/ten-ac/oj-wanderer/
  first-try-soul/night-limited-skin/amnesia），其余为未解锁；13 条 hidden 中 hidden+locked 的
  target/description 必须为 null。target 值来自附录 G 的进度分母，二元徽章为 null。
- achievements_rules.json：48 条规则 × 正/反/±1 共 103 例，直接喂 achievement.Signals，
  期望 unlocked/progress 手算自附录 G 阈值（例如 rush-wa 9→false/9、10→true/10；
  amnesia 10→false/10、11→true/11；team 规则恰好 70%）。
- achievements_signals.json：真实 PG 历史 → Signals 的部分期望（只列已核对字段）。
  sig-a 的 adversarial 历史覆盖：周/日/时区边界、5m/1h/30m 滑窗、WA→AC 120 天、
  7 天 AC/30 天提交/3×20 提交、fishing month、100 次凌晨提交、25 AC 单日。
  knownGaps 记录旧实现填不出的字段（SubmitAt4、TotalCE、WRONG_ANSWER 未归一、
  totalWA/totalCE 未累计等）；修复后由 internal/ojdata/app/w3_signals_fix_integration_test.go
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
