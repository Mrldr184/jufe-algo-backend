package dal

import (
	"context"
	"database/sql"
	stderrors "errors"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// fakeQueryErrorPool 只用于验证"DB 出错必须返回 err 而不是吞成 0"：
// 所有查询都返回同一个错误，不需要真实 PostgreSQL。
type fakeQueryErrorPool struct {
	simulated error
}

func (p *fakeQueryErrorPool) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, p.simulated
}

func (p *fakeQueryErrorPool) QueryContext(context.Context, string, ...interface{}) (*sql.Rows, error) {
	return nil, p.simulated
}

func (p *fakeQueryErrorPool) QueryRowContext(context.Context, string, ...interface{}) *sql.Row {
	return &sql.Row{}
}

func (p *fakeQueryErrorPool) ExecContext(context.Context, string, ...interface{}) (sql.Result, error) {
	return nil, p.simulated
}

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

func newFakeStatisticDal(t *testing.T, pool gorm.ConnPool) *StatisticDal {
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
	return NewStatisticDal(db, nil)
}

// TestPeriodCountSQLSingleScan 断言 API-01：16 个时间窗口统计合并为 1 条 FILTER 聚合 SQL。
func TestPeriodCountSQLSingleScan(t *testing.T) {
	now := time.Date(2026, 12, 2, 20, 30, 0, 0, statisticLocation())
	query, args := PeriodCountSQL(42, now)

	if strings.Contains(query, "GROUP BY") {
		t.Fatalf("时间段统计必须是单行聚合（无 GROUP BY），got: %s", query)
	}
	if got := strings.Count(query, "FROM submit_logs"); got != 1 {
		t.Fatalf("必须是单条 SQL 单次扫描，FROM submit_logs 出现 %d 次", got)
	}
	for _, alias := range []string{
		"submit_today", "submit_this_week", "submit_last_week", "submit_this_month",
		"submit_last_month", "submit_this_year", "submit_last_year", "submit_total",
		"ac_today", "ac_this_week", "ac_last_week", "ac_this_month",
		"ac_last_month", "ac_this_year", "ac_last_year", "ac_total",
	} {
		if !strings.Contains(query, "AS "+alias) {
			t.Fatalf("缺少聚合列 %s: %s", alias, query)
		}
	}
	if got := strings.Count(query, "FILTER (WHERE platform <> 'LeetCode' AND time >="); got != 7 {
		t.Fatalf("提交计数 FILTER 数量 = %d, want 7", got)
	}
	// 7 个提交窗口 × 2 + 7 个 AC 窗口 × 2 = 28 个时间参数，加上 userId。
	if got, want := len(args), 29; got != want {
		t.Fatalf("参数数量 = %d, want %d", got, want)
	}
	if got := strings.Count(query, "?"); got != len(args) {
		t.Fatalf("占位符数量 %d != 参数数量 %d", got, len(args))
	}
	if !strings.Contains(query, "WHERE user_id = ?") {
		t.Fatalf("单用户查询必须带 user_id 条件（命中 idx_submit_logs_user_time）: %s", query)
	}
	if args[len(args)-1] != int64(42) {
		t.Fatalf("userId 参数位置错误: %#v", args[len(args)-1])
	}

	// 窗口边界按 Asia/Shanghai 自然日/周/月/年计算。
	wantToday := time.Date(2026, 12, 2, 0, 0, 0, 0, now.Location())
	wantWeek := time.Date(2026, 11, 30, 0, 0, 0, 0, now.Location()) // 周一
	if got := args[0].(time.Time); !got.Equal(wantToday) {
		t.Fatalf("todayStart = %v, want %v", got, wantToday)
	}
	if got := args[2].(time.Time); !got.Equal(wantWeek) {
		t.Fatalf("thisWeekStart = %v, want %v", got, wantWeek)
	}

	// 全站统计（userId = -1）不带 user_id 条件。
	globalQuery, globalArgs := PeriodCountSQL(-1, now)
	if strings.Contains(globalQuery, "WHERE user_id") {
		t.Fatalf("全站统计不应带 user_id 条件: %s", globalQuery)
	}
	if got, want := len(globalArgs), 28; got != want {
		t.Fatalf("全站参数数量 = %d, want %d", got, want)
	}
}

