package service

import (
	"context"
	"database/sql"
	stderrors "errors"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/app/core_data/internal/data"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// fakeStatisticConnPool 是成就快照 singleflight 测试用的内存连接池：
//   - achievement_global 缓存读取返回 ErrRecordNotFound（模拟未命中）；
//   - 全站聚合的第一条查询计数并延迟返回错误（模拟慢查询 + 故障），用于观察并发合并；
//   - 其余查询（如清理任务的计数）返回 ErrRecordNotFound。
type fakeStatisticConnPool struct {
	mu           sync.Mutex
	buildQueries int
	buildDelay   time.Duration
}

func (p *fakeStatisticConnPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, stderrors.New("fakeStatisticConnPool: PrepareContext 未实现")
}

func (p *fakeStatisticConnPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return &sql.Row{}
}

func (p *fakeStatisticConnPool) ExecContext(context.Context, string, ...interface{}) (sql.Result, error) {
	return fakeExecResult{}, nil
}

func (p *fakeStatisticConnPool) QueryContext(_ context.Context, query string, _ ...interface{}) (*sql.Rows, error) {
	switch {
	case strings.Contains(query, "achievement_global"):
		return nil, gorm.ErrRecordNotFound
	case strings.Contains(query, "kind = $1"):
		// 全站聚合：慢查询 + 故障，模拟真实全表扫描且无法完成。
		p.mu.Lock()
		p.buildQueries++
		p.mu.Unlock()
		time.Sleep(p.buildDelay)
		return nil, stderrors.New("simulated achievement snapshot build failure")
	default:
		return nil, gorm.ErrRecordNotFound
	}
}

func (p *fakeStatisticConnPool) buildQueryCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buildQueries
}

func (p *fakeStatisticConnPool) resetBuildQueries() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buildQueries = 0
}

type fakeExecResult struct{}

func (fakeExecResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeExecResult) RowsAffected() (int64, error) { return 1, nil }

func newFakeStatisticService(t *testing.T, pool *fakeStatisticConnPool) *StatisticService {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:             pool,
		WithoutReturning: true,
	}), &gorm.Config{
		SkipDefaultTransaction: true,
		DisableAutomaticPing:   true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("打开内存 gorm 连接失败: %v", err)
	}
	return &StatisticService{data: &data.Data{DB: db}}
}

// TestAchievementGlobalSnapshotSingleflight 断言文档 §5.1 第 3 点：
// 并发请求只允许一个协程执行全站聚合（singleflight），其余复用同一结果/错误。
func TestAchievementGlobalSnapshotSingleflight(t *testing.T) {
	pool := &fakeStatisticConnPool{buildDelay: 300 * time.Millisecond}
	svc := newFakeStatisticService(t, pool)

	// 预热：让每小时一次的清理任务先执行完，避免并发阶段被 featureSnapshotCleanupMu 串行化干扰。
	if _, err := svc.GetAchievementGlobalSnapshot(context.Background()); err == nil {
		t.Fatal("模拟 DB 故障时应返回错误而不是零值快照")
	}
	pool.resetBuildQueries()

	const callers = 8
	start := make(chan struct{})
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, errs[idx] = svc.GetAchievementGlobalSnapshot(context.Background())
		}(i)
	}
	close(start)
	wg.Wait()

	if got := pool.buildQueryCount(); got != 1 {
		t.Fatalf("并发 %d 个请求只应触发 1 次全站聚合构建，实际 %d 次", callers, got)
	}
	for i, err := range errs {
		if err == nil {
			t.Fatalf("第 %d 个并发调用应返回构建错误", i)
		}
	}
}

// TestAchievementUniqueAcMinuteSQLPureAggregate 断言 OOM 修复：独享 AC 分钟用纯 SQL 聚合，
// 不再把每条 AC 提交的 (user_id, minute) 拉进 Go 内存。
func TestAchievementUniqueAcMinuteSQLPureAggregate(t *testing.T) {
	query := achievementUniqueAcMinuteSQL
	for _, needle := range []string{
		"FROM submit_logs",
		"GROUP BY DATE_TRUNC('minute', time)",
		"HAVING COUNT(DISTINCT user_id) = 1",
		"COUNT(*) AS unique_minutes",
	} {
		if !strings.Contains(query, needle) {
			t.Fatalf("独享 AC 分钟 SQL 缺少 %q: %s", needle, query)
		}
	}
	if strings.Contains(query, "TO_CHAR") {
		t.Fatalf("独享 AC 分钟不应再按行输出 HH24:MI（原逐行拉取实现）: %s", query)
	}
}

// TestAchievementMetricsSQLExplicitShanghaiTimezone 断言 docs/06 §5.1：全站成就聚合显式使用 Asia/Shanghai 时区。
func TestAchievementMetricsSQLExplicitShanghaiTimezone(t *testing.T) {
	for name, sql := range map[string]string{
		"total":    achievementMetricsTotalSQL,
		"daily_wa": achievementMetricsDailyWaSQL,
		"hourly":   achievementMetricsHourlySQL,
	} {
		if !strings.Contains(sql, "AT TIME ZONE 'Asia/Shanghai'") {
			t.Fatalf("achievement %s SQL 必须显式 AT TIME ZONE 'Asia/Shanghai': %s", name, sql)
		}
	}
}

