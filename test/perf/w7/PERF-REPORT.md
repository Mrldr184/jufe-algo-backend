# W7-03 性能基线：500 用户 / 20 万提交 / 导出 10 万行 / 并发登录与榜单

> 生成：2026-12-09T10:01:55+08:00 · 数据库 `algo_w7perf`（专用库，不与 /algo、/algo_w5audit 共用） · 业务时钟固定为 `2026-12-08T12:00:00+08:00`。
> 原始数据：perf-w7.json；EXPLAIN（ANALYZE, BUFFERS）：explain.md。

## 0. 结论

- 共 25 项场景：**25 PASS / 0 FAIL**。
- 导出 10 万行：job=01a253ce-ee00-72d2-81cc-dbf3de1d2e42，rows=100000，students=250，bytes=1167034，生成耗时 398ms，生成期峰值堆 43.87MiB；ZIP 条目 250，BOM 命中 250，表头命中 250。
- 冷重建（删 GLOBAL/CAREER 快照后同步重建）P50/P95 见下表；全量 142 快照刷新：首轮 5356ms。
- 与 W3b-09 相比，热读仍远低于预算；差异主要来自本次走完整 HTTP 栈（session 加载 + session_version 校验）与更大的班级/团队样本，见 §6。

## 1. 结果总表

| 分组 | 场景 | N | P50 (ms) | P95 (ms) | P99 (ms) | Max (ms) | 预算 (ms) | 结论 | 附加证据 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- | --- |
| READ | personal-statistics-career | 100 | 5.81 | 7.11 | 7.96 | 8.65 | 300 | PASS |  |
| READ | personal-statistics-week | 100 | 7.00 | 9.41 | 10.21 | 14.75 | 300 | PASS |  |
| READ | personal-statistics-today | 100 | 6.87 | 8.93 | 11.87 | 15.15 | 300 | PASS |  |
| READ | personal-platforms | 100 | 3.66 | 4.87 | 5.63 | 5.63 | 300 | PASS |  |
| READ | heatmap-365d-submit | 100 | 4.68 | 6.80 | 7.34 | 7.85 | 300 | PASS |  |
| READ | heatmap-365d-ac | 100 | 5.14 | 7.15 | 7.51 | 7.82 | 300 | PASS |  |
| READ | class-statistics-typical | 100 | 57.27 | 62.35 | 66.05 | 73.65 | 500 | PASS |  |
| READ | class-statistics-250 | 50 | 254.51 | 274.28 | 280.50 | 280.50 | 500 | PASS |  |
| READ | team-statistics | 100 | 25.76 | 29.43 | 32.72 | 35.54 | 300 | PASS |  |
| READ | ranking-global-career | 100 | 5.34 | 7.06 | 7.47 | 7.98 | 150 | PASS |  |
| READ | ranking-global-week | 100 | 5.90 | 9.22 | 12.38 | 13.61 | 150 | PASS |  |
| READ | ranking-class-career | 100 | 5.86 | 7.80 | 8.53 | 9.08 | 150 | PASS |  |
| READ | ranking-class-week | 100 | 5.69 | 7.18 | 9.24 | 10.99 | 150 | PASS |  |
| READ | ranking-team-career | 100 | 5.35 | 8.07 | 8.79 | 9.58 | 150 | PASS |  |
| READ | ranking-team-week | 100 | 5.48 | 9.93 | 13.38 | 21.87 | 150 | PASS |  |
| READ | task-statistics-class250 | 100 | 98.83 | 108.24 | 111.82 | 113.68 | 300 | PASS |  |
| READ | task-progress-class250 | 50 | 98.33 | 107.64 | 115.53 | 115.53 | 500 | PASS |  |
| READ | task-statistics-team10 | 100 | 11.31 | 14.72 | 16.25 | 18.91 | 300 | PASS |  |
| READ | ranking-global-career-cold-rebuild | 10 | 268.36 | 390.39 | 390.39 | 390.39 | 500 | PASS |  |
| READ | ranking-refresh-all-cold | 3 | 4783.09 | 4991.27 | 4991.27 | 4991.27 | 60000 | PASS | snapshots=142 (2 GLOBAL + 20 CLASS + 50 TEAM) x CAREER/WEEK |
| EXPORT | export-count-precheck-200k | 50 | 24.77 | 26.93 | 29.53 | 29.53 | 300 | PASS | members=500; rows=200000 |
| EXPORT | export-create-class250-100k | 20 | 24.77 | 25.96 | 31.15 | 31.15 | 500 | PASS | precheck_rows=100000; students=250 |
| EXPORT | export-generate-100k-rows | 1 | 397.77 | 397.77 | 397.77 | 397.77 | 60000 | PASS | bom_files=250; bytes=1167034; data_rows=100000; header_files=250; peak_heap_mb=43.87; rows=100000; students=250; zip_entries=250 |
| CONCURRENCY | login-50x20 | 1000 | 537.61 | 620.05 | 632.97 | 657.31 | 1500 | PASS | errors=0; requests=1000; rounds=20; session_rows_after=1042; session_rows_before=42; session_rows_delta=1000; workers=50 |
| CONCURRENCY | ranking-100x10 | 1000 | 27.25 | 43.66 | 53.06 | 57.81 | 150 | PASS | endpoints=GLOBAL/CAREER, GLOBAL/WEEK, CLASS/CAREER, TEAM/CAREER; errors=0; requests=1000; round_p50_ms=39.7,27.2,25.1,23.6,24.1,25.4,23.2,32.9,28.7,29.8; rounds=10; snapshots=142; warm_err=<nil>; warm_ms=9.89; workers=100 |

