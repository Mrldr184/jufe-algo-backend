package service

// 排行榜聚合 SQL（B5）。本文件只碰 core_data 自己的表：
// submit_logs / user_solved_problems / user_platform_stats / user_platform_daily_stats；
// 用户/班级/团队成员一律由 contracts.OrgBridge 提供 user_id 集合后下推到 CTE 的
// `WHERE user_id IN ?`，不 JOIN users/classes/teams。
//
// 索引与 EXPLAIN 要点（迁移 0011）：
//   - submit_logs 走 idx_submit_logs_user_time (user_id, time DESC)
//     INCLUDE (platform, verdict, problem_key) → 成员过滤后按用户索引区间扫，Index Only Scan；
//     0011 再补 verdict='AC' 的部分索引，进一步缩小本周 AC / 每日 AC 系列的扫描面；
//   - user_solved_problems 主键 (user_id, platform, problem_key) 天然按 user_id 前缀聚合；
//   - user_platform_stats 主键 (user_id, platform) 按用户直取生涯汇总；
//   - user_platform_daily_stats 主键 (user_id, platform, stat_date) 按用户+日期区间扫。
// 因此单个班级（≤300 人）/团队（≤10 人）的聚合是「成员数 × 索引点查」，不存在逐用户 N+1。

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// rankingUserRow 是用户完整周期统计 SQL 的扫描目标（列名由 GORM 按 snake_case 映射）。
type rankingUserRow struct {
	UserID          int64
	AcCount         int64
	SubmitCount     int64
	LastSubmitTime  int64
	SubmitToday     int64
	SubmitThisWeek  int64
	SubmitLastWeek  int64
	SubmitThisMonth int64
	SubmitLastMonth int64
	SubmitThisYear  int64
	SubmitLastYear  int64
	AcToday         int64
	AcThisWeek      int64
	AcLastWeek      int64
	AcThisMonth     int64
	AcLastMonth     int64
	AcThisYear      int64
	AcLastYear      int64
}

// rankingUserStat 单个用户的完整周期统计（user 榜行数据来源）。
type rankingUserStat struct {
	AcCount        int64
	SubmitCount    int64
	LastSubmitTime int64
	Period         *RankingPeriod
}

// rankingBasicRow 是「生涯 AC / 本周 AC / 最近提交」轻量聚合 SQL 的扫描目标
// （class/team 榜、班级详情成员表、班级团队列表共用）。
type rankingBasicRow struct {
	UserID         int64
	TotalAC        int64
	WeekAC         int64
	LastSubmitTime int64
}

// rankingBasicStat 轻量用户统计快照。
type rankingBasicStat struct {
	TotalAC        int64
	WeekAC         int64
	LastSubmitTime int64
}

// rankingDailyAcRow 每日 AC 合计扫描目标。
type rankingDailyAcRow struct {
	StatDate string
	AcCount  int64
}

// rankingDailyActiveRow 每日活跃人数扫描目标。
type rankingDailyActiveRow struct {
	StatDate    string
	ActiveUsers int64
}

// loadUserPeriodStats 批量加载用户 7 个时间窗的提交/AC 统计（mode=user）。
// 空成员集合直接返回空 map，不产生 SQL。
func (s *StatisticService) loadUserPeriodStats(ctx context.Context, userIDs []int64, now time.Time) (map[int64]rankingUserStat, error) {
	result := make(map[int64]rankingUserStat, len(userIDs))
	if s.data == nil || s.data.DB == nil || len(userIDs) == 0 {
		return result, nil
	}
	sql, args := buildRankingUserStatsSQL(now, userIDs)
	var rows []rankingUserRow
	if err := s.data.DB.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询用户排行统计失败: %w", err)
	}
	for _, row := range rows {
		result[row.UserID] = rankingUserStat{
			AcCount:        row.AcCount,
			SubmitCount:    row.SubmitCount,
			LastSubmitTime: row.LastSubmitTime,
			Period:         rankingPeriodFromRow(row),
		}
	}
	return result, nil
}

