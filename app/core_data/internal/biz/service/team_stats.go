package service

// 团队统计所需的用户维度 AC 快照（contracts.CoreBridge.GetUserACStats 的实现）。
//
// 为什么放在 core_data：submit_logs / user_solved_problems / user_platform_stats /
// user_platform_daily_stats 都是 core_data 专属表，app/user 不能直接查
// （app/common/contracts/boundary_test.go 会拦）。user 模块只拿到聚合后的最小字段，
// 团队合计/人均/活跃人数在 user 侧按成员集合聚合。
//
// 口径与排行榜（app/core_data/internal/service/ranking.go）一致：
//   - TotalAC：非力扣 = user_solved_problems 行数；力扣 = GREATEST(汇总表 total_ac, 明细行数)；
//   - WeekAC：本周（Asia/Shanghai 周一 00:00 起）submit_logs 中 verdict=AC 的
//     (platform, problem_key) 去重数；
//   - WeekSubmit：本周提交数 = submit_logs 非力扣行数 + 力扣日汇总 submit_cnt，用于判定「本周活跃」。

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/app/common/contracts"

	"gorm.io/gorm"
)

// teamStatTimezone 与全站统计口径一致：时区统一 Asia/Shanghai。
const teamStatTimezone = "Asia/Shanghai"

// teamStatLocation 返回 Asia/Shanghai 时区（加载失败时回退固定 +8，避免进程起不来）。
func teamStatLocation() *time.Location {
	loc, err := time.LoadLocation(teamStatTimezone)
	if err != nil {
		loc = time.FixedZone(teamStatTimezone, 8*60*60)
	}
	return loc
}

// teamStatNow 取 Asia/Shanghai 当前时间（独立实现，避免跨文件依赖测试辅助函数）。
func teamStatNow() time.Time {
	return time.Now().In(teamStatLocation())
}

// teamStatWeekStart 取本周一 00:00（周日视为一周最后一天，与排行榜同口径）。
func teamStatWeekStart(t time.Time) time.Time {
	weekday := t.Weekday()
	if weekday == time.Sunday {
		weekday = 7
	}
	days := int(weekday - time.Monday)
	start := t.AddDate(0, 0, -days)
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
}

// teamStatWeekDateRange 返回力扣「日汇总表」的本周日期区间 [startDate, endDate)：
// stat_date 是上海自然日，本周已走过 today 即 endDate = 明天。
func teamStatWeekDateRange(now time.Time) (startDate, endDate string) {
	weekStart := teamStatWeekStart(now)
	tomorrow := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	return weekStart.Format("2006-01-02"), tomorrow.Format("2006-01-02")
}

// userTotalACRow / userWeekACRow 是两条聚合 SQL 的扫描目标。
type userTotalACRow struct {
	UserID  int64 `gorm:"column:user_id"`
	TotalAC int64 `gorm:"column:total_ac"`
}

type userWeekACRow struct {
	UserID     int64 `gorm:"column:user_id"`
	WeekAC     int64 `gorm:"column:week_ac"`
	WeekSubmit int64 `gorm:"column:week_submit"`
}

// GetUserACStats 批量返回用户 AC 统计；不存在的用户返回零值（成员行可能指向已删号用户）。
// 只读、无缓存：团队详情页最多 10 个成员，两条按 user_id 过滤的聚合 SQL 足够快。
func GetUserACStats(ctx context.Context, db *gorm.DB, userIDs []int64, now time.Time) (map[int64]contracts.UserACStat, error) {
	result := make(map[int64]contracts.UserACStat, len(userIDs))
	if db == nil || len(userIDs) == 0 {
		return result, nil
	}
	ids := uniquePositiveIDs(userIDs)
	if len(ids) == 0 {
		return result, nil
	}
	for _, id := range ids {
		result[id] = contracts.UserACStat{UserID: id}
	}
	// 统一按 Asia/Shanghai 归算自然周边界：调用方传 UTC 时间也不会把「本周」错位 8 小时。
	now = now.In(teamStatLocation())

	weekStart := teamStatWeekStart(now)
	startDate, endDate := teamStatWeekDateRange(now)

	// 1. 生涯 AC：非力扣明细行数 + 力扣 GREATEST(汇总, 明细)，与排行榜 acCount 同口径。
	const totalSQL = `WITH solved AS (
	SELECT user_id,
	       COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS non_lc_ac,
	       COUNT(*) FILTER (WHERE platform = 'LeetCode') AS lc_ac
	  FROM user_solved_problems
	 WHERE user_id IN ?
	 GROUP BY user_id
), lc_stats AS (
	SELECT user_id, total_ac
	  FROM user_platform_stats
	 WHERE platform = 'LeetCode' AND user_id IN ?
)
SELECT u.id AS user_id,
       COALESCE(solved.non_lc_ac, 0) + GREATEST(COALESCE(lc_stats.total_ac, 0), COALESCE(solved.lc_ac, 0)) AS total_ac
  FROM users u
  LEFT JOIN solved ON solved.user_id = u.id
  LEFT JOIN lc_stats ON lc_stats.user_id = u.id
 WHERE u.id IN ?`
	var totalRows []userTotalACRow
	if err := db.WithContext(ctx).Raw(totalSQL, ids, ids, ids).Scan(&totalRows).Error; err != nil {
		return nil, fmt.Errorf("查询用户生涯 AC 失败: %w", err)
	}
	for _, row := range totalRows {
		stat := result[row.UserID]
		stat.TotalAC = row.TotalAC
		result[row.UserID] = stat
	}

	// 2. 本周 AC / 本周提交：submit_logs 窗口 + 力扣日汇总（日汇总只有提交数，没有 AC 数）。
	const weekSQL = `WITH submit_agg AS (
	SELECT user_id,
	       COUNT(DISTINCT (platform, problem_key)) FILTER (WHERE verdict = 'AC') AS week_ac,
	       COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS week_submit
	  FROM submit_logs
	 WHERE user_id IN ? AND time >= ? AND time < ?
	 GROUP BY user_id
), lc_week AS (
	SELECT user_id, COALESCE(SUM(submit_cnt), 0) AS lc_week_submit
	  FROM user_platform_daily_stats
	 WHERE platform = 'LeetCode' AND user_id IN ?
	   AND stat_date >= ?::date AND stat_date < ?::date
	 GROUP BY user_id
)
SELECT u.id AS user_id,
       COALESCE(submit_agg.week_ac, 0) AS week_ac,
       COALESCE(submit_agg.week_submit, 0) + COALESCE(lc_week.lc_week_submit, 0) AS week_submit
  FROM users u
  LEFT JOIN submit_agg ON submit_agg.user_id = u.id
  LEFT JOIN lc_week ON lc_week.user_id = u.id
 WHERE u.id IN ?`
	var weekRows []userWeekACRow
	if err := db.WithContext(ctx).Raw(weekSQL, ids, weekStart, now, ids, startDate, endDate, ids).Scan(&weekRows).Error; err != nil {
		return nil, fmt.Errorf("查询用户本周 AC 失败: %w", err)
	}
	for _, row := range weekRows {
		stat := result[row.UserID]
		stat.WeekAC = row.WeekAC
		stat.WeekSubmit = row.WeekSubmit
		result[row.UserID] = stat
	}
	return result, nil
}

// uniquePositiveIDs 去重并丢弃非正数 ID（防御脏数据，避免 SQL IN 里出现 0）。
func uniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	result := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
	}
	return result
}