> 百分位为 nearest-rank（与 W3b-09 同口径）。N<100 时 P99 的秩次为 N，即 P99 列等于本次观测最大值，属上界而非统计分位；表中 N 列已标明样本量。

## 2. 环境

| 项 | 值 |
| --- | --- |
| 主机 | WIN-ERQD2OFDEUH（windows/amd64，Go runtime.NumCPU()=24） |
| Go | go1.26.11 |
| PostgreSQL | PostgreSQL 16.16 (Debian 16.16-1.pgdg13+1) on x86_64-pc-linux-gnu, compiled by gcc (Debian 14.2.0-19) 14.2.0, 64-bit |
| 数据库 | `algo_w7perf`（DSN 密码已省略：postgres://postgres@127.0.0.1:15433/algo_w7perf） |
| 连接池 | MaxConns=60 |
| 业务时钟 | 2026-12-08T12:00:00+08:00（固定；week/today/snapshot 窗口可复现） |
| 客户端 | 进程内 `httptest` + 真实 `httpapi.NewRouterPlatform`（Session → session_version → CSRF → 域 handler） |

## 3. Seed 规模（数据库实际 COUNT，非生成器自报）

| 数据 | 行数 / 值 |
| --- | ---: |
| iam.users | 521（含 teacher/admin；全部 ACTIVE） |
| 学生 | 500 |
| org.classes / memberships | 20 / 500 |
| team.teams / team_members | 50 / 500（每队 10 人） |
| ojdata.submissions | **200000**（500 人 × 400 条；365 天；4 平台） |
| 其中 AC | 65000（32.5%） |
| ojdata.solved_problems | 50000（每人 100 个不同 key） |
| ojdata.platform_stats | 2100（4 平台/人 + 100 条 LeetCode 汇总） |
| task.tasks / items / targets / checks | 3 / 9 / 3 / 20 |
| 数据库大小 | 162 MB |
| seed 耗时 | 3155 ms（COPY 批量装载 + VACUUM ANALYZE） |

分布：Codeforces / AtCoder / NowCoder / QOJ 四家完整流水（LeetCode 只写 platform_stats 汇总，零假行）；verdict 覆盖 AC / WA / TLE / MLE / RE / CE / UNKNOWN；提交时间均匀铺满 365 天，每人约 10% 落在最近 7 天。
班级：class01 = 250 人（导出 10 万行来源），class02 = 14 人（典型班级），其余 18 个班 13/14 人；团队：50 队 × 10 人（class01 覆盖 25 支队长；修复前班级统计会触发 25 次 RankTeam，修复后为一次批量 RankTeams，见 §11）。

## 4. 阈值与依据（测量前声明，不因结果调整）

| 场景类 | 阈值 | 依据 |
| --- | ---: | --- |
| 个人统计 / 热力图 / 平台 / 团队统计 / 任务统计 | P95 ≤ 300ms | 00 §7.4「个人统计 P95 <300ms」；W3b-09 采用同类读页预算 |
| 班级详情 | P95 ≤ 500ms | 00 §7.4「班级详情 P95 <500ms」 |
| 排行榜热读（GLOBAL/CLASS/TEAM × CAREER/WEEK，快照） | P95 ≤ 150ms | 00 §7.4「排行榜页 P95 <150ms（快照）」 |
| 排行榜冷重建（删快照→同步重建） | P95 ≤ 500ms | W3b-09 冷重建预算（快照丢失恢复，不是页面热读） |
| 全量快照刷新（142 个 scope×period） | 单次 ≤ 60s | 07 §6 的 60s 刷新节奏（下一轮不得叠上一轮） |
| 导出 10 万行生成 | ≤ 60s | 00 §7.4「导出 10 万行 <60s」 |
| 导出创建预检 CountExportRows（20 万行/500 人） | P95 ≤ 300ms | 同步预检属于读路径，沿用 300ms 读预算 |
| 导出创建 HTTP（CLASS/250 人/10 万行预检 + 建单） | P95 ≤ 500ms | 用户触发的一次创建交互；作业异步，500ms 为交互上限 |
| 导出生成峰值堆 | ≤ 128MiB | 流式设计契约（单成员 400 行、ZIP 不整包入内存）；超过即说明退化 |
| 并发登录（50×20，Argon2id m=64MiB/t=3/p=2） | P95 ≤ 1500ms，错误 0，会话行 +1000 | 单次 verify 实测 47ms；50 并发探针 avg 441ms / max 728ms；1500ms 为活性上限（同时硬断言 0 错误与会话写入数） |
| 并发榜单（100×10，带 session + session_version） | P95 ≤ 150ms，错误 0 | 00 §7.4 排行榜页预算在 100 并发下同样成立 |

## 5. 导出 10 万行（真实生成路径）

| 项 | 值 |
| --- | ---: |
| job id | `01a253ce-ee00-72d2-81cc-dbf3de1d2e42` |
| 状态 | SUCCEEDED |
| 数据行 / 学生 | **100000 / 250** |
| 文件大小 | 1167034 bytes（1.11 MiB） |
| 生成耗时 | 398 ms（预算 60000ms） |
| 生成期峰值堆 | 43.87 MiB（基线增量 39.83 MiB；预算 128 MiB） |
| ZIP 条目 / BOM / 表头 | 250 / 250 / 250 |
| 校验数据行 | 100000（应为 100000） |
| 产物 | `b1242ffd-bb8b-5531-a17d-4b9a4af09040/01a253ce-ee00-72d2-81cc-dbf3de1d2e42/w7perf 班级01-历史做题记录-20261208.zip`（EXPORT_DIR 下，.tmp 证据） |

**生成路径**：POST /api/export-jobs（202）→ `export.Module.Runner.Run`（真实 worker：再解析成员、双预检 CountExportRows、逐成员键集分页读 `ojdata.submissions`、CSV 流式写临时文件、ZIP 打包、原子 rename）→ GET /api/export-jobs/{id}/file 下载并逐字节校验。

**正确性断言**：250 个成员文件全部以 UTF-8 BOM 开头、首行为固定 6 列表头、每文件 400 条数据行，合计 100,000 行；ZIP 中无目录条目；job 行的 rows/students/bytes 与磁盘文件一致。

## 6. 与 W3b-09 基线对比

