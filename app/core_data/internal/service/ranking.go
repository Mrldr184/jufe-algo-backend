package service

// 批量排行榜接口（docs/06 §5.1 第 5 点 / BIZ-03 / API-10）。
//
// 背景：旧前端 Statistics.vue 为每个用户单独请求 /v1/core/statistic/period，
// 用户数 N 即 N 次请求（外加逐团队 detail 请求），属典型 N+1；本文件用一条
// 聚合 SQL 一次算出全站用户/团队排名，前端整表只发 1 次请求。
//
// 统计口径（与旧 GetPeriodCount 保持一致，时区统一 Asia/Shanghai）：
//   - acCount：user_solved_problems 行数（user_id+platform+problem_key 唯一）；
//   - submitCount：submit_logs 行数；
//   - period.submit.*：各时间窗内提交数；
//   - period.ac.*：各时间窗内 verdict='AC' 的 (platform, problem_key) 去重数，
//     与 GetPeriodCount 的 COUNT(DISTINCT user|platform|problem_key) 口径等价（按用户分组后）。
//
// 排序稳定：acCount DESC, userId/groupId ASC；pageSize∈[1,50]。
// 缓存：60s finite TTL（key 含 mode/page/pageSize），由 common/data 的缓存原语统一单飞。

import (
	"context"
	"fmt"
	"strings"
	"time"

	data2 "cwxu-algo/app/common/data"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

const (
	// rankingModeUser 用户排名；rankingModeTeam 团队排名。
	rankingModeUser = "user"
	rankingModeTeam = "team"

	defaultRankingPageSize = 10
	maxRankingPageSize     = 50
	// maxRankingPage 防止恶意超大 page 造成超大 OFFSET。
	maxRankingPage = 100000

	// rankingCacheTTL 排行数据缓存时间（有限 TTL，避免全表聚合被连续打穿）。
	rankingCacheTTL = time.Minute

	// rankingExcludedUsername 排除系统管理员账号（与旧前端"用户排名不展示 admin"口径一致）。
	rankingExcludedUsername = "admin"
)

// RankingCount 单个时间维度的统计值（字段与 CoreStatisticPeriodItem 对齐）。
type RankingCount struct {
	Today     int64 `json:"today"`
	ThisWeek  int64 `json:"thisWeek"`
	LastWeek  int64 `json:"lastWeek"`
	ThisMonth int64 `json:"thisMonth"`
	LastMonth int64 `json:"lastMonth"`
	ThisYear  int64 `json:"thisYear"`
	LastYear  int64 `json:"lastYear"`
	Total     int64 `json:"total"`
}

// RankingPeriod 用户周期统计（与 /statistic/period 的 data 结构一致，前端状态徽章直接复用）。
type RankingPeriod struct {
	Submit RankingCount `json:"submit"`
	Ac     RankingCount `json:"ac"`
}

// RankingRow 排行榜行。用户模式填 UserID/Username/GroupID/Period；团队模式填 GroupID/GroupName/Members。
type RankingRow struct {
	ID             int64          `json:"id"`
	UserID         int64          `json:"userId,omitempty"`
	Username       string         `json:"username,omitempty"`
	Name           string         `json:"name"`
	Avatar         string         `json:"avatar"`
	GroupID        int64          `json:"groupId"`
	GroupName      string         `json:"groupName,omitempty"`
	Describe       string         `json:"describe,omitempty"`
	AcCount        int64          `json:"acCount"`
	SubmitCount    int64          `json:"submitCount"`
	LastSubmitTime int64          `json:"lastSubmitTime"`
	Members        int64          `json:"members"`
	Period         *RankingPeriod `json:"period,omitempty"`
}

// RankingData 排行榜分页数据。
type RankingData struct {
	Mode     string       `json:"mode"`
	Page     int64        `json:"page"`
	PageSize int64        `json:"pageSize"`
	Total    int64        `json:"total"`
	List     []RankingRow `json:"list"`
}

// RankingResponse 排行榜接口响应。
type RankingResponse struct {
	Code    int64       `json:"code"`
	Message string      `json:"message"`
	Data    RankingData `json:"data"`
}

// rankingWindow 一个统计时间窗 [start, end)。
type rankingWindow struct {
	suffix string
	start  time.Time
	end    time.Time
}

// rankingNow 取 Asia/Shanghai 当前时间（与 dal.statisticNow 语义一致；不跨包依赖 F1 文件）。
func rankingNow() time.Time {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("Asia/Shanghai", 8*60*60)
	}
	return time.Now().In(loc)
}

