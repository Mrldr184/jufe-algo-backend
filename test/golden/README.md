# test/golden — W3b-07/08 指标 golden 与跨接口一致性

> L3（需要 PostgreSQL）；没有 JUFE_TEST_POSTGRES_DSN 时整体 skip，PR 档不依赖数据库。
> 期望值全部手算，推导见 [testdata/NOTES.md](testdata/NOTES.md)。

## 覆盖矩阵

| 规范条目 | 测试 | 期望数据 |
| --- | --- | --- |
| 08 §1 career/week/today/month/year 三数（CAREER 读视图含力扣、窗口数流水） | TestPersonalStatisticsGolden、TestPersonalStatisticsUnknownPeriodFallsBackToCareer | testdata/statistics_*.json |
| 08 §1 heatmap submit/ac、力扣不进日聚合、availability | TestPersonalHeatmapGolden、TestPersonalHeatmapRangeValidation | testdata/heatmap_*.json |
| 08 §1 platform_period（bound 由绑定判定：未绑定 null、已绑定无数据 0、力扣能力差异、observed_at 只有快照平台） | TestPersonalPlatformsGolden | testdata/platforms.json |
| 08 §1.2 class_detail（汇总/成员/365 天序列/本班团队） | TestClassStatisticsGolden | testdata/class_c1.json、class_c2.json |
| 08 §1.2 team_stats（成员/合计/人均/本周/本周活跃） | TestTeamStatisticsGolden | testdata/team_*.json |
| 08 §2.10 排行榜（GLOBAL/CLASS/TEAM × CAREER/WEEK、并列、稳定性） | TestRankingsGolden、TestRankingsKeysetPagesConcatenate | testdata/rank_*.json |
| 08 §2.10 keyset（空页、非法/过期游标、scope 约束） | TestRankingsBeyondEndIsEmptyPage、TestRankingsInvalidCursorAndScope | 动态断言（不缓存游标） |
| 08 §2.16 比赛列表/phase、比赛站内榜、赛历闭区间与过滤 | TestContestsGolden、TestContestMatrixGolden、TestContestCalendarGolden、TestContestCalendarValidation | testdata/contests*.json、matrix.json、calendar*.json |
| 08 §1.3 成就 API（48 条、隐藏不泄露、种子的 6 条解锁、未解锁项按当前事实现算进度） | TestAchievementsGolden、TestAchievementsHiddenLockedDoNotLeakCondition、TestAchievementsUnlocksMatchSeed、TestAchievementsLockedProgressIsCurrent | testdata/achievements.json |
| W3b-08 profile/rank/class/team 同指标一致；export=N/A | TestCrossInterfaceConsistency（export 子测试 skip 标注 N/A） | 动态断言 |
| 08 §3.3 保序（solved <= ac_submits <= submits） | TestCrossInterfaceConsistency（五期逐条） | 动态断言 |
| 三数 golden 之间的代数关系（分平台合计=生涯、窗口嵌套、榜单=班级/团队、eligibility） | derivation_test.go（无需 PG，直接读 testdata） | testdata（交叉校验） |
| 404/400 problem+json（班级/团队不存在、非法游标、区间） | 各 *_test.go 的错误用例 | 动态断言 |

48 条成就的规则矩阵、真实 PG → Signals、11/21/101 最小样本与解锁幂等放在
internal/ojdata/app/w3b07_achievement_golden_test.go：Go 的 internal 规则不允许
test/** 导入 internal/ojdata/internal/{achievement,domain,repo}，所以那部分与
testdata/achievements_{rules,signals,distribution}.json 放在 app 包旁。

## 运行

    $env:GOCACHE=...; $env:GOTMPDIR=...; $env:TMP=...; $env:TEMP=...
    $env:GOFLAGS='-buildvcs=false'
    $env:JUFE_TEST_POSTGRES_DSN='postgres://postgres:postgres@127.0.0.1:15433/algo?sslmode=disable'
    go test -count=1 -p 1 ./test/golden/ ./internal/ojdata/app/

- 每个 L3 数据库都以 algo_test_* 创建、由 TestMain 删除；默认 DSN 必须是 127.0.0.1:15433 的测试库。
- 与其它 L3 包同时跑时用 -p 1（仓库约定），避免共享 PostgreSQL 竞争。
- 期望 JSON 里时间戳统一写 UTC；测试会把实际响应中的 RFC3339 时间戳也规范化为 UTC 再比较
  （PostgreSQL 返回的时区与固定时钟的 +08:00 表示同一瞬间）。

## 口径约定

- 固定时钟 2026-12-08 12:00 +08（周二），周起点 = 2026-12-07 00:00 +08。
- 榜单快照由 TestMain 在 seed 之后用固定时钟 RefreshAll 生成，generated_at/expires_at 可预期。
- 不把实现细节写进期望：例如并列排序按 user_id ASC 属于 ADR-012/08 的稳定分页契约，
  golden 直接固定顺序与 rank 序号。
- 已知实现缺陷在 testdata/*.json 的 knownGaps 里保留规范期望并 skip 对应字段，
  缺陷清单见工作区 .tmp/w3/GOLDEN-REPORT.md（本目录不掩盖红项）。
- 种子只写事实（ADR-029）：`ojdata.submissions` + `ojdata.platform_snapshots` +
  OJI 绑定事实（SERVER 渠道的 `oj.platform_accounts`，PLUGIN 渠道的 ACTIVE、未撤销、未过期
  `oj.plugin_authorizations`；插件历史账号行本身不绑定）。`TestMain` 执行整条迁移链，因此
  golden 库与生产 schema 一致（含两个只读视图）。
- `derivation_test.go` 在不需要数据库的情况下复核 testdata 的代数关系；它不能替代
  `-update` 禁令——期望值仍按 [testdata/NOTES.md](testdata/NOTES.md) 手算。