# ADR-029 · ojdata 读模型用视图取代派生表

> 状态：Accepted　日期：2026-12-11

## 背景

- 个人统计页出现「已解决 295 > 提交 239」：已解决读派生表 `ojdata.solved_problems`（含插件写入的洛谷行），提交读派生表 `ojdata.platform_stats`（只由服务端抓取路径维护）。同一个事实存了两份、各有各的写入口，插件平台写事实不写派生表，两个数字就对不上。
- 巡检 SQL、重建命令、CHECK 约束都建立在「副本存在」的前提上，只能提高发现概率，不能消除偏差；继续给派生表补刷新入口，等于把「每新增一条写路径都要记得刷」变成长期负债。
- ADR-019 决定第 1 条写「不建 v_* 只读视图」，后果第 1 条写「不新增视图、不新增迁移」，`migrations/README` §7 又把它转写为仓库纪律「不建视图（ADR-019）」。本次要在 `ojdata` 内用视图承载三数，按字面与 ADR-019 冲突，因此按仓库规则由新 ADR 收窄，而不是在旧 ADR 下临时加。

## 选项

1. **派生表 + 刷新（现状）**：写侧维护 `platform_stats` / `solved_problems`，再补刷新作业、巡检 SQL、CHECK 约束。两份数据仍有两个写入口，每新增一条写路径都要补一次刷新，平台越多回归面越大。
2. **视图现算（选定）**：只存事实——`ojdata.submissions` 流水 + `ojdata.platform_snapshots` 官方快照；三数由 `ojdata.v_platform_totals` / `ojdata.v_solved_problems` 读时聚合。没有副本，就没有「对不上账」这个状态。
3. **物化视图**：读时代价换成刷新调度与一致性窗口；当前量级（500 用户 / 20 万提交，04 §8）单次聚合在性能预算内，暂不需要。

## 决定

1. **取代 ADR-019 决定第 1 条**（「不建 v_* 只读视图」）：该条收窄为「不建跨域只读视图」。ADR-019 其余内容（跨域读白名单、分域 sqlc schema 列表、G1 边界）继续有效；ADR-019 后果第 1 条中的「不新增视图」同样收窄为「不新增跨域视图」。
2. 本域读模型视图允许，条件是：建在 owner 自己的 schema 内（`ojdata.v_*`）、只读本域表、不跨 schema JOIN；跨域读仍走 ADR-019 白名单或对方 `app` Reader，不得借视图绕过。
3. `ojdata` 的读模型只用视图：`v_platform_totals`（逐平台三数 `solved` / `ac_submits` / `submits`）与 `v_solved_problems`（逐题最早 AC）。**禁止增量汇总表**——包括「汇总表 + 刷新作业」与三数字段缓存，展示数值只能由视图现算。排行榜 60s 快照（ADR-012）是整份生成、可丢弃重建的读模型，不属于本条的增量汇总表。
4. 力扣无流水：官方汇总写入快照 `ojdata.platform_snapshots`——不同 `observed_at` 追加，同一 `observed_at` 逐列 `GREATEST` 合并（单调不减）；视图逐 `(user_id, platform)` 取各列 max 后夹取，保证 `solved <= ac_submits <= submits`；写 0、降级、抖动都不回退已展示的数值。
5. 读时聚合变慢时，**唯一允许的物化方式是物化视图整份刷新**（`REFRESH MATERIALIZED VIEW CONCURRENTLY`），永远不做增量累加；需要时另立 ADR。

## 后果

- 迁移 `00005_stats_facts_only`：删 `platform_stats` / `solved_problems` / `platform_daily_stats`，建 `platform_snapshots` 与两个视图；`db/schema/ojdata.sql` 快照同步（pg_dump 含视图）。
- 三数读路径：CAREER 对 `v_platform_totals` 一次 `SUM`；窗口数 `submissions` 流水；榜单一次聚合、多个快照复用。读时代价随提交量增长，按 04 §8 的预算口径留余量。
- 力扣三数取自快照 max 后夹取：降级、抖动、写 0 都不会让三数倒挂或回退；窗口、热力图、最近提交、榜单 WEEK 不含力扣（08 §1）。
- 没有 PostgreSQL 的环境（本地 Windows）验证不了视图：视图行为由真 PG 的 L3 集成测试与 golden 覆盖，`JUFE_TEST_POSTGRES_DSN` 未设时 skip，skip 不等于通过（04 §4）。
- 跨域视图禁令不变：`iam` / `org` / `team` 仍不建 `v_*`；OJD 读模型作业的跨域直读仍按 ADR-019 白名单，不因本 ADR 放宽。
- 07 §3.6 的 `ojdata` 表清单按现状描述：事实表 + 快照表 + 两个只读视图。