// TestStatisticCacheKeysIncludeLastSubmitTime 断言 API-02：管理端缓存口径补齐 lastSubmitTime 精确失效。
func TestStatisticCacheKeysIncludeLastSubmitTime(t *testing.T) {
	keys := statisticCacheKeys(7)
	want := "user:7:lastSubmitTime"
	found := false
	for _, key := range keys {
		if key == want {
			found = true
		}
		if strings.ContainsAny(key, "*?[") {
			t.Fatalf("精确 key 集合不应包含通配符: %s", key)
		}
		if strings.Contains(key, "detail") {
			t.Fatalf("已下线的 detail 缓存不应再进入统计/清理口径（API-02）: %s", key)
		}
	}
	if !found {
		t.Fatalf("statisticCacheKeys 缺少最近提交时间精确 key %q: %#v", want, keys)
	}
	if len(keys) != 9 {
		t.Fatalf("精确 key 数量 = %d, want 9（用户 5 + 全站 4）: %#v", len(keys), keys)
	}

	// userId=-1 时用户级 key 与全站 key 重合，必须去重。
	globalKeys := statisticCacheKeys(-1)
	seen := map[string]struct{}{}
	for _, key := range globalKeys {
		if _, ok := seen[key]; ok {
			t.Fatalf("statisticCacheKeys(-1) 出现重复 key: %s (%#v)", key, globalKeys)
		}
		seen[key] = struct{}{}
	}
	if len(globalKeys) != 5 {
		t.Fatalf("全站精确 key 数量 = %d, want 5: %#v", len(globalKeys), globalKeys)
	}
}

// TestStatisticCachePrefixesExcludeRemovedDetail 断言 API-02：统计/清理口径不再包含已下线的 detail 前缀。
func TestStatisticCachePrefixesExcludeRemovedDetail(t *testing.T) {
	allPrefixes := append([]string{}, statisticUserCachePrefixes(7)...)
	allPrefixes = append(allPrefixes, statisticGlobalCachePrefixes()...)
	allPrefixes = append(allPrefixes, statisticLegacyCachePrefixes(7)...)
	for _, pattern := range allPrefixes {
		// B5 起 statistic:class-detail/v1:* 是仍在读写的班级详情缓存；这里只拦已下线的
		// core:*:detail:* 旧前缀（API-02 清理口径红线）。
		if strings.Contains(pattern, "core:submit_log:detail") || strings.Contains(pattern, "core:contest_log:detail") {
			t.Fatalf("已下线的 detail 前缀不应出现在清理口径（API-02）: %s", pattern)
		}
		if !strings.HasPrefix(pattern, "statistic:") && !strings.HasPrefix(pattern, "core:contest_log:user:") {
			t.Fatalf("模糊清理模式越界（必须限定本用户或全站共享前缀）: %s", pattern)
		}
	}

	userPrefixes := statisticUserCachePrefixes(7)
	if len(userPrefixes) != 1 || userPrefixes[0] != "statistic:heatmap:7:*" {
		t.Fatalf("用户级前缀只应包含本用户热力图: %#v", userPrefixes)
	}
	globalPrefixes := statisticGlobalCachePrefixes()
	wantGlobal := []string{
		"statistic:heatmap:0:*",
		"statistic:ranking:v1:*",
		"statistic:ranking:v2:*",
		"statistic:ranking:v3:*",
		"statistic:class-detail:v1:*",
		"statistic:class-teams:v1:*",
	}
	if len(globalPrefixes) != len(wantGlobal) {
		t.Fatalf("全站共享前缀口径错误: %#v, want %#v", globalPrefixes, wantGlobal)
	}
	for i := range wantGlobal {
		if globalPrefixes[i] != wantGlobal[i] {
			t.Fatalf("全站共享前缀口径错误: %#v, want %#v", globalPrefixes, wantGlobal)
		}
	}
	legacyPrefixes := statisticLegacyCachePrefixes(7)
	if len(legacyPrefixes) != 1 || legacyPrefixes[0] != "core:contest_log:user:7:*" {
		t.Fatalf("遗留前缀口径错误: %#v", legacyPrefixes)
	}
}

// TestCacheClearScope 断言管理端"清缓存"口径 = 精确 key + 有限前缀，且不含任何全库/已下线前缀。
func TestCacheClearScope(t *testing.T) {
	keys, prefixes := statisticCacheClearPlan(7)
	scope := append([]string{}, keys...)
	scope = append(scope, prefixes...)
	for _, key := range scope {
		if strings.Contains(key, "core:submit_log:detail") || strings.Contains(key, "core:contest_log:detail") {
			t.Fatalf("清理口径不应包含已下线 detail 前缀: %s", key)
		}
	}
	// 允许的扫描前缀：热力图、排行榜（v1/v2 历史 key + v3 当前 key）、班级详情/班级团队；其余必须精确 key。
	for _, pattern := range scope {
		if !strings.ContainsAny(pattern, "*?[") {
			continue
		}
		if !strings.HasPrefix(pattern, "statistic:heatmap:") &&
			!strings.HasPrefix(pattern, "statistic:ranking:v1:") &&
			!strings.HasPrefix(pattern, "statistic:ranking:v2:") &&
			!strings.HasPrefix(pattern, "statistic:ranking:v3:") &&
			!strings.HasPrefix(pattern, "statistic:class-detail:v1:") &&
			!strings.HasPrefix(pattern, "statistic:class-teams:v1:") &&
			!strings.HasPrefix(pattern, "core:contest_log:user:") {
			t.Fatalf("清理口径出现非预期模糊前缀: %s", pattern)
		}
	}
}