// TestPeriodCountErrorNotSwallowed 断言 DB 错误必须向上返回，不能吞成 0（避免把假 0 写进缓存）。
func TestPeriodCountErrorNotSwallowed(t *testing.T) {
	simulated := stderrors.New("simulated period count failure")
	d := newFakeStatisticDal(t, &fakeQueryErrorPool{simulated: simulated})

	submit, ac, err := d.GetPeriodCount(42)
	if err == nil {
		t.Fatal("DB 出错时 GetPeriodCount 必须返回错误，不能吞成 0")
	}
	if !stderrors.Is(err, simulated) {
		t.Fatalf("错误应保留原始 cause，got %v", err)
	}
	if submit != (PeriodSubmitCount{}) || ac != (PeriodAcCount{}) {
		t.Fatalf("出错时不应返回半截统计: submit=%+v ac=%+v", submit, ac)
	}
}

// TestHeatmapQuerySQLShanghaiGrouping 断言热力图按 Asia/Shanghai 分组，窗口边界由 Go 换算，
// 且不再使用 generate_series 逐日 LEFT JOIN。
func TestHeatmapQuerySQLShanghaiGrouping(t *testing.T) {
	query, args, err := HeatmapQuerySQL("2026-01-01", "2026-01-02", 42, true)
	if err != nil {
		t.Fatalf("HeatmapQuerySQL failed: %v", err)
	}
	for _, needle := range []string{
		"AT TIME ZONE 'Asia/Shanghai'",
		"GROUP BY 1",
		"ORDER BY 1",
		"WHERE time >= ? AND time < ?",
		"AND verdict = ?",
		"AND user_id = ?",
	} {
		if !strings.Contains(query, needle) {
			t.Fatalf("热力图 SQL 缺少 %q: %s", needle, query)
		}
	}
	if strings.Contains(query, "generate_series") {
		t.Fatalf("热力图不应再用 generate_series 逐日 LEFT JOIN: %s", query)
	}
	if got, want := len(args), 4; got != want {
		t.Fatalf("参数数量 = %d, want %d (%#v)", got, want, args)
	}
	start := args[0].(time.Time)
	endExclusive := args[1].(time.Time)
	loc := statisticLocation()
	if want := time.Date(2026, 1, 1, 0, 0, 0, 0, loc); !start.Equal(want) {
		t.Fatalf("start = %v, want %v", start, want)
	}
	if want := time.Date(2026, 1, 3, 0, 0, 0, 0, loc); !endExclusive.Equal(want) {
		t.Fatalf("endExclusive = %v, want %v", endExclusive, want)
	}
	if args[2] != "AC" || args[3] != int64(42) {
		t.Fatalf("AC/user 参数错误: %#v", args)
	}

	// 全站匿名查询：不带 verdict/user 条件。
	globalQuery, globalArgs, err := HeatmapQuerySQL("2026-01-01", "2026-01-01", 0, false)
	if err != nil {
		t.Fatalf("HeatmapQuerySQL global failed: %v", err)
	}
	if strings.Contains(globalQuery, "verdict = ?") || strings.Contains(globalQuery, "user_id = ?") {
		t.Fatalf("全站热力图不应带 verdict/user 条件: %s", globalQuery)
	}
	if got := len(globalArgs); got != 2 {
		t.Fatalf("全站热力图参数数量 = %d, want 2", got)
	}
}