// loadBasicStats 批量加载「生涯 AC / 本周 AC / 最近提交时间」（class/team 榜与班级详情共用）。
func (s *StatisticService) loadBasicStats(ctx context.Context, userIDs []int64, now time.Time) (map[int64]rankingBasicStat, error) {
	result := make(map[int64]rankingBasicStat, len(userIDs))
	if s.data == nil || s.data.DB == nil || len(userIDs) == 0 {
		return result, nil
	}
	sql, args := buildRankingBasicStatsSQL(now, userIDs)
	var rows []rankingBasicRow
	if err := s.data.DB.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("查询用户 AC 统计失败: %w", err)
	}
	for _, row := range rows {
		result[row.UserID] = rankingBasicStat{
			TotalAC:        row.TotalAC,
			WeekAC:         row.WeekAC,
			LastSubmitTime: row.LastSubmitTime,
		}
	}
	return result, nil
}

// loadClassDaily 加载班级成员近 365 天的每日 AC 合计与活跃人数（零填充由调用方完成）。
func (s *StatisticService) loadClassDaily(ctx context.Context, userIDs []int64, start, end time.Time) (map[string]int64, map[string]int64, error) {
	acByDate := make(map[string]int64)
	activeByDate := make(map[string]int64)
	if s.data == nil || s.data.DB == nil || len(userIDs) == 0 {
		return acByDate, activeByDate, nil
	}
	acSQL, acArgs := buildClassDailyAcSQL(userIDs, start, end)
	var acRows []rankingDailyAcRow
	if err := s.data.DB.WithContext(ctx).Raw(acSQL, acArgs...).Scan(&acRows).Error; err != nil {
		return nil, nil, fmt.Errorf("查询班级每日 AC 失败: %w", err)
	}
	for _, row := range acRows {
		acByDate[row.StatDate] = row.AcCount
	}
	activeSQL, activeArgs := buildClassDailyActiveSQL(userIDs, start, end)
	var activeRows []rankingDailyActiveRow
	if err := s.data.DB.WithContext(ctx).Raw(activeSQL, activeArgs...).Scan(&activeRows).Error; err != nil {
		return nil, nil, fmt.Errorf("查询班级每日活跃失败: %w", err)
	}
	for _, row := range activeRows {
		activeByDate[row.StatDate] = row.ActiveUsers
	}
	return acByDate, activeByDate, nil
}

