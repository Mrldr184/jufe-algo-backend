package dal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// StatisticDal 统计数据访问层
type StatisticDal struct {
	db  *gorm.DB
	rdb *redis.Client
}

// NewStatisticDal 创建统计数据访问层
func NewStatisticDal(db *gorm.DB, rdb *redis.Client) *StatisticDal {
	return &StatisticDal{
		db:  db,
		rdb: rdb,
	}
}

const (
	// statisticTimezone 统计口径统一使用东八区（docs/06 §5.1）。
	// 部署的 PostgreSQL 容器时区通常是 UTC，因此所有按“天”分组的 SQL 都显式 AT TIME ZONE，
	// 不能依赖会话时区，否则热力图/自然日统计会整体偏移 8 小时。
	statisticTimezone = "Asia/Shanghai"
	// statisticDateLayout 统计日期参数格式，与 HTTP 层校验（SEC-13 / API-05）保持一致。
	statisticDateLayout = "2006-01-02"
	// maxHeatmapSpanDays 热力图兜底跨度上限（HTTP 层已校验 400 天，DAL 再兜底一次防直调）。
	maxHeatmapSpanDays = 400
	// leetCodePlatformName 零假行双汇总表平台名（仅存真实近期 AC 到 submit_logs，提交日历与生涯总数走独立汇总表）。
	leetCodePlatformName = "LeetCode"
)

// statisticLocation 返回统计统一时区；tzdata 缺失时回退固定 +08:00，避免口径漂移。
func statisticLocation() *time.Location {
	loc, err := time.LoadLocation(statisticTimezone)
	if err != nil {
		return time.FixedZone(statisticTimezone, 8*60*60)
	}
	return loc
}

func statisticNow() time.Time {
	return time.Now().In(statisticLocation())
}

// DailyCount 热力图每日统计
type DailyCount struct {
	Day time.Time
	Cnt int64
}

// heatmapWindow 把 YYYY-MM-DD 区间换算成上海时区的 [start, endExclusive) 时刻。
// 边界在 Go 侧算好并以 timestamptz 参数下发，SQL 不依赖 PG 会话时区。
func heatmapWindow(startDate, endDate string) (time.Time, time.Time, error) {
	loc := statisticLocation()
	start, err := time.ParseInLocation(statisticDateLayout, strings.TrimSpace(startDate), loc)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("热力图开始日期格式错误: %w", err)
	}
	end, err := time.ParseInLocation(statisticDateLayout, strings.TrimSpace(endDate), loc)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("热力图结束日期格式错误: %w", err)
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, fmt.Errorf("热力图开始日期不能晚于结束日期")
	}
	if days := int(end.Sub(start).Hours()/24) + 1; days > maxHeatmapSpanDays {
		return time.Time{}, time.Time{}, fmt.Errorf("热力图日期跨度不能超过%d天", maxHeatmapSpanDays)
	}
	return start, end.AddDate(0, 0, 1), nil
}

// HeatmapQuerySQL 构造热力图 submit_logs 查询 SQL（docs/06 §5.1 第 2 点）：
//   - 时间窗口由 Go 按 Asia/Shanghai 换算为 timestamptz 参数，跨时区部署口径一致；
//   - 分组表达式显式 AT TIME ZONE 'Asia/Shanghai'，不依赖 PG 会话时区；
//   - isAc=false 时排除 LeetCode（避免近期 AC 行与 user_platform_daily_stats 双重计数），
//     LeetCode 每日提交由 HeatmapDailyStatsSQL 补充合并。
func HeatmapQuerySQL(startDate, endDate string, userId int64, isAc bool) (string, []any, error) {
	start, endExclusive, err := heatmapWindow(startDate, endDate)
	if err != nil {
		return "", nil, err
	}

	var builder strings.Builder
	builder.WriteString(`
SELECT TO_CHAR(time AT TIME ZONE '`)
	builder.WriteString(statisticTimezone)
	builder.WriteString(`', 'YYYY-MM-DD') AS day,
       COUNT(*) AS cnt
FROM submit_logs
WHERE time >= ? AND time < ?`)
	args := []any{start, endExclusive}
	if isAc {
		builder.WriteString(" AND verdict = ?")
		args = append(args, "AC")
	} else {
		builder.WriteString(" AND platform <> 'LeetCode'")
	}
	if userId != 0 {
		builder.WriteString(" AND user_id = ?")
		args = append(args, userId)
	}
	builder.WriteString(`
GROUP BY 1
ORDER BY 1`)
	return builder.String(), args, nil
}

