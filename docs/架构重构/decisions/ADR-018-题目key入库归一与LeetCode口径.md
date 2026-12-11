# ADR-018 · 题目 key 入库归一 + LeetCode 口径

> 状态：Accepted　日期：2026-12-07
> 取代：Superseded（部分：决定 2 的力扣生涯 AC 复合算法、决定 3 的力扣写路径）by [ADR-029](./ADR-029-ojdata读模型用视图取代派生表.md)（2026-12-11）；力扣口径以 08 §1 为准

## 背景

- 旧库 CF/牛客的 problem_key 含题名（如 1-A Game），任务判定用逐字节匹配，导致教师手输题号永远判不中；旧代码用两阶段反查补丁。
- 力扣只有汇总+最近采样流水，时间窗 AC 与 count 任务不可信。

## 决定

- 入库即归一：各平台 adapter 在写 ojdata.submissions/solved_problems 前生成 canonical problem_key（CF contestId+index、AtCoder contest+task、NowCoder 数字、洛谷 P/B 编号、QOJ 数字、力扣 slug），题名单独存 problem_name；任务与解析统一使用 canonical key，不做两阶段匹配。
- 力扣口径：career AC 用 GREATEST(platform_stats.total_ac, 明细去重数) 防双计；时间窗 AC（今日/本周/榜单周榜/班级日序列）显式排除力扣；力扣不可作为 problem/count 任务项，只能 manual（由教师确认）。
- 零假行：任何平台都不写合成提交；力扣只写真实明细 + 汇总表。