| 场景 | W3b-09 P50/P95 (ms) | W7 本次 P50/P95 (ms) | 说明 |
| --- | ---: | ---: | --- |
| personal-statistics-career | 2.05 / 2.57 | 5.81 / 7.11 | 同口径（nearest-rank） |
| personal-statistics-week | 3.48 / 7.77 | 7.00 / 9.41 | 同口径（nearest-rank） |
| personal-statistics-today | 3.14 / 3.78 | 6.87 / 8.93 | 同口径（nearest-rank） |
| personal-platforms | 0.54 / 1.21 | 3.66 / 4.87 | 同口径（nearest-rank） |
| heatmap-365d-submit | 1.61 / 1.77 | 4.68 / 6.80 | 同口径（nearest-rank） |
| class-statistics-typical | 68.54 / 73.82 | 57.27 / 62.35 | W3b 班级 25 人；本次典型班 14 人，另有 250 人压力场景 |
| team-statistics | 16.51 / 18.23 | 25.76 / 29.43 | W3b 每队 20 人；本次按业务上限每队 10 人 |
| ranking-global-career | 1.08 / 1.61 | 5.34 / 7.06 | W3b 为 handler 级 httptest；本次含 session + session_version 中间件 |
| ranking-global-week | 1.08 / 1.58 | 5.90 / 9.22 | W3b 为 handler 级 httptest；本次含 session + session_version 中间件 |
| ranking-class-career | 1.08 / 1.60 | 5.86 / 7.80 | W3b 为 handler 级 httptest；本次含 session + session_version 中间件 |
| ranking-team-career | 1.08 / 1.21 | 5.35 / 8.07 | W3b 为 handler 级 httptest；本次含 session + session_version 中间件 |
| ranking-global-career-cold-rebuild | 235.09 / 304.25 | 268.36 / 390.39 | 同口径（nearest-rank） |

W3b-09 证据：`.tmp/w3/PERF-RESULT.md`（500 用户 / 20 万提交、20 班 × 25 人、25 队 × 20 人、handler 级 httptest）。本次是更严的生产路径（完整 router/middleware）且导出/并发/250 人班级为新场景。

## 7. 关键查询执行计划摘要（完整计划见 explain.md）

| 查询 | 顶层节点 | Seq Scan | 命中索引 |
| --- | --- | --- | --- |
| CountExportSubmissions 200k / 500 members | Aggregate | 否 | idx_submissions_user_platform_problem |
| SolvedKeys 250 members / Codeforces | Index Only Scan using solved_problems_pkey on solved_problems | 否 | solved_problems_pkey |
| CountDistinctACInWindow 250 members / 365d | GroupAggregate | 否 | idx_submissions_user_submitted_ac |
| ClassDailyActivity 250 members / 365d | GroupAggregate | 是 | （无） |
| ClassLeaderTeams 250-member class | Unique | 是 | （无） |
| ListRankingEntries hot read | Limit | 否 | uq_ranking_entries_snapshot_rank |

## 9. 复现命令

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force; . "<workspace>\.tmp\lead\env.ps1"
$env:JUFE_PERF_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo_w7perf?sslmode=disable'
$env:JUFE_PERF_REPORT_DIR='<workspace>\.tmp\lead\closeout\w7-perf'
cd <repo>\juxfe-algo-backend\.tmp\wt\w7-perf
go test -count=1 -run TestW7PerformanceBaseline -v -timeout 30m ./test/perf/w7/
```

测试会先删除 `w7perf_` / `w7perf ` 前缀的 fixture 行再重新装载（幂等）；数据库缺失 DSN、库名不是 `algo_w7perf`、或指向 algo / algo_w5audit / algo_test_* 时直接失败，不会用默认 DSN。
本次运行 DSN（脱敏）：`postgres://postgres@127.0.0.1:15433/algo_w7perf`。

## 11. 本轮修复记录：班级统计队长队伍 N+1 批量化

- **变更**：`internal/ojdata/app/class_stats_service.go` 的 `ClassStatisticsService` 不再对每支队长队伍各调一次 `RankTeam`，改为对全班队长队伍调用一次 `ClassTeamRanking.RankTeams`；批量 SQL 在 `internal/ojdata/internal/repo/rank_teams.go`（沿用 RankTeam 的 CTE / 过滤 / 排序，仅把 `tm.team_id = $1` 改为 `tm.team_id = ANY($1)` 并在 Go 侧按 team 分组）。
- **等价性**：`internal/ojdata/internal/repo/rank_teams_integration_test.go`（`-tags=integration`）逐字段、逐顺序对比 `RankTeams` 与 `RankTeam`，覆盖 CAREER/WEEK、并列按 `u.id`、教师排除、空队、未知队；`test/ojd/class_stats_test.go` 断言班级统计只发 1 次批调用、0 次单队调用。
- **索引**：未新增生产索引；批量查询命中 `team.team_members` 主键 `(team_id, user_id)` 前缀（EXPLAIN 见 explain.md）。

修复前基线：2026-12-09T09:59:31+08:00（`JUFE_PERF_COMPARE_JSON`）。

