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

// HeatmapQuerySQL 构造热力图查询 SQL（docs/06 §5.1 第 2 点）：
//   - 时间窗口由 Go 按 Asia/Shanghai 换算为 timestamptz 参数，跨时区部署口径一致；
//   - 分组表达式显式 AT TIME ZONE 'Asia/Shanghai'，不依赖 PG 会话时区；
//   - SQL 只返回有提交的天，0 值天由 Go 层 buildHeatmapSeries 补齐，
//     删掉原来 generate_series 逐日 LEFT JOIN 大范围提交表的写法。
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
		counts[strings.TrimSpace(row.Day)] = row.Cnt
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
const acDistinctKey = "user_id::text || '|' || platform || '|' || problem_key"

// periodCountWindows 时间段统计的自然日/周/月/年窗口（统一 Asia/Shanghai）。
type periodCountWindows struct {
	TodayStart     time.Time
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
//   - userId == -1 表示全站，只扫描 time 索引聚合，仍是一条 SQL。
func PeriodCountSQL(userId int64, now time.Time) (string, []any) {
	window := periodCountWindowsAt(now)

	var builder strings.Builder
	builder.WriteString(`
SELECT
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_today,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_week,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_week,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_month,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_month,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_this_year,
	COUNT(*) FILTER (WHERE time >= ? AND time < ?) AS submit_last_year,
	COUNT(*) AS submit_total,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_today,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_week,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_week,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_month,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_month,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_this_year,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` AND time >= ? AND time < ? THEN ` + acDistinctKey + ` END) AS ac_last_year,
	COUNT(DISTINCT CASE WHEN ` + acCondition + ` THEN ` + acDistinctKey + ` END) AS ac_total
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

// GetPeriodCount 获取时间段统计数据。
//
// 只用 1 条 FILTER 聚合 SQL 完成 16 个时间窗口的统计；DB 出错直接返回 err，
// 绝不吞成 0 —— 该结果是 Redis 缓存写入源，吞错会把假 0 缓存 1 分钟（API-01）。
func (d *StatisticDal) GetPeriodCount(userId int64) (PeriodSubmitCount, PeriodAcCount, error) {
	query, args := PeriodCountSQL(userId, statisticNow())
	var row periodCountRow
	if err := d.db.Raw(query, args...).Scan(&row).Error; err != nil {
		return PeriodSubmitCount{}, PeriodAcCount{}, fmt.Errorf("查询时间段统计失败: %w", err)
	}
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
	window := periodCountWindowsAt(statisticNow())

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
			COUNT(DISTINCT CASE WHEN `+acCondition+` THEN `+acDistinctKey+` END) AS ac_total,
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