// rankingWeekStart 取本周一 00:00（周日视为一周最后一天）。
func rankingWeekStart(t time.Time) time.Time {
	weekday := t.Weekday()
	if weekday == time.Sunday {
		weekday = 7
	}
	days := int(weekday - time.Monday)
	start := t.AddDate(0, 0, -days)
	return time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
}

// rankingWindows 返回 7 个统计时间窗（顺序与前端 PeriodItem 字段一致）。
func rankingWindows(now time.Time) []rankingWindow {
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	thisWeekStart := rankingWeekStart(now)
	lastWeekStart := thisWeekStart.Add(-7 * 24 * time.Hour)
	thisMonthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	lastMonthStart := thisMonthStart.AddDate(0, -1, 0)
	thisYearStart := time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())
	lastYearStart := thisYearStart.AddDate(-1, 0, 0)
	return []rankingWindow{
		{suffix: "today", start: todayStart, end: now},
		{suffix: "this_week", start: thisWeekStart, end: now},
		{suffix: "last_week", start: lastWeekStart, end: thisWeekStart},
		{suffix: "this_month", start: thisMonthStart, end: now},
		{suffix: "last_month", start: lastMonthStart, end: thisMonthStart},
		{suffix: "this_year", start: thisYearStart, end: now},
		{suffix: "last_year", start: lastYearStart, end: thisYearStart},
	}
}

// normalizeRankingMode 归一化排名模式，非法值返回 400。
func normalizeRankingMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", rankingModeUser:
		return rankingModeUser, nil
	case rankingModeTeam:
		return rankingModeTeam, nil
	default:
		return "", errors.BadRequest("参数错误", "mode 仅支持 user/team")
	}
}

// normalizeRankingPagination 收敛分页参数：page>=1 且不超过 maxRankingPage，pageSize∈[1,50]。
func normalizeRankingPagination(page, pageSize int64) (int64, int64) {
	if page < 1 {
		page = 1
	}
	if page > maxRankingPage {
		page = maxRankingPage
	}
	if pageSize < 1 {
		pageSize = defaultRankingPageSize
	}
	if pageSize > maxRankingPageSize {
		pageSize = maxRankingPageSize
	}
	return page, pageSize
}

// rankingCacheKey 排行缓存 key：包含模式与分页，保证不同页互不串数据。
func rankingCacheKey(mode string, page, pageSize int64) string {
	return fmt.Sprintf("statistic:ranking:v1:%s:%d:%d", mode, page, pageSize)
}