// HeatmapDailyStatsSQL 构造外部汇总平台（力扣）的每日提交热力图 SQL。
// 单用户命中主键 (user_id, platform, stat_date)，全站命中覆盖索引 idx_platform_daily_stats_date_plat。
func HeatmapDailyStatsSQL(startDate, endDate string, userId int64) (string, []any, error) {
	start, endExclusive, err := heatmapWindow(startDate, endDate)
	if err != nil {
		return "", nil, err
	}

	var builder strings.Builder
	builder.WriteString(`
SELECT TO_CHAR(stat_date, 'YYYY-MM-DD') AS day,
       COALESCE(SUM(submit_cnt), 0) AS cnt
FROM user_platform_daily_stats
WHERE platform = 'LeetCode' AND stat_date >= ?::date AND stat_date < ?::date`)
	args := []any{start.Format(statisticDateLayout), endExclusive.Format(statisticDateLayout)}
	if userId != 0 {
		builder.WriteString(" AND user_id = ?")
		args = append(args, userId)
	}
	builder.WriteString(`
GROUP BY 1
ORDER BY 1`)
	return builder.String(), args, nil
}

type heatmapDayRow struct {
	Day string `gorm:"column:day"`
	Cnt int64  `gorm:"column:cnt"`
}

// buildHeatmapSeries 按日期升序补齐 0 值天，保证接口返回连续日期序列（含首尾）。
func buildHeatmapSeries(startDate, endDate string, counts map[string]int64) ([]DailyCount, error) {
	start, endExclusive, err := heatmapWindow(startDate, endDate)
	if err != nil {
		return nil, err
	}
	series := make([]DailyCount, 0, maxHeatmapSpanDays)
	for day := start; day.Before(endExclusive); day = day.AddDate(0, 0, 1) {
		series = append(series, DailyCount{Day: day, Cnt: counts[day.Format(statisticDateLayout)]})
	}
	return series, nil
}

// HeatmapQuery 查询热力图数据。
func (d *StatisticDal) HeatmapQuery(ctx context.Context, startDate, endDate string, userId int64, isAc bool) ([]DailyCount, error) {
	query, args, err := HeatmapQuerySQL(startDate, endDate, userId, isAc)
	if err != nil {
		return nil, err
	}
	var rows []heatmapDayRow
	if err := d.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, row := range rows {
		counts[strings.TrimSpace(row.Day)] += row.Cnt
	}
	if !isAc {
		lcQuery, lcArgs, lcErr := HeatmapDailyStatsSQL(startDate, endDate, userId)
		if lcErr != nil {
			return nil, lcErr
		}
		var lcRows []heatmapDayRow
		if err := d.db.WithContext(ctx).Raw(lcQuery, lcArgs...).Scan(&lcRows).Error; err != nil {
			return nil, err
		}
		for _, row := range lcRows {
			counts[strings.TrimSpace(row.Day)] += row.Cnt
		}
	}
	return buildHeatmapSeries(startDate, endDate, counts)
}

// PeriodSubmitCount 提交次数统计
type PeriodSubmitCount struct {
	Today     int64
	ThisWeek  int64
	LastWeek  int64
	ThisMonth int64
	LastMonth int64
	ThisYear  int64
	LastYear  int64
	Total     int64
}

// PeriodAcCount AC次数统计（按 user_id + platform + problem_key 去重）
type PeriodAcCount struct {
	Today     int64
	ThisWeek  int64
	LastWeek  int64
	ThisMonth int64
	LastMonth int64
	ThisYear  int64
	LastYear  int64
	Total     int64
}

type PlatformPeriodCount struct {
	Platform string
	Submit   PeriodSubmitCount
	Ac       PeriodAcCount
}