// buildRankingUserStatsSQL 构造用户榜 7 窗口聚合 SQL。
//
// 4 个 CTE 各自先把成员 user_id 集合下推（`WHERE user_id IN ?`），再 FULL JOIN 合并，
// 因此没有提交记录/没有绑定平台/只有力扣汇总的用户也能得到零值行（R19：零贡献成员也上榜）。
// 生涯 AC 口径：非力扣 = user_solved_problems 行数；力扣 = GREATEST(汇总 total_ac, 明细行数)，
// 与旧实现、首页平台详情、团队统计完全一致（禁止前端二次相加）。
func buildRankingUserStatsSQL(now time.Time, userIDs []int64) (string, []any) {
	windows := rankingWindows(now)
	tomorrowDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1).Format("2006-01-02")

	submitExprs := []string{"COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS submit_total"}
	submitArgs := make([]any, 0, len(windows)*2)
	for _, w := range windows {
		submitExprs = append(submitExprs, fmt.Sprintf(
			"COUNT(*) FILTER (WHERE platform <> 'LeetCode' AND time >= ? AND time < ?) AS submit_%s", w.suffix))
		submitArgs = append(submitArgs, w.start, w.end)
	}
	acExprs := make([]string, 0, len(windows))
	acArgs := make([]any, 0, len(windows)*2)
	for _, w := range windows {
		acExprs = append(acExprs, fmt.Sprintf(
			"COUNT(DISTINCT (platform, problem_key)) FILTER (WHERE verdict = 'AC' AND time >= ? AND time < ?) AS ac_%s", w.suffix))
		acArgs = append(acArgs, w.start, w.end)
	}
	// AC 窗口与提交窗口同属 submit_agg 一次扫描，必须在 MAX(time) 之前拼进同一 SELECT 列。
	submitExprs = append(submitExprs, acExprs...)
	submitExprs = append(submitExprs, "MAX(time) AS last_submit_time")

	lcDailyExprs := make([]string, 0, len(windows))
	lcDailyArgs := make([]any, 0, len(windows)*2)
	for _, w := range windows {
		endDate := w.end.Format("2006-01-02")
		if w.end.Equal(now) {
			endDate = tomorrowDate
		}
		lcDailyExprs = append(lcDailyExprs, fmt.Sprintf(
			"COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS lc_submit_%s",
			w.suffix))
		lcDailyArgs = append(lcDailyArgs, w.start.Format("2006-01-02"), endDate)
	}

	selectParts := []string{
		"COALESCE(s.user_id, d.user_id, l.user_id, v.user_id) AS user_id",
		"COALESCE(v.non_lc_ac, 0) + GREATEST(COALESCE(l.total_ac, 0), COALESCE(v.lc_ac, 0)) AS ac_count",
		"COALESCE(s.submit_total, 0) + COALESCE(l.total_submits, 0) AS submit_count",
		"COALESCE(EXTRACT(EPOCH FROM s.last_submit_time)::bigint, 0) AS last_submit_time",
	}
	for _, w := range windows {
		selectParts = append(selectParts, fmt.Sprintf(
			"COALESCE(s.submit_%s, 0) + COALESCE(d.lc_submit_%s, 0) AS submit_%s", w.suffix, w.suffix, w.suffix))
	}
	for _, w := range windows {
		selectParts = append(selectParts, fmt.Sprintf("COALESCE(s.ac_%s, 0) AS ac_%s", w.suffix, w.suffix))
	}

	sql := "WITH submit_agg AS (SELECT user_id, " + strings.Join(submitExprs, ", ") +
		" FROM submit_logs WHERE user_id IN ? GROUP BY user_id" +
		"), lc_daily AS (SELECT user_id, " + strings.Join(lcDailyExprs, ", ") +
		" FROM user_platform_daily_stats WHERE platform = 'LeetCode' AND user_id IN ? GROUP BY user_id" +
		"), lc_stats AS (SELECT user_id, total_submits, total_ac FROM user_platform_stats" +
		" WHERE platform = 'LeetCode' AND user_id IN ?" +
		"), solved AS (SELECT user_id," +
		" COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS non_lc_ac," +
		" COUNT(*) FILTER (WHERE platform = 'LeetCode') AS lc_ac" +
		" FROM user_solved_problems WHERE user_id IN ? GROUP BY user_id) " +
		"SELECT " + strings.Join(selectParts, ", ") +
		" FROM submit_agg s" +
		" FULL JOIN lc_daily d ON d.user_id = s.user_id" +
		" FULL JOIN lc_stats l ON l.user_id = COALESCE(s.user_id, d.user_id)" +
		" FULL JOIN solved v ON v.user_id = COALESCE(s.user_id, d.user_id, l.user_id)"

	// 参数顺序必须与 SQL 文本里 ? 的出现顺序一致：
	// submit 窗口 → AC 窗口 → submit_agg 的 IN → 力扣日汇总窗口 → lc_daily IN → lc_stats IN → solved IN。
	args := make([]any, 0, len(submitArgs)+len(acArgs)+len(lcDailyArgs)+4)
	args = append(args, submitArgs...)
	args = append(args, acArgs...)
	args = append(args, userIDs)
	args = append(args, lcDailyArgs...)
	args = append(args, userIDs, userIDs, userIDs)
	return sql, args
}