// rankingUserRow 是用户排名 SQL 的扫描目标（列名映射由 gorm 完成）。
type rankingUserRow struct {
	UserID          int64
	Username        string
	Name            string
	Avatar          string
	GroupID         int64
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

// buildRankingUserSQL 构造用户排名聚合 SQL 与参数。
// 一次扫描 submit_logs（走 idx_submit_logs_user_time 覆盖索引）与小表
// user_solved_problems / user_platform_stats / user_platform_daily_stats 后按 user 聚合，
// 再 JOIN users 输出分页结果，避免 N+1，且力扣严格按 GREATEST(total_ac, lc_ac) 去重不双计。
func buildRankingUserSQL(now time.Time, page, pageSize int64) (string, []any) {
	windows := rankingWindows(now)
	tomorrowDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1).Format("2006-01-02")

	submitArgs := make([]any, 0, len(windows)*2)
	acArgs := make([]any, 0, len(windows)*2)
	lcDailyArgs := make([]any, 0, len(windows)*2)
	submitExprs := make([]string, 0, len(windows))
	acExprs := make([]string, 0, len(windows))
	lcDailyExprs := make([]string, 0, len(windows))
	for _, w := range windows {
		submitExprs = append(submitExprs, fmt.Sprintf(
			"COUNT(*) FILTER (WHERE platform <> 'LeetCode' AND time >= ? AND time < ?) AS submit_%s", w.suffix))
		acExprs = append(acExprs, fmt.Sprintf(
			"COUNT(DISTINCT (platform, problem_key)) FILTER (WHERE verdict = 'AC' AND time >= ? AND time < ?) AS ac_%s",
			w.suffix))
		lcDailyExprs = append(lcDailyExprs, fmt.Sprintf(
			"COALESCE(SUM(submit_cnt) FILTER (WHERE stat_date >= ?::date AND stat_date < ?::date), 0) AS submit_%s",
			w.suffix))
		submitArgs = append(submitArgs, w.start, w.end)
		acArgs = append(acArgs, w.start, w.end)
		endDate := w.end.Format("2006-01-02")
		if w.end.Equal(now) {
			endDate = tomorrowDate
		}
		lcDailyArgs = append(lcDailyArgs, w.start.Format("2006-01-02"), endDate)
	}
	args := make([]any, 0, len(submitArgs)+len(acArgs)+len(lcDailyArgs)+3)
	args = append(args, submitArgs...)
	args = append(args, acArgs...)
	args = append(args, lcDailyArgs...)
	args = append(args, rankingExcludedUsername, pageSize, (page-1)*pageSize)

	sql := "WITH submit_agg AS (" +
		"SELECT user_id, COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS submit_total, " +
		strings.Join(submitExprs, ", ") + ", " +
		strings.Join(acExprs, ", ") + ", " +
		"MAX(time) AS last_submit_time " +
		"FROM submit_logs GROUP BY user_id" +
		"), lc_daily AS (" +
		"SELECT user_id, " + strings.Join(lcDailyExprs, ", ") + " " +
		"FROM user_platform_daily_stats WHERE platform = 'LeetCode' GROUP BY user_id" +
		"), lc_stats AS (" +
		"SELECT user_id, total_submits, total_ac FROM user_platform_stats WHERE platform = 'LeetCode'" +
		"), solved AS (" +
		"SELECT user_id, " +
		"COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS non_lc_ac, " +
		"COUNT(*) FILTER (WHERE platform = 'LeetCode') AS lc_ac " +
		"FROM user_solved_problems GROUP BY user_id" +
		") " +
		"SELECT u.id AS user_id, u.username, u.name, u.avatar, u.group_id, " +
		"COALESCE(solved.non_lc_ac, 0) + GREATEST(COALESCE(lc_stats.total_ac, 0), COALESCE(solved.lc_ac, 0)) AS ac_count, " +
		"COALESCE(submit_agg.submit_total, 0) + COALESCE(lc_stats.total_submits, 0) AS submit_count, " +
		"COALESCE(EXTRACT(EPOCH FROM submit_agg.last_submit_time)::bigint, 0) AS last_submit_time, " +
		"COALESCE(submit_agg.submit_today, 0) + COALESCE(lc_daily.submit_today, 0) AS submit_today, " +
		"COALESCE(submit_agg.submit_this_week, 0) + COALESCE(lc_daily.submit_this_week, 0) AS submit_this_week, " +
		"COALESCE(submit_agg.submit_last_week, 0) + COALESCE(lc_daily.submit_last_week, 0) AS submit_last_week, " +
		"COALESCE(submit_agg.submit_this_month, 0) + COALESCE(lc_daily.submit_this_month, 0) AS submit_this_month, " +
		"COALESCE(submit_agg.submit_last_month, 0) + COALESCE(lc_daily.submit_last_month, 0) AS submit_last_month, " +
		"COALESCE(submit_agg.submit_this_year, 0) + COALESCE(lc_daily.submit_this_year, 0) AS submit_this_year, " +
		"COALESCE(submit_agg.submit_last_year, 0) + COALESCE(lc_daily.submit_last_year, 0) AS submit_last_year, " +
		"COALESCE(submit_agg.ac_today, 0) AS ac_today, " +
		"COALESCE(submit_agg.ac_this_week, 0) AS ac_this_week, " +
		"COALESCE(submit_agg.ac_last_week, 0) AS ac_last_week, " +
		"COALESCE(submit_agg.ac_this_month, 0) AS ac_this_month, " +
		"COALESCE(submit_agg.ac_last_month, 0) AS ac_last_month, " +
		"COALESCE(submit_agg.ac_this_year, 0) AS ac_this_year, " +
		"COALESCE(submit_agg.ac_last_year, 0) AS ac_last_year " +
		"FROM users u " +
		"LEFT JOIN submit_agg ON submit_agg.user_id = u.id " +
		"LEFT JOIN lc_daily ON lc_daily.user_id = u.id " +
		"LEFT JOIN lc_stats ON lc_stats.user_id = u.id " +
		"LEFT JOIN solved ON solved.user_id = u.id " +
		"WHERE u.deleted_at IS NULL AND u.username <> ? " +
		"ORDER BY ac_count DESC, u.id ASC LIMIT ? OFFSET ?"
	return sql, args
}