type TeamMemberPeriodCount struct {
	UserID  int64
	Submit  PeriodSubmitCount
	Ac      PeriodAcCount
	WaTotal int64
}

const acCondition = "verdict = 'AC'"
const nonLeetCodeCondition = "platform <> 'LeetCode'"
const acDistinctKey = "user_id::text || '|' || platform || '|' || problem_key"

// periodCountWindows 时间段统计的自然日/周/月/年窗口（统一 Asia/Shanghai）。
type periodCountWindows struct {
	TodayStart     time.Time
	TomorrowStart  time.Time
	ThisWeekStart  time.Time
	LastWeekStart  time.Time
	ThisMonthStart time.Time
	LastMonthStart time.Time
	ThisYearStart  time.Time
	LastYearStart  time.Time
	Now            time.Time
}

func periodCountWindowsAt(now time.Time) periodCountWindows {
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	thisWeekStart := getWeekStart(now)
	thisMonthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	thisYearStart := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())
	return periodCountWindows{
		TodayStart:     todayStart,
		TomorrowStart:  todayStart.AddDate(0, 0, 1),
		ThisWeekStart:  thisWeekStart,
		LastWeekStart:  thisWeekStart.Add(-7 * 24 * time.Hour),
		ThisMonthStart: thisMonthStart,
		LastMonthStart: thisMonthStart.AddDate(0, -1, 0),
		ThisYearStart:  thisYearStart,
		LastYearStart:  thisYearStart.AddDate(-1, 0, 0),
		Now:            now,
	}
}

// PeriodCountSQL 构造「1 条单扫描 FILTER」时间段统计 SQL，替代原先的 16 条查询。
//
// 16 个聚合列（8 个提交 + 8 个去重 AC）在同一个扫描里用 FILTER 计算：
//   - 单用户查询命中 idx_submit_logs_user_time (user_id, time DESC) INCLUDE (platform, verdict, problem_key)，
//     走 Index-Only Scan，无需回表；
//   - 提交计数与生涯 ac_total 在此只统计非 LeetCode 平台，LeetCode 生涯汇总与日历由 PeriodLeetCodeAggregateSQL 补充，
//     彻底避免假行污染流水表；时间窗 AC（ac_today..ac_last_year）直接覆盖全部平台（含真实 lc-prob-*）。
func PeriodCountSQL(userId int64, now time.Time) (string, []any) {
	window := periodCountWindowsAt(now)

	var builder strings.Builder
	builder.WriteString(`
SELECT
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_today,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_this_week,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_last_week,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_this_month,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_last_month,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_this_year,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + ` AND time >= ? AND time < ?) AS submit_last_year,
	COUNT(*) FILTER (WHERE ` + nonLeetCodeCondition + `) AS submit_total,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_today,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_week,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_week,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_month,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_month,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_year,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_year,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND ` + nonLeetCodeCondition + ` THEN ` + acDistinctKey + ` END) AS ac_total