// buildRankingBasicStatsSQL 构造 class/team 榜与班级详情使用的轻量聚合 SQL：
// 生涯 AC（同 user 榜口径）+ 本周 AC（submit_logs 去重题数，同首页本周战报）+ 最近提交时间。
func buildRankingBasicStatsSQL(now time.Time, userIDs []int64) (string, []any) {
	weekStart := rankingWeekStart(now)
	sql := "WITH solved AS (SELECT user_id," +
		" COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS non_lc_ac," +
		" COUNT(*) FILTER (WHERE platform = 'LeetCode') AS lc_ac" +
		" FROM user_solved_problems WHERE user_id IN ? GROUP BY user_id" +
		"), lc_stats AS (SELECT user_id, total_ac FROM user_platform_stats" +
		" WHERE platform = 'LeetCode' AND user_id IN ?" +
		"), week AS (SELECT user_id," +
		" COUNT(DISTINCT (platform, problem_key)) AS week_ac" +
		" FROM submit_logs WHERE user_id IN ? AND verdict = 'AC' AND time >= ? AND time < ? GROUP BY user_id" +
		"), last_submit AS (SELECT user_id, MAX(time) AS last_submit_time" +
		" FROM submit_logs WHERE user_id IN ? GROUP BY user_id) " +
		"SELECT COALESCE(v.user_id, l.user_id, w.user_id, t.user_id) AS user_id," +
		" COALESCE(v.non_lc_ac, 0) + GREATEST(COALESCE(l.total_ac, 0), COALESCE(v.lc_ac, 0)) AS total_ac," +
		" COALESCE(w.week_ac, 0) AS week_ac," +
		" COALESCE(EXTRACT(EPOCH FROM t.last_submit_time)::bigint, 0) AS last_submit_time" +
		" FROM solved v" +
		" FULL JOIN lc_stats l ON l.user_id = v.user_id" +
		" FULL JOIN week w ON w.user_id = COALESCE(v.user_id, l.user_id)" +
		" FULL JOIN last_submit t ON t.user_id = COALESCE(v.user_id, l.user_id, w.user_id)"
	args := []any{userIDs, userIDs, userIDs, weekStart, now, userIDs}
	return sql, args
}

// buildClassDailyAcSQL 构造每日 AC 合计：按上海自然日统计成员 AC 的
// (user_id, platform, problem_key) 去重数（同一天同一题多 AC 只算 1 次/人）。
// 力扣无历史逐日 AC，只能依赖 submit_logs 里抓到的真实明细，历史日序列不保证完整（与本周 AC 口径一致）。
func buildClassDailyAcSQL(userIDs []int64, start, end time.Time) (string, []any) {
	// 注意：verdict='AC' 必须写在 WHERE 里（而不是聚合 FILTER），这样规划器才能匹配
	// 0011 的 AC 部分索引 idx_submit_logs_user_time_ac，只扫 AC 子集且 Index Only Scan。
	sql := "SELECT to_char((time AT TIME ZONE 'Asia/Shanghai')::date, 'YYYY-MM-DD') AS stat_date," +
		" COUNT(DISTINCT (user_id, platform, problem_key)) AS ac_count" +
		" FROM submit_logs WHERE user_id IN ? AND verdict = 'AC' AND time >= ? AND time < ?" +
		" GROUP BY 1 ORDER BY 1"
	return sql, []any{userIDs, start, end}
}

// buildClassDailyActiveSQL 构造每日活跃人数：submit_logs 有任意提交 ∪ 力扣日汇总 submit_cnt>0
// 的用户按上海自然日去重（UNION 天然去重，避免同一用户同一天两个来源重复计数）。
func buildClassDailyActiveSQL(userIDs []int64, start, end time.Time) (string, []any) {
	startDate := start.Format("2006-01-02")
	endDate := end.Format("2006-01-02")
	sql := "WITH daily AS (" +
		"SELECT (time AT TIME ZONE 'Asia/Shanghai')::date AS stat_date, user_id" +
		" FROM submit_logs WHERE user_id IN ? AND time >= ? AND time < ?" +
		" UNION " +
		"SELECT stat_date, user_id FROM user_platform_daily_stats" +
		" WHERE platform = 'LeetCode' AND user_id IN ?" +
		" AND stat_date >= ?::date AND stat_date < ?::date AND submit_cnt > 0" +
		") SELECT to_char(stat_date, 'YYYY-MM-DD') AS stat_date, COUNT(DISTINCT user_id) AS active_users" +
		" FROM daily GROUP BY stat_date ORDER BY stat_date"
	args := []any{userIDs, start, end, userIDs, startDate, endDate}
	return sql, args
}