// rankingTeamRow 团队排名 SQL 的扫描目标。
type rankingTeamRow struct {
	GroupID        int64
	Name           string
	Avatar         string
	Describe       string
	Members        int64
	AcCount        int64
	SubmitCount    int64
	LastSubmitTime int64
}

// buildRankingTeamSQL 构造团队排名聚合 SQL 与参数。
// 以 users 为桥把 user_solved_problems/submit_logs/user_platform_stats 的 user 维度指标汇总到 group 维度；
// 未分组（group_id=0）与系统管理员账号不计入排名（与旧前端口径一致）。
func buildRankingTeamSQL(now time.Time, page, pageSize int64) (string, []any) {
	args := []any{rankingExcludedUsername, pageSize, (page - 1) * pageSize}
	sql := "WITH solved AS (" +
		"SELECT user_id, " +
		"COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS non_lc_ac, " +
		"COUNT(*) FILTER (WHERE platform = 'LeetCode') AS lc_ac " +
		"FROM user_solved_problems GROUP BY user_id" +
		"), lc_stats AS (" +
		"SELECT user_id, total_submits, total_ac FROM user_platform_stats WHERE platform = 'LeetCode'" +
		"), submit_agg AS (" +
		"SELECT user_id, COUNT(*) FILTER (WHERE platform <> 'LeetCode') AS submit_count, MAX(time) AS last_submit_time FROM submit_logs GROUP BY user_id" +
		"), member AS (" +
		"SELECT u.id, u.group_id, " +
		"COALESCE(solved.non_lc_ac, 0) + GREATEST(COALESCE(lc_stats.total_ac, 0), COALESCE(solved.lc_ac, 0)) AS ac_count, " +
		"COALESCE(submit_agg.submit_count, 0) + COALESCE(lc_stats.total_submits, 0) AS submit_count, " +
		"submit_agg.last_submit_time " +
		"FROM users u " +
		"LEFT JOIN solved ON solved.user_id = u.id " +
		"LEFT JOIN lc_stats ON lc_stats.user_id = u.id " +
		"LEFT JOIN submit_agg ON submit_agg.user_id = u.id " +
		"WHERE u.deleted_at IS NULL AND u.username <> ? AND u.group_id <> 0" +
		") " +
		"SELECT g.id AS group_id, " +
		"COALESCE(NULLIF(g.name, ''), '团队 ' || g.id::text) AS name, " +
		"COALESCE(g.avatar, '') AS avatar, " +
		"COALESCE(g.describe, '') AS describe, " +
		"COUNT(m.id) AS members, " +
		"COALESCE(SUM(m.ac_count), 0) AS ac_count, " +
		"COALESCE(SUM(m.submit_count), 0) AS submit_count, " +
		"COALESCE(MAX(EXTRACT(EPOCH FROM m.last_submit_time))::bigint, 0) AS last_submit_time " +
		"FROM groups g JOIN member m ON m.group_id = g.id " +
		"WHERE g.deleted_at IS NULL " +
		"GROUP BY g.id, g.name, g.avatar, g.describe " +
		"ORDER BY ac_count DESC, g.id ASC LIMIT ? OFFSET ?"
	return sql, args
}

// buildRankingUserCountSQL 用户总数（分页 total）。
func buildRankingUserCountSQL() (string, []any) {
	return "SELECT COUNT(*) FROM users u WHERE u.deleted_at IS NULL AND u.username <> ?", []any{rankingExcludedUsername}
}

// buildRankingTeamCountSQL 有成员的团队总数（分页 total）。
func buildRankingTeamCountSQL() (string, []any) {
	sql := "SELECT COUNT(*) FROM (" +
		"SELECT g.id FROM groups g " +
		"JOIN users u ON u.group_id = g.id AND u.deleted_at IS NULL AND u.username <> ? AND u.group_id <> 0 " +
		"WHERE g.deleted_at IS NULL GROUP BY g.id" +
		") t"
	return sql, []any{rankingExcludedUsername}
}

// rankingPeriodFromRow 把 SQL 扫描结果转换为前端可直接复用的周期结构。
func rankingPeriodFromRow(r rankingUserRow) *RankingPeriod {
	submit := RankingCount{
		Today: r.SubmitToday, ThisWeek: r.SubmitThisWeek, LastWeek: r.SubmitLastWeek,
		ThisMonth: r.SubmitThisMonth, LastMonth: r.SubmitLastMonth,
		ThisYear: r.SubmitThisYear, LastYear: r.SubmitLastYear, Total: r.SubmitCount,
	}
	ac := RankingCount{
		Today: r.AcToday, ThisWeek: r.AcThisWeek, LastWeek: r.AcLastWeek,
		ThisMonth: r.AcThisMonth, LastMonth: r.AcLastMonth,
		ThisYear: r.AcThisYear, LastYear: r.AcLastYear, Total: r.AcCount,
	}
	return &RankingPeriod{Submit: submit, Ac: ac}
}