FROM submit_logs`)

	args := []any{
		window.TodayStart, window.Now,
		window.ThisWeekStart, window.Now,
		window.LastWeekStart, window.ThisWeekStart,
		window.ThisMonthStart, window.Now,
		window.LastMonthStart, window.ThisMonthStart,
		window.ThisYearStart, window.Now,
		window.LastYearStart, window.ThisYearStart,
		window.TodayStart, window.Now,
		window.ThisWeekStart, window.Now,
		window.LastWeekStart, window.ThisWeekStart,
		window.ThisMonthStart, window.Now,
		window.LastMonthStart, window.ThisMonthStart,
		window.ThisYearStart, window.Now,
		window.LastYearStart, window.ThisYearStart,
	}
	if userId != -1 {
		builder.WriteString(" WHERE user_id = ?")
		args = append(args, userId)
	}
	return builder.String(), args
}

// PeriodLeetCodeAggregateSQL 构造力扣零假行双汇总表的周期提交 + 生涯汇总统计 SQL。
// 生涯 AC 按用户取 GREATEST(user_platform_stats.total_ac, user_solved_problems 力扣行数) 再汇总，
// 确保“生涯 300 AC + 20 条近期通过”严格等于 300（绝不重复计成 320）。
func PeriodLeetCodeAggregateSQL(userId int64, now time.Time) (string, []any) {
	window := periodCountWindowsAt(now)
	today := window.TodayStart.Format(statisticDateLayout)
	tomorrow := window.TomorrowStart.Format(statisticDateLayout)
	thisWeek := window.ThisWeekStart.Format(statisticDateLayout)
	lastWeek := window.LastWeekStart.Format(statisticDateLayout)
	thisMonth := window.ThisMonthStart.Format(statisticDateLayout)
	lastMonth := window.LastMonthStart.Format(statisticDateLayout)
	thisYear := window.ThisYearStart.Format(statisticDateLayout)
	lastYear := window.LastYearStart.Format(statisticDateLayout)

	dailyFilter := "WHERE platform = 'LeetCode'"
	statsFilter := "WHERE platform = 'LeetCode'"
	solvedFilter := "WHERE platform = 'LeetCode'"
	args := []any{
		today, tomorrow,
		thisWeek, tomorrow,
		lastWeek, thisWeek,
		thisMonth, tomorrow,
		lastMonth, thisMonth,
		thisYear, tomorrow,
		lastYear, thisYear,
	}
	if userId != -1 {
		dailyFilter += " AND user_id = ?"
		statsFilter += " AND user_id = ?"
		solvedFilter += " AND user_id = ?"
		args = append(args, userId, userId, userId)
	}

	query := `
WITH daily AS (
	SELECT
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_today,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_week,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_week,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_month,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_month,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_year,
		COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_year
	FROM user_platform_daily_stats
	` + dailyFilter + `
),
ups AS (
	SELECT user_id, total_submits, total_ac
	FROM user_platform_stats
	` + statsFilter + `
),
lc_solved AS (
	SELECT user_id, COUNT(*) AS solved_cnt
	FROM user_solved_problems
	` + solvedFilter + `
	GROUP BY user_id
),
lifetime AS (
	SELECT
		COALESCE(SUM(COALESCE(ups.total_submits, 0)), 0) AS submit_total,
		COALESCE(SUM(GREATEST(COALESCE(ups.total_ac, 0), COALESCE(lc_solved.solved_cnt, 0))), 0) AS ac_total
	FROM ups
	FULL OUTER JOIN lc_solved ON lc_solved.user_id = ups.user_id
)
SELECT
	daily.submit_today,
	daily.submit_this_week,
	daily.submit_last_week,
	daily.submit_this_month,
	daily.submit_last_month,
	daily.submit_this_year,
	daily.submit_last_year,
	lifetime.submit_total,
	lifetime.ac_total