// TestAchievementMetricsSQLExcludeLeetCode 断言 docs/11 §二 P1#3 的力扣隔离口径：
// 生涯总提交/AC 提交不再累加 submit_logs 里的力扣近期采样行（改由 user_platform_stats
// 官方生涯数合并），时段/当日/独享 AC 分钟等采样敏感成就也显式排除 LeetCode。
func TestAchievementMetricsSQLExcludeLeetCode(t *testing.T) {
	cases := map[string]struct {
		query      string
		exclusions int
	}{
		"total":            {achievementMetricsTotalSQL, 5}, // total_submit/accepted_submit/night_ac_count/today_submit/today_ac
		"daily_wa":         {achievementMetricsDailyWaSQL, 1},
		"hourly":           {achievementMetricsHourlySQL, 1},
		"unique_ac_minute": {achievementUniqueAcMinuteSQL, 1},
	}
	for name, tc := range cases {
		if got := strings.Count(tc.query, "platform <> 'LeetCode'"); got < tc.exclusions {
			t.Fatalf("成就 %s SQL 应至少排除力扣 %d 处，实际 %d 处: %s", name, tc.exclusions, got, tc.query)
		}
	}
}

// TestAchievementLeetCodeCareerSQL 断言 B3 生涯数读取链路只取 user_platform_stats 的力扣行，
// 字段名与 0002 迁移/model 保持一致（total_submits/ac_submits），不再回扫 submit_logs。
func TestAchievementLeetCodeCareerSQL(t *testing.T) {
	for _, needle := range []string{
		"SELECT user_id, total_submits, ac_submits",
		"FROM user_platform_stats",
		"platform = 'LeetCode'",
	} {
		if !strings.Contains(achievementLeetCodeCareerSQL, needle) {
			t.Fatalf("力扣生涯汇总 SQL 缺少 %q: %s", needle, achievementLeetCodeCareerSQL)
		}
	}
	if strings.Contains(achievementLeetCodeCareerSQL, "submit_logs") {
		t.Fatalf("力扣生涯汇总 SQL 不应再扫 submit_logs（采样行已由聚合 SQL 排除）: %s", achievementLeetCodeCareerSQL)
	}
}

// TestPlatformDetailSolvedSQL 断言 PlatformDetail mode="ac" 的 v1 读取口径：
//   - 骨架必须查 user_solved_problems（v1 精简表，只有 problem_name/first_ac_time）；
//   - 对外 acceptedSubmits/totalSubmits 语义不变 → 单页内按 (user_id,platform,problem_key)
//     从 submit_logs 精确回查计数（不是全表聚合，也不是旧的 ac_submits/total_submits 物化列）。
func TestPlatformDetailSolvedSQL(t *testing.T) {
	if !strings.Contains(platformSolvedCountSQL, "user_solved_problems") {
		t.Fatalf("PlatformDetail count SQL 必须查物化表: %s", platformSolvedCountSQL)
	}
	if !strings.Contains(platformSolvedListSQL, "FROM user_solved_problems s") {
		t.Fatalf("PlatformDetail 明细 SQL 必须以 user_solved_problems 为骨架: %s", platformSolvedListSQL)
	}
	if !strings.Contains(platformSolvedListSQL, "LEFT JOIN submit_logs sl") ||
		!strings.Contains(platformSolvedListSQL, "sl.problem_key = s.problem_key") {
		t.Fatalf("PlatformDetail 明细 SQL 必须按题索引回查 submit_logs 计数（对外字段语义不变）: %s", platformSolvedListSQL)
	}
	for _, needle := range []string{
		"problem_name AS problem",
		"COUNT(sl.submit_id) FILTER (WHERE sl.verdict = 'AC') AS accepted_submits",
		"COUNT(sl.submit_id) AS total_submits",
		"ORDER BY s.first_ac_time DESC",
		"OFFSET ? LIMIT ?",
	} {
		if !strings.Contains(platformSolvedListSQL, needle) {
			t.Fatalf("PlatformDetail 明细 SQL 缺少 %q: %s", needle, platformSolvedListSQL)
		}
	}
	for _, banned := range []string{"first_ac_at", "last_ac_at", "s.ac_submits", "s.total_submits"} {
		if strings.Contains(platformSolvedListSQL, banned) {
			t.Fatalf("PlatformDetail 明细 SQL 不应含 v1 已删除列 %q: %s", banned, platformSolvedListSQL)
		}
	}
}