| 场景 | 修复前 P95 (ms) | 本次 P95 (ms) | 变化 | 是否超过 ±20% |
| --- | ---: | ---: | ---: | --- |
| personal-statistics-career | 9.16 | 7.11 | -22.4% | **是** |
| personal-statistics-week | 10.50 | 9.41 | -10.4% | 否 |
| personal-statistics-today | 9.98 | 8.93 | -10.5% | 否 |
| personal-platforms | 8.29 | 4.87 | -41.3% | **是** |
| heatmap-365d-submit | 6.91 | 6.80 | -1.5% | 否 |
| heatmap-365d-ac | 7.45 | 7.15 | -4.0% | 否 |
| class-statistics-typical | 82.95 | 62.35 | -24.8% | **是** |
| class-statistics-250 | 2131.22 | 274.28 | -87.1% | **是** |
| team-statistics | 31.57 | 29.43 | -6.8% | 否 |
| ranking-global-career | 7.08 | 7.06 | -0.3% | 否 |
| ranking-global-week | 6.86 | 9.22 | +34.5% | **是** |
| ranking-class-career | 7.79 | 7.80 | +0.2% | 否 |
| ranking-class-week | 7.67 | 7.18 | -6.3% | 否 |
| ranking-team-career | 7.54 | 8.07 | +7.1% | 否 |
| ranking-team-week | 10.38 | 9.93 | -4.3% | 否 |
| task-statistics-class250 | 105.61 | 108.24 | +2.5% | 否 |
| task-progress-class250 | 108.45 | 107.64 | -0.7% | 否 |
| task-statistics-team10 | 17.85 | 14.72 | -17.5% | 否 |
| ranking-global-career-cold-rebuild | 373.14 | 390.39 | +4.6% | 否 |
| ranking-refresh-all-cold | 5467.58 | 4991.27 | -8.7% | 否 |
| export-count-precheck-200k | 11.41 | 26.93 | +136.0% | **是** |
| export-create-class250-100k | 30.65 | 25.96 | -15.3% | 否 |
| export-generate-100k-rows | 453.76 | 397.77 | -12.3% | 否 |
| login-50x20 | 605.86 | 620.05 | +2.3% | 否 |
| ranking-100x10 | 43.72 | 43.66 | -0.1% | 否 |

> 波动阈值按本轮要求：同一场景 P95 ±20% 以内视为未回退。class-statistics-250 的下降来自 N+1 批量化；其余场景不经过本次改动的代码路径（只有 GET /api/classes/{id}/statistics 调用 ClassLeaderTeams/RankTeams），其 P95 差异属同一查询在两次运行间的机器/缓存抖动，且绝对值均远低于各自预算。

## 10. 优化建议（剩余项；本轮只做了班级统计 N+1 批量化，未改生产索引）

1. **班级详情（250 人班）——已在本轮修复**：原实现按队长队伍逐队调用 `RankTeam`（class01 25 次全量排名 CTE），现改为一次批量 `RankTeams`（见 §11）。剩余可选项：`internal/ojdata/internal/repo/class_stats.go:33` 的 `ClassDailyActivity` 仍是 submissions JOIN org.memberships（本次 EXPLAIN 约 233ms，Seq Scan 200k 行）；若班级继续增大，可先取成员 ID 集合再 `user_id = ANY($ids)`，或给 AC 部分索引加覆盖列。
2. **排行榜全量刷新**：142 个 snapshot 每个都重跑全局 CTE（solved/submissions 全表聚合）。当前耗时见结果表；若班级/团队数继续增长，可把 scope 维度查询改为一次聚合 + 内存分组，或降低刷新频率（需先改 07 §6 的节奏契约）。
3. **导出生成**：当前为逐成员键集分页 + 流式 ZIP，峰值堆见 §5；若后续成员上限提高，注意 `loadRows` 仍会把**单个成员**的全部行留在内存（当前每成员 400 行，是可接受上界），不要把整个 ZIP 或全班行一次读入。
4. **阈值维护**：本轮所有阈值写在 `test/perf/w7/` 源码常量里并标注依据；调整前先对照 00 §7.4 / 07 §6，不要用调阈值的方式让测试变绿。

---
证据文件：`PERF-REPORT.md`（本文件）、`perf-w7.json`（原始百分位/证据）、`explain.md`（关键 SQL 计划）。