// userRowsToRankingRows 把 SQL 结果转换为接口行（user 模式）。
func userRowsToRankingRows(rows []rankingUserRow) []RankingRow {
	result := make([]RankingRow, 0, len(rows))
	for _, r := range rows {
		result = append(result, RankingRow{
			ID:             r.UserID,
			UserID:         r.UserID,
			Username:       r.Username,
			Name:           r.Name,
			Avatar:         r.Avatar,
			GroupID:        r.GroupID,
			AcCount:        r.AcCount,
			SubmitCount:    r.SubmitCount,
			LastSubmitTime: r.LastSubmitTime,
			Members:        1,
			Period:         rankingPeriodFromRow(r),
		})
	}
	return result
}

// teamRowsToRankingRows 把 SQL 结果转换为接口行（team 模式）。
func teamRowsToRankingRows(rows []rankingTeamRow) []RankingRow {
	result := make([]RankingRow, 0, len(rows))
	for _, r := range rows {
		result = append(result, RankingRow{
			ID:             r.GroupID,
			GroupID:        r.GroupID,
			GroupName:      r.Name,
			Name:           r.Name,
			Avatar:         r.Avatar,
			Describe:       r.Describe,
			AcCount:        r.AcCount,
			SubmitCount:    r.SubmitCount,
			LastSubmitTime: r.LastSubmitTime,
			Members:        r.Members,
		})
	}
	return result
}

// Ranking 全站排行榜：一次聚合 SQL 输出分页结果，替换前端逐用户 N+1 请求。
func (s *StatisticService) Ranking(ctx context.Context, mode string, page, pageSize int64) (*RankingResponse, error) {
	normalizedMode, err := normalizeRankingMode(mode)
	if err != nil {
		return nil, err
	}
	page, pageSize = normalizeRankingPagination(page, pageSize)
	cacheKey := rankingCacheKey(normalizedMode, page, pageSize)
	data, _, err := data2.GetCacheDalWithTTL[RankingData](ctx, s.data.RDB, cacheKey, rankingCacheTTL, func(dst *RankingData) error {
		built, err := s.queryRanking(ctx, normalizedMode, page, pageSize)
		if err != nil {
			return err
		}
		*dst = *built
		return nil
	})
	if err != nil {
		log.Errorf("StatisticService.Ranking: mode=%s page=%d pageSize=%d err=%v", normalizedMode, page, pageSize, err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	return &RankingResponse{Code: 0, Message: "获取排行榜成功", Data: *data}, nil
}

// queryRanking 执行排行榜聚合查询（带 60s 缓存由调用方负责）。
func (s *StatisticService) queryRanking(ctx context.Context, mode string, page, pageSize int64) (*RankingData, error) {
	now := rankingNow()
	data := RankingData{Mode: mode, Page: page, PageSize: pageSize}
	switch mode {
	case rankingModeTeam:
		countSQL, countArgs := buildRankingTeamCountSQL()
		if err := s.data.DB.WithContext(ctx).Raw(countSQL, countArgs...).Scan(&data.Total).Error; err != nil {
			return nil, fmt.Errorf("统计团队总数失败: %w", err)
		}
		sql, args := buildRankingTeamSQL(now, page, pageSize)
		var rows []rankingTeamRow
		if err := s.data.DB.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("查询团队排行失败: %w", err)
		}
		data.List = teamRowsToRankingRows(rows)
	default:
		countSQL, countArgs := buildRankingUserCountSQL()
		if err := s.data.DB.WithContext(ctx).Raw(countSQL, countArgs...).Scan(&data.Total).Error; err != nil {
			return nil, fmt.Errorf("统计用户总数失败: %w", err)
		}
		sql, args := buildRankingUserSQL(now, page, pageSize)
		var rows []rankingUserRow
		if err := s.data.DB.WithContext(ctx).Raw(sql, args...).Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("查询用户排行失败: %w", err)
		}
		data.List = userRowsToRankingRows(rows)
	}
	if data.List == nil {
		data.List = []RankingRow{}
	}
	return &data, nil
}