// TestBuildHeatmapSeriesFillsZeros 断言 Go 层补 0 值天：SQL 只返回有提交的天。
func TestBuildHeatmapSeriesFillsZeros(t *testing.T) {
	series, err := buildHeatmapSeries("2026-01-01", "2026-01-03", map[string]int64{"2026-01-02": 3})
	if err != nil {
		t.Fatalf("buildHeatmapSeries failed: %v", err)
	}
	if len(series) != 3 {
		t.Fatalf("热力图天数 = %d, want 3", len(series))
	}
	wantDays := []string{"2026-01-01", "2026-01-02", "2026-01-03"}
	wantCounts := []int64{0, 3, 0}
	for i := range series {
		if got := series[i].Day.Format(statisticDateLayout); got != wantDays[i] {
			t.Fatalf("第 %d 天 = %s, want %s", i, got, wantDays[i])
		}
		if series[i].Cnt != wantCounts[i] {
			t.Fatalf("第 %d 天计数 = %d, want %d", i, series[i].Cnt, wantCounts[i])
		}
	}

	if _, err := buildHeatmapSeries("2026/01/01", "2026-01-03", nil); err == nil {
		t.Fatal("非法日期格式必须返回错误")
	}
	if _, err := buildHeatmapSeries("2026-01-03", "2026-01-01", nil); err == nil {
		t.Fatal("开始晚于结束必须返回错误")
	}
	if _, err := buildHeatmapSeries("2025-01-01", "2026-02-05", nil); err == nil {
		t.Fatal("超过 400 天必须返回错误")
	}
}

// TestLeetCodeZeroFakeRowSQLQueries 验证力扣双汇总表热力图与周期统计 SQL 结构与占位符一致性。
func TestLeetCodeZeroFakeRowSQLQueries(t *testing.T) {
	now := time.Date(2026, 12, 2, 20, 30, 0, 0, statisticLocation())

	// 1. 力扣每日提交热力图（单用户 + 全站）
	qUser, argsUser, err := HeatmapDailyStatsSQL("2026-01-01", "2026-01-31", 42)
	if err != nil {
		t.Fatalf("HeatmapDailyStatsSQL user failed: %v", err)
	}
	if strings.Count(qUser, "?") != len(argsUser) || len(argsUser) != 3 {
		t.Fatalf("user daily stats placeholder/args mismatch: %d vs %d", strings.Count(qUser, "?"), len(argsUser))
	}
	if !strings.Contains(qUser, "FROM user_platform_daily_stats") || !strings.Contains(qUser, "AND user_id = ?") {
		t.Fatalf("unexpected user daily stats SQL: %s", qUser)
	}

	qGlobal, argsGlobal, err := HeatmapDailyStatsSQL("2026-01-01", "2026-01-31", 0)
	if err != nil {
		t.Fatalf("HeatmapDailyStatsSQL global failed: %v", err)
	}
	if strings.Count(qGlobal, "?") != len(argsGlobal) || len(argsGlobal) != 2 {
		t.Fatalf("global daily stats placeholder/args mismatch: %d vs %d", strings.Count(qGlobal, "?"), len(argsGlobal))
	}

	// 2. 力扣周期与生涯汇总（GREATEST 防 300+20=320 双重计数）
	lcUserSQL, lcUserArgs := PeriodLeetCodeAggregateSQL(42, now)
	if strings.Count(lcUserSQL, "?") != len(lcUserArgs) || len(lcUserArgs) != 17 {
		t.Fatalf("user lc period agg placeholder/args mismatch: %d vs %d", strings.Count(lcUserSQL, "?"), len(lcUserArgs))
	}
	for _, needle := range []string{
		"FROM user_platform_daily_stats",
		"FROM user_platform_stats",
		"FROM user_solved_problems",
		"GREATEST(COALESCE(ups.total_ac, 0), COALESCE(lc_solved.solved_cnt, 0))",
	} {
		if !strings.Contains(lcUserSQL, needle) {
			t.Fatalf("lc period agg SQL missing %q: %s", needle, lcUserSQL)
		}
	}

	lcGlobalSQL, lcGlobalArgs := PeriodLeetCodeAggregateSQL(-1, now)
	if strings.Count(lcGlobalSQL, "?") != len(lcGlobalArgs) || len(lcGlobalArgs) != 14 {
		t.Fatalf("global lc period agg placeholder/args mismatch: %d vs %d", strings.Count(lcGlobalSQL, "?"), len(lcGlobalArgs))
	}
}