FROM daily, lifetime`

	return query, args
}

type periodCountRow struct {
	SubmitToday     int64 `gorm:"column:submit_today"`
	SubmitThisWeek  int64 `gorm:"column:submit_this_week"`
	SubmitLastWeek  int64 `gorm:"column:submit_last_week"`
	SubmitThisMonth int64 `gorm:"column:submit_this_month"`
	SubmitLastMonth int64 `gorm:"column:submit_last_month"`
	SubmitThisYear  int64 `gorm:"column:submit_this_year"`
	SubmitLastYear  int64 `gorm:"column:submit_last_year"`
	SubmitTotal     int64 `gorm:"column:submit_total"`
	AcToday         int64 `gorm:"column:ac_today"`
	AcThisWeek      int64 `gorm:"column:ac_this_week"`
	AcLastWeek      int64 `gorm:"column:ac_last_week"`
	AcThisMonth     int64 `gorm:"column:ac_this_month"`
	AcLastMonth     int64 `gorm:"column:ac_last_month"`
	AcThisYear      int64 `gorm:"column:ac_this_year"`
	AcLastYear      int64 `gorm:"column:ac_last_year"`
	AcTotal         int64 `gorm:"column:ac_total"`
}

type lcPeriodAggRow struct {
	SubmitToday     int64 `gorm:"column:submit_today"`
	SubmitThisWeek  int64 `gorm:"column:submit_this_week"`
	SubmitLastWeek  int64 `gorm:"column:submit_last_week"`
	SubmitThisMonth int64 `gorm:"column:submit_this_month"`
	SubmitLastMonth int64 `gorm:"column:submit_last_month"`
	SubmitThisYear  int64 `gorm:"column:submit_this_year"`
	SubmitLastYear  int64 `gorm:"column:submit_last_year"`
	SubmitTotal     int64 `gorm:"column:submit_total"`
	AcTotal         int64 `gorm:"column:ac_total"`
}

func (row periodCountRow) submitCount() PeriodSubmitCount {
	return PeriodSubmitCount{
		Today:     row.SubmitToday,
		ThisWeek:  row.SubmitThisWeek,
		LastWeek:  row.SubmitLastWeek,
		ThisMonth: row.SubmitThisMonth,
		LastMonth: row.SubmitLastMonth,
		ThisYear:  row.SubmitThisYear,
		LastYear:  row.SubmitLastYear,
		Total:     row.SubmitTotal,
	}
}

func (row periodCountRow) acCount() PeriodAcCount {
	return PeriodAcCount{
		Today:     row.AcToday,
		ThisWeek:  row.AcThisWeek,
		LastWeek:  row.AcLastWeek,
		ThisMonth: row.AcThisMonth,
		LastMonth: row.AcLastMonth,
		ThisYear:  row.AcThisYear,
		LastYear:  row.AcLastYear,
		Total:     row.AcTotal,
	}
}

func (row *periodCountRow) addLeetCodeAgg(lc lcPeriodAggRow) {
	row.SubmitToday += lc.SubmitToday
	row.SubmitThisWeek += lc.SubmitThisWeek
	row.SubmitLastWeek += lc.SubmitLastWeek
	row.SubmitThisMonth += lc.SubmitThisMonth
	row.SubmitLastMonth += lc.SubmitLastMonth
	row.SubmitThisYear += lc.SubmitThisYear
	row.SubmitLastYear += lc.SubmitLastYear
	row.SubmitTotal += lc.SubmitTotal
	row.AcTotal += lc.AcTotal
}

// GetPeriodCount 获取时间段统计数据。
//
// submit_logs 只用 1 条 FILTER 聚合 SQL，叠加力扣双汇总表极轻查询；DB 出错直接返回 err，
// 绝不吞成 0 —— 该结果是 Redis 缓存写入源，吞错会把假 0 缓存 1 分钟（API-01）。
func (d *StatisticDal) GetPeriodCount(userId int64) (PeriodSubmitCount, PeriodAcCount, error) {
	now := statisticNow()
	query, args := PeriodCountSQL(userId, now)
	var row periodCountRow
	if err := d.db.Raw(query, args...).Scan(&row).Error; err != nil {
		return PeriodSubmitCount{}, PeriodAcCount{}, fmt.Errorf("查询时间段统计失败: %w", err)
	}
	lcQuery, lcArgs := PeriodLeetCodeAggregateSQL(userId, now)
	var lc lcPeriodAggRow
	if err := d.db.Raw(lcQuery, lcArgs...).Scan(&lc).Error; err != nil {
		return PeriodSubmitCount{}, PeriodAcCount{}, fmt.Errorf("查询力扣汇总统计失败: %w", err)
	}
	row.addLeetCodeAgg(lc)
	return row.submitCount(), row.acCount(), nil
}

func (d *StatisticDal) GetPlatformPeriodCount(userId int64, platforms []string) ([]PlatformPeriodCount, error) {
	now := statisticNow()
	window := periodCountWindowsAt(now)

	type platformPeriodRow struct {
		Platform        string
		SubmitToday     int64
		SubmitThisWeek  int64
		SubmitLastWeek  int64
		SubmitThisMonth int64
		SubmitLastMonth int64
		SubmitThisYear  int64
		SubmitLastYear  int64
		SubmitTotal     int64
		AcToday         int64
		AcThisWeek      int64
		AcLastWeek      int64
		AcThisMonth     int64
		AcLastMonth     int64
		AcThisYear      int64
		AcLastYear      int64
		AcTotal         int64
	}

	query := d.db.Table("submit_logs").Where("platform IN ?", platforms)
	if userId != -1 {
		query = query.Where("user_id = ?", userId)
	}

	var rows []platformPeriodRow
	err := query.Select(`
		platform,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_today,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_week,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_week,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_month,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_month,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_year,
		COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_year,
		COUNT(*) AS submit_total,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_today,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_week,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_week,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_month,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_month,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_year,
		COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_year,
		COUNT(DISTINCT CASE WHEN `+acCondition+` THEN `+acDistinctKey+` END) AS ac_total
	`,
		window.TodayStart, window.Now,
		window.ThisWeekStart, window.Now,
		window.LastWeekStart, window.ThisWeekStart,
		window.ThisMonthStart, window.Now,
		window.LastMonthStart, window.ThisMonthStart,
		window.ThisYearStart, window.Now,
		window.LastYearStart, window.ThisYearStart,
		window.TodayStart, window.Now,
		window.ThisWeekStart, window.Now,
		window.LastWeekStart, window.ThisWeekStart,
		window.ThisMonthStart, window.Now,
		window.LastMonthStart, window.ThisMonthStart,
		window.ThisYearStart, window.Now,
		window.LastYearStart, window.ThisYearStart,
	).Group("platform").Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	rowByPlatform := make(map[string]platformPeriodRow, len(rows))
	for _, row := range rows {
		rowByPlatform[row.Platform] = row
	}

	// 若请求包含 LeetCode，用零假行双汇总表替换其提交周期、生涯总提交与生涯总 AC，
	// 时间窗 AC（ac_today..ac_last_year）保留 submit_logs 中的真实近期 AC 统计。
	hasLeetCode := false
	for _, p := range platforms {
		if p == leetCodePlatformName {
			hasLeetCode = true
			break
		}
	}
	if hasLeetCode {
		lcQuery, lcArgs := PeriodLeetCodeAggregateSQL(userId, now)
		var lc lcPeriodAggRow
		if err := d.db.Raw(lcQuery, lcArgs...).Scan(&lc).Error; err != nil {
			return nil, fmt.Errorf("查询力扣平台周期汇总失败: %w", err)
		}
		lcRow := rowByPlatform[leetCodePlatformName]
		lcRow.Platform = leetCodePlatformName
		lcRow.SubmitToday = lc.SubmitToday
		lcRow.SubmitThisWeek = lc.SubmitThisWeek
		lcRow.SubmitLastWeek = lc.SubmitLastWeek
		lcRow.SubmitThisMonth = lc.SubmitThisMonth
		lcRow.SubmitLastMonth = lc.SubmitLastMonth
		lcRow.SubmitThisYear = lc.SubmitThisYear
		lcRow.SubmitLastYear = lc.SubmitLastYear
		lcRow.SubmitTotal = lc.SubmitTotal
		lcRow.AcTotal = lc.AcTotal
		rowByPlatform[leetCodePlatformName] = lcRow
	}

	result := make([]PlatformPeriodCount, 0, len(platforms))
	for _, platform := range platforms {
		row := rowByPlatform[platform]
		result = append(result, PlatformPeriodCount{
			Platform: platform,
			Submit: PeriodSubmitCount{
				Today:     row.SubmitToday,
				ThisWeek:  row.SubmitThisWeek,
				LastWeek:  row.SubmitLastWeek,
				ThisMonth: row.SubmitThisMonth,
				LastMonth: row.SubmitLastMonth,
				ThisYear:  row.SubmitThisYear,
				LastYear:  row.SubmitLastYear,
				Total:     row.SubmitTotal,
			},
			Ac: PeriodAcCount{
				Today:     row.AcToday,
				ThisWeek:  row.AcThisWeek,
				LastWeek:  row.AcLastWeek,
				ThisMonth: row.AcThisMonth,
				LastMonth: row.AcLastMonth,
				ThisYear:  row.AcThisYear,
				LastYear:  row.AcLastYear,
				Total:     row.AcTotal,
			},
		})
	}
	return result, nil
}

func (d *StatisticDal) GetTeamPeriodCount(userIds []int64) ([]TeamMemberPeriodCount, error) {
	now := statisticNow()
	window := periodCountWindowsAt(now)

	type teamPeriodRow struct {
		UserID          int64
		SubmitToday     int64
		SubmitThisWeek  int64
		SubmitLastWeek  int64
		SubmitThisMonth int64
		SubmitLastMonth int64
		SubmitThisYear  int64
		SubmitLastYear  int64
		SubmitTotal     int64
		AcToday         int64
		AcThisWeek      int64
		AcLastWeek      int64
		AcThisMonth     int64
		AcLastMonth     int64
		AcThisYear      int64
		AcLastYear      int64
		AcTotal         int64
		WaTotal         int64
	}

	var rows []teamPeriodRow
	err := d.db.Table("submit_logs").
		Where("user_id IN ?", userIds).
		Select(`
			user_id,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_today,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_this_week,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_last_week,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_this_month,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_last_month,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_this_year,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+` AND time >= ? AND time < ?) AS submit_last_year,
			COUNT(*) FILTER (WHERE `+nonLeetCodeCondition+`) AS submit_total,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_today,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_week,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_week,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_month,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_month,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_this_year,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND time >= ? AND time < ? THEN `+acDistinctKey+` END) AS ac_last_year,
			COUNT(DISTINCT CASE WHEN `+acCondition+` AND `+nonLeetCodeCondition+` THEN `+acDistinctKey+` END) AS ac_total,
			COUNT(*) FILTER (WHERE verdict = 'WA') AS wa_total
		`,
			window.TodayStart, window.Now,
			window.ThisWeekStart, window.Now,
			window.LastWeekStart, window.ThisWeekStart,
			window.ThisMonthStart, window.Now,
			window.LastMonthStart, window.ThisMonthStart,
			window.ThisYearStart, window.Now,
			window.LastYearStart, window.ThisYearStart,
			window.TodayStart, window.Now,
			window.ThisWeekStart, window.Now,
			window.LastWeekStart, window.ThisWeekStart,
			window.ThisMonthStart, window.Now,
			window.LastMonthStart, window.ThisMonthStart,
			window.ThisYearStart, window.Now,
			window.LastYearStart, window.ThisYearStart,
		).
		Group("user_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	rowByUserID := make(map[int64]teamPeriodRow, len(rows))
	for _, row := range rows {
		rowByUserID[row.UserID] = row
	}

	// 叠加团队成员的力扣每日提交与生涯汇总
	if len(userIds) > 0 {
		today := window.TodayStart.Format(statisticDateLayout)
		tomorrow := window.TomorrowStart.Format(statisticDateLayout)
		thisWeek := window.ThisWeekStart.Format(statisticDateLayout)
		lastWeek := window.LastWeekStart.Format(statisticDateLayout)
		thisMonth := window.ThisMonthStart.Format(statisticDateLayout)
		lastMonth := window.LastMonthStart.Format(statisticDateLayout)
		thisYear := window.ThisYearStart.Format(statisticDateLayout)
		lastYear := window.LastYearStart.Format(statisticDateLayout)

		type teamLCDailyRow struct {
			UserID          int64 `gorm:"column:user_id"`
			SubmitToday     int64 `gorm:"column:submit_today"`
			SubmitThisWeek  int64 `gorm:"column:submit_this_week"`
			SubmitLastWeek  int64 `gorm:"column:submit_last_week"`
			SubmitThisMonth int64 `gorm:"column:submit_this_month"`
			SubmitLastMonth int64 `gorm:"column:submit_last_month"`
			SubmitThisYear  int64 `gorm:"column:submit_this_year"`
			SubmitLastYear  int64 `gorm:"column:submit_last_year"`
		}
		var lcDailyRows []teamLCDailyRow
		if err := d.db.Table("user_platform_daily_stats").
			Where("platform = 'LeetCode' AND user_id IN ?", userIds).
			Select(`
				user_id,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_today,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_week,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_week,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_month,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_month,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_this_year,
				COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_last_year
			`,
				today, tomorrow,
				thisWeek, tomorrow,
				lastWeek, thisWeek,
				thisMonth, tomorrow,
				lastMonth, thisMonth,
				thisYear, tomorrow,
				lastYear, thisYear,
			).
			Group("user_id").
			Scan(&lcDailyRows).Error; err != nil {
			return nil, fmt.Errorf("查询团队力扣日历统计失败: %w", err)
		}
		for _, lc := range lcDailyRows {
			r := rowByUserID[lc.UserID]
			r.UserID = lc.UserID
			r.SubmitToday += lc.SubmitToday
			r.SubmitThisWeek += lc.SubmitThisWeek
			r.SubmitLastWeek += lc.SubmitLastWeek
			r.SubmitThisMonth += lc.SubmitThisMonth
			r.SubmitLastMonth += lc.SubmitLastMonth
			r.SubmitThisYear += lc.SubmitThisYear
			r.SubmitLastYear += lc.SubmitLastYear
			rowByUserID[lc.UserID] = r
		}

		type teamLCLifetimeRow struct {
			UserID      int64 `gorm:"column:user_id"`
			SubmitTotal int64 `gorm:"column:submit_total"`
			AcTotal     int64 `gorm:"column:ac_total"`
		}
		var lcLifeRows []teamLCLifetimeRow
		if err := d.db.Raw(`
			WITH ups AS (
				SELECT user_id, total_submits, total_ac
				FROM user_platform_stats
				WHERE platform = 'LeetCode' AND user_id IN ?
			),
			lc_solved AS (
				SELECT user_id, COUNT(*) AS solved_cnt
				FROM user_solved_problems
				WHERE platform = 'LeetCode' AND user_id IN ?
				GROUP BY user_id
			)
			SELECT
				COALESCE(ups.user_id, lc_solved.user_id) AS user_id,
				COALESCE(ups.total_submits, 0) AS submit_total,
				GREATEST(COALESCE(ups.total_ac, 0), COALESCE(lc_solved.solved_cnt, 0)) AS ac_total
			FROM ups
			FULL OUTER JOIN lc_solved ON lc_solved.user_id = ups.user_id
		`, userIds, userIds).Scan(&lcLifeRows).Error; err != nil {
			return nil, fmt.Errorf("查询团队力扣生涯汇总失败: %w", err)
		}
		for _, lc := range lcLifeRows {
			r := rowByUserID[lc.UserID]
			r.UserID = lc.UserID
			r.SubmitTotal += lc.SubmitTotal
			r.AcTotal += lc.AcTotal
			rowByUserID[lc.UserID] = r
		}
	}

	result := make([]TeamMemberPeriodCount, 0, len(userIds))
	for _, userId := range userIds {
		row := rowByUserID[userId]
		result = append(result, TeamMemberPeriodCount{
			UserID: userId,
			Submit: PeriodSubmitCount{
				Today:     row.SubmitToday,
				ThisWeek:  row.SubmitThisWeek,
				LastWeek:  row.SubmitLastWeek,
				ThisMonth: row.SubmitThisMonth,
				LastMonth: row.SubmitLastMonth,
				ThisYear:  row.SubmitThisYear,
				LastYear:  row.SubmitLastYear,
				Total:     row.SubmitTotal,
			},
			Ac: PeriodAcCount{
				Today:     row.AcToday,
				ThisWeek:  row.AcThisWeek,
				LastWeek:  row.AcLastWeek,
				ThisMonth: row.AcThisMonth,
				LastMonth: row.AcLastMonth,
				ThisYear:  row.AcThisYear,
				LastYear:  row.AcLastYear,
				Total:     row.AcTotal,
			},
			WaTotal: row.WaTotal,
		})
	}
	return result, nil
}

// getWeekStart 获取本周周一 00:00:00
func getWeekStart(t time.Time) time.Time {
	weekday := t.Weekday()
	if weekday == time.Sunday {
		weekday = 7
	}
	days := int(weekday - time.Monday)
	start := t.AddDate(0, 0, -days)
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
}
