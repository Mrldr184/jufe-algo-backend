package service

// 排行榜（B5 重写，docs/教学组织与任务系统/01-设计规格.md §10）。
//
// 范围与模式：
//   - mode=user（默认）：全站用户榜；classId 指定班级内用户榜；teamId 指定团队内用户榜；
//   - mode=class：全站班级榜（班级 = 当前成员生涯 AC 合计；默认人均 AC 降序）；
//   - mode=team：全站团队榜（读 teams/team_members，已解散团队不进榜）。
//
// 统一过滤口径（spec §10.2 / R19）：role_id=3（教师）、is_test=true（测试号）、
// status<>'active'（离校/毕业/禁用）、deleted_at IS NOT NULL 一律不参与排行；
// **管理员（role2）正常参与**（R19），旧实现里 username='admin' 的硬排除已删除。
//
// 聚合口径（与首页/团队统计保持一致，时区统一 Asia/Shanghai）：
//   - 生涯 AC：非力扣 = user_solved_problems 行数；力扣 = GREATEST(汇总表 total_ac, 明细行数)；
//   - 本周 AC：submit_logs 中 verdict='AC' 的 (platform, problem_key) 去重数（同首页本周战报）；
//   - 零贡献成员/班级/团队也出现在榜单里（R19）。
//
// 跨模块：班级/团队成员与用户组织信息只经 contracts.OrgBridge.ListRankingSnapshot/
// ListTeamsByLeaderClass 读取，本文件不 JOIN users/classes/teams（新增查询走 contracts）。
//
// 性能：每条 SQL 都先把成员 user_id 集合下推到 CTE；缓存 key 收敛为
// (mode, scope)，TTL 60s，全量榜单在内存里分页（pageSize≤50），避免按页重复聚合。

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"jufe-algo/app/common/contracts"
	data2 "jufe-algo/app/common/data"
	"jufe-algo/app/common/permission"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

const (
	// rankingModeUser 用户排名；rankingModeClass 班级排名；rankingModeTeam 团队排名。
	rankingModeUser  = "user"
	rankingModeClass = "class"
	rankingModeTeam  = "team"

	defaultRankingPageSize = 10
	maxRankingPageSize     = 50
	// maxRankingPage 防止恶意超大 page 造成内存分页下标溢出（page*pageSize 仍远小于 int64 上限）。
	maxRankingPage = 100000

	// rankingCacheTTL 排行榜缓存时间（有限 TTL，避免全表聚合被连续打穿）。
	rankingCacheTTL = time.Minute

	// rankingSortLife / rankingSortWeek 排序时间窗（C2）：life=生涯（缺省） / week=本周。
	rankingSortLife = "life"
	rankingSortWeek = "week"

	// rankingCacheVersion 缓存 key 版本：C2 起含 sort 且 class 行去 term，旧 v2 key 自然过期，不混用。
	rankingCacheVersion = "v3"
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

// RankingRow 排行榜行：
//   - user 行：UserID/Username/Name/Avatar/AcCount/SubmitCount/Period/LastSubmitTime，
//     并带展示用组织信息 ClassID/ClassName（行政班）、ElectiveClassID/ElectiveClassName（选班班）、
//     TeamID/TeamName（当前团队；R17：排行榜显示姓名+班级+团队，不显示学号）；
//   - class 行：ClassID/ClassName/ClassType/Members/TotalAC/AvgAC/WeekAC（ID=ClassID；v1 无 term）；
//   - team 行：TeamID/TeamName/Members/TotalAC/AvgAC/WeekAC（ID=TeamID）。
//
// 旧 groupId/groupName 已随 groups 下线恒为 0/空，仅按 spec §10.3 保留一版兼容，
// 下一版删除；前端只应读 classId/teamId。
type RankingRow struct {
	ID                int64          `json:"id"`
	UserID            int64          `json:"userId,omitempty"`
	Username          string         `json:"username,omitempty"`
	Name              string         `json:"name"`
	Avatar            string         `json:"avatar"`
	GroupID           int64          `json:"groupId"`             // Deprecated: 旧分组已下线，恒为 0
	GroupName         string         `json:"groupName,omitempty"` // Deprecated: 恒为空
	Describe          string         `json:"describe,omitempty"`
	AcCount           int64          `json:"acCount"`
	SubmitCount       int64          `json:"submitCount"`
	LastSubmitTime    int64          `json:"lastSubmitTime"`
	Members           int64          `json:"members"`
	Period            *RankingPeriod `json:"period,omitempty"`
	ClassID           int64          `json:"classId,omitempty"`
	ClassName         string         `json:"className,omitempty"`
	ElectiveClassID   int64          `json:"electiveClassId,omitempty"`
	ElectiveClassName string         `json:"electiveClassName,omitempty"`
	ClassType         string         `json:"classType,omitempty"`
	TeamID            int64          `json:"teamId,omitempty"`
	TeamName          string         `json:"teamName,omitempty"`
	TotalAC           int64          `json:"totalAc,omitempty"`
	AvgAC             int64          `json:"avgAc,omitempty"`
	WeekAC            int64          `json:"weekAc,omitempty"`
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

// rankingScope 榜单的限定范围（来自 classId/teamId 过滤参数）；零值 = 全站。
type rankingScope struct {
	ClassID int64
	TeamID  int64
}

// rankingCachePayload 缓存内容：某个 (mode, scope) 下的**全量**榜单行；
// 请求分页只在内存里切片（spec §10.3 缓存 key 收敛 + 内存分页）。
type rankingCachePayload struct {
	Mode  string
	Rows  []RankingRow
	Total int64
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

// normalizeRankingSort 归一化排序时间窗：缺省 life，week=本周，其它值 400（白名单校验）。
func normalizeRankingSort(window string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "", rankingSortLife:
		return rankingSortLife, nil
	case rankingSortWeek:
		return rankingSortWeek, nil
	default:
		return "", errors.BadRequest("参数错误", "sort 仅支持 life/week")
	}
}

// normalizeRankingMode 归一化排名模式，非法值返回 400。
func normalizeRankingMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", rankingModeUser:
		return rankingModeUser, nil
	case rankingModeClass:
		return rankingModeClass, nil
	case rankingModeTeam:
		return rankingModeTeam, nil
	default:
		return "", errors.BadRequest("参数错误", "mode 仅支持 user/class/team")
	}
}

// normalizeRankingScope 校验范围参数：缺省全站；mode=user 支持 classId 或 teamId（二选一）；
// mode=class 只认 classId、mode=team 只认 teamId。负值一律 400。
func normalizeRankingScope(mode string, classID, teamID int64) (rankingScope, error) {
	if classID < 0 || teamID < 0 {
		return rankingScope{}, errors.BadRequest("参数错误", "classId/teamId 必须为正整数")
	}
	scope := rankingScope{ClassID: classID, TeamID: teamID}
	switch mode {
	case rankingModeUser:
		if classID > 0 && teamID > 0 {
			return rankingScope{}, errors.BadRequest("参数错误", "classId 与 teamId 不能同时指定")
		}
	case rankingModeClass:
		if teamID > 0 {
			return rankingScope{}, errors.BadRequest("参数错误", "mode=class 不支持 teamId")
		}
	case rankingModeTeam:
		if classID > 0 {
			return rankingScope{}, errors.BadRequest("参数错误", "mode=team 不支持 classId")
		}
	}
	return scope, nil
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

// rankingCacheKey 排行缓存 key：收敛为 (mode, sort, scope)，不含 page/pageSize（内存分页）。
// C2 起 key 必须含 sort，否则 life/week 会互相污染 60s 缓存。
func rankingCacheKey(mode, sort string, scope rankingScope) string {
	scopeKey := "all"
	if scope.ClassID > 0 {
		scopeKey = fmt.Sprintf("class:%d", scope.ClassID)
	}
	if scope.TeamID > 0 {
		scopeKey = fmt.Sprintf("team:%d", scope.TeamID)
	}
	return fmt.Sprintf("statistic:ranking:%s:%s:%s:%s", rankingCacheVersion, mode, sort, scopeKey)
}

// classDetailCacheKey 班级详情缓存 key（60s）。
func classDetailCacheKey(classID int64) string {
	return fmt.Sprintf("statistic:class-detail:v1:%d", classID)
}

// classTeamsCacheKey 班级团队列表缓存 key（60s）。
func classTeamsCacheKey(classID int64) string {
	return fmt.Sprintf("statistic:class-teams:v1:%d", classID)
}

// Ranking 排行榜入口：缓存全量榜单后内存分页，替换前端逐用户/逐团队 N+1 请求。
// sort=life（缺省）/week 由白名单校验，排序在后端全量榜单上完成（前端服务端分页仍全局正确）。
func (s *StatisticService) Ranking(ctx context.Context, mode, sort string, classID, teamID, page, pageSize int64) (*RankingResponse, error) {
	normalizedMode, err := normalizeRankingMode(mode)
	if err != nil {
		return nil, err
	}
	normalizedSort, err := normalizeRankingSort(sort)
	if err != nil {
		return nil, err
	}
	scope, err := normalizeRankingScope(normalizedMode, classID, teamID)
	if err != nil {
		return nil, err
	}
	page, pageSize = normalizeRankingPagination(page, pageSize)

	payload, _, err := data2.GetCacheDalWithTTL[rankingCachePayload](ctx, s.data.RDB, rankingCacheKey(normalizedMode, normalizedSort, scope), rankingCacheTTL,
		func(dst *rankingCachePayload) error {
			built, err := s.buildRanking(ctx, normalizedMode, normalizedSort, scope)
			if err != nil {
				return err
			}
			*dst = *built
			return nil
		})
	if err != nil {
		if code := errors.Code(err); code >= 400 && code < 500 {
			return nil, err
		}
		log.Errorf("StatisticService.Ranking: mode=%s sort=%s scope=%+v page=%d pageSize=%d err=%v", normalizedMode, normalizedSort, scope, page, pageSize, err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}

	list, total := paginateRankingRows(payload.Rows, page, pageSize)
	return &RankingResponse{
		Code:    0,
		Message: "获取排行榜成功",
		Data: RankingData{
			Mode:     normalizedMode,
			Page:     page,
			PageSize: pageSize,
			Total:    total,
			List:     list,
		},
	}, nil
}

// buildRanking 按模式构建全量榜单（在 60s 缓存回源里执行，一次最多 5 条聚合 SQL）。
func (s *StatisticService) buildRanking(ctx context.Context, mode, sort string, scope rankingScope) (*rankingCachePayload, error) {
	snapshot, err := s.loadRankingSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	var rows []RankingRow
	switch mode {
	case rankingModeClass:
		rows, err = s.buildClassRanking(ctx, snapshot, sort, scope)
	case rankingModeTeam:
		rows, err = s.buildTeamRanking(ctx, snapshot, sort, scope)
	default:
		rows, err = s.buildUserRanking(ctx, snapshot, sort, scope)
	}
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []RankingRow{}
	}
	return &rankingCachePayload{Mode: mode, Rows: rows, Total: int64(len(rows))}, nil
}

// loadRankingSnapshot 读取组织快照并做防御性二次过滤。
func (s *StatisticService) loadRankingSnapshot(ctx context.Context) (*contracts.OrgRankingSnapshot, error) {
	if s.userBridge == nil {
		return nil, fmt.Errorf("排行榜组织桥未绑定")
	}
	snapshot, err := s.userBridge.ListRankingSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		snapshot = &contracts.OrgRankingSnapshot{}
	}
	users := make([]contracts.OrgUser, 0, len(snapshot.Users))
	for _, user := range snapshot.Users {
		if !isRankingEligibleUser(user) {
			continue
		}
		users = append(users, user)
	}
	snapshot.Users = users
	return snapshot, nil
}

// isRankingEligibleUser 榜单参与资格：未删除（契约已过滤）、非教师、非测试号、active。
// 契约层已经过滤，这里再兜一层，避免契约实现退化把教师/测试号带进统计。
func isRankingEligibleUser(user contracts.OrgUser) bool {
	return user.UserID > 0 &&
		user.RoleID != permission.RoleTeacher &&
		!user.IsTest &&
		user.Status == "active"
}

// buildUserRanking 用户榜：全站 / 班级内（classId）/ 团队内（teamId）。
func (s *StatisticService) buildUserRanking(ctx context.Context, snapshot *contracts.OrgRankingSnapshot, sort string, scope rankingScope) ([]RankingRow, error) {
	users := snapshot.Users
	if scope.ClassID > 0 {
		classType, found := rankingClassType(snapshot, scope.ClassID)
		if !found {
			return nil, errors.NotFound("班级不存在", "班级不存在")
		}
		users = filterUsersByClass(users, scope.ClassID, classType)
	}
	if scope.TeamID > 0 {
		if !rankingTeamExists(snapshot, scope.TeamID) {
			return nil, errors.NotFound("团队不存在", "团队不存在或已解散")
		}
		users = filterUsersByTeam(users, scope.TeamID)
	}
	userIDs := rankingUserIDs(users)
	stats, err := s.loadUserPeriodStats(ctx, userIDs, rankingNow())
	if err != nil {
		return nil, err
	}
	classNames, teamNames := rankingOrgNameMaps(snapshot)
	rows := make([]RankingRow, 0, len(users))
	for _, user := range users {
		stat := stats[user.UserID]
		rows = append(rows, RankingRow{
			ID:                user.UserID,
			UserID:            user.UserID,
			Username:          user.Username,
			Name:              user.Name,
			Avatar:            user.Avatar,
			ClassID:           user.ClassID,
			ClassName:         classNames[user.ClassID],
			ElectiveClassID:   user.ElectiveClassID,
			ElectiveClassName: classNames[user.ElectiveClassID],
			TeamID:            user.TeamID,
			TeamName:          teamNames[user.TeamID],
			AcCount:           stat.AcCount,
			SubmitCount:       stat.SubmitCount,
			LastSubmitTime:    stat.LastSubmitTime,
			Members:           1,
			Period:            stat.Period,
		})
	}
	if sort == rankingSortWeek {
		sortRankingRowsByWeekAc(rows)
	} else {
		sortRankingRowsByAc(rows)
	}
	return rows, nil
}

// rankingOrgNameMaps 从组织快照一次性构建「班级 ID→名称」「团队 ID→名称」映射（禁止逐行反查）。
// 班级含 archived（历史班名仍用于展示）；团队仅 active（已解散团队无成员行，user.TeamID 通常为 0）。
func rankingOrgNameMaps(snapshot *contracts.OrgRankingSnapshot) (classNames, teamNames map[int64]string) {
	classNames = make(map[int64]string, len(snapshot.Classes))
	for i := range snapshot.Classes {
		class := &snapshot.Classes[i]
		if class.ClassID > 0 && class.Name != "" {
			classNames[class.ClassID] = class.Name
		}
	}
	teamNames = make(map[int64]string, len(snapshot.Teams))
	for i := range snapshot.Teams {
		team := &snapshot.Teams[i]
		if team.TeamID > 0 && team.Name != "" {
			teamNames[team.TeamID] = team.Name
		}
	}
	return classNames, teamNames
}

// buildClassRanking 班级榜：当前成员（按 push 下来的 user_id 集合）生涯 AC 合计/本周 AC/人数/人均。
func (s *StatisticService) buildClassRanking(ctx context.Context, snapshot *contracts.OrgRankingSnapshot, sort string, scope rankingScope) ([]RankingRow, error) {
	classes := make([]contracts.ClassBrief, 0, len(snapshot.Classes))
	for _, class := range snapshot.Classes {
		if class.Status != "active" {
			continue
		}
		if scope.ClassID > 0 && class.ClassID != scope.ClassID {
			continue
		}
		classes = append(classes, class)
	}
	if scope.ClassID > 0 && len(classes) == 0 {
		return nil, errors.NotFound("班级不存在", "班级不存在或已归档")
	}

	adminMembers, electiveMembers := groupUsersByClass(snapshot.Users)
	stats, err := s.loadBasicStats(ctx, classRankingMemberIDs(classes, adminMembers, electiveMembers), rankingNow())
	if err != nil {
		return nil, err
	}
	return aggregateClassRankingRows(classes, adminMembers, electiveMembers, stats, sort), nil
}

// aggregateClassRankingRows 纯聚合：班级当前成员生涯 AC 合计/本周 AC/人数/人均（人均向下取整）。
// 零成员班级也保留（人数 0、合计 0），与 R19「零贡献成员也上榜」口径一致。
func aggregateClassRankingRows(
	classes []contracts.ClassBrief,
	adminMembers, electiveMembers map[int64][]contracts.OrgUser,
	stats map[int64]rankingBasicStat,
	sortWindow string,
) []RankingRow {
	rows := make([]RankingRow, 0, len(classes))
	for _, class := range classes {
		members := adminMembers[class.ClassID]
		if class.Type == "elective" {
			members = electiveMembers[class.ClassID]
		}
		row := RankingRow{
			ID:        class.ClassID,
			Name:      class.Name,
			ClassID:   class.ClassID,
			ClassName: class.Name,
			ClassType: class.Type,
			Members:   int64(len(members)),
		}
		total, week := int64(0), int64(0)
		for _, member := range members {
			stat := stats[member.UserID]
			total += stat.TotalAC
			week += stat.WeekAC
		}
		row.TotalAC = total
		row.WeekAC = week
		row.AcCount = total
		if row.Members > 0 {
			row.AvgAC = total / row.Members
		}
		rows = append(rows, row)
	}
	if sortWindow == rankingSortWeek {
		sortRankingRowsByAvgWeek(rows)
	} else {
		sortRankingRowsByAvg(rows)
	}
	return rows
}

// buildTeamRanking 团队榜：读 contracts 快照里的 teams/team_members（active），
// 按成员当前团队聚合生涯 AC/本周 AC/人数/人均。
func (s *StatisticService) buildTeamRanking(ctx context.Context, snapshot *contracts.OrgRankingSnapshot, sort string, scope rankingScope) ([]RankingRow, error) {
	teams := make([]contracts.TeamBrief, 0, len(snapshot.Teams))
	for _, team := range snapshot.Teams {
		if scope.TeamID > 0 && team.TeamID != scope.TeamID {
			continue
		}
		teams = append(teams, team)
	}
	if scope.TeamID > 0 && len(teams) == 0 {
		return nil, errors.NotFound("团队不存在", "团队不存在或已解散")
	}

	membersByTeam := make(map[int64][]contracts.OrgUser, len(teams))
	for _, user := range snapshot.Users {
		if user.TeamID > 0 {
			membersByTeam[user.TeamID] = append(membersByTeam[user.TeamID], user)
		}
	}
	stats, err := s.loadBasicStats(ctx, teamRankingMemberIDs(teams, membersByTeam), rankingNow())
	if err != nil {
		return nil, err
	}
	return aggregateTeamRankingRows(teams, membersByTeam, stats, sort), nil
}

// aggregateTeamRankingRows 纯聚合：团队成员生涯 AC 合计/本周 AC/人数/人均；无成员团队保留 0 行。
func aggregateTeamRankingRows(teams []contracts.TeamBrief, membersByTeam map[int64][]contracts.OrgUser, stats map[int64]rankingBasicStat, sortWindow string) []RankingRow {
	rows := make([]RankingRow, 0, len(teams))
	for _, team := range teams {
		members := membersByTeam[team.TeamID]
		row := RankingRow{
			ID:       team.TeamID,
			Name:     team.Name,
			Members:  int64(len(members)),
			TeamID:   team.TeamID,
			TeamName: team.Name,
		}
		total, week := int64(0), int64(0)
		for _, member := range members {
			stat := stats[member.UserID]
			total += stat.TotalAC
			week += stat.WeekAC
		}
		row.TotalAC = total
		row.WeekAC = week
		row.AcCount = total
		if row.Members > 0 {
			row.AvgAC = total / row.Members
		}
		rows = append(rows, row)
	}
	if sortWindow == rankingSortWeek {
		sortRankingRowsByAvgWeek(rows)
	} else {
		sortRankingRowsByAvg(rows)
	}
	return rows
}

// classRankingMemberIDs 收集班级榜参与聚合的成员 ID（去重；不把全站用户下推给 SQL）。
func classRankingMemberIDs(classes []contracts.ClassBrief, adminMembers, electiveMembers map[int64][]contracts.OrgUser) []int64 {
	seen := make(map[int64]struct{})
	ids := make([]int64, 0)
	for _, class := range classes {
		members := adminMembers[class.ClassID]
		if class.Type == "elective" {
			members = electiveMembers[class.ClassID]
		}
		for _, member := range members {
			if member.UserID <= 0 {
				continue
			}
			if _, ok := seen[member.UserID]; ok {
				continue
			}
			seen[member.UserID] = struct{}{}
			ids = append(ids, member.UserID)
		}
	}
	return ids
}

// teamRankingMemberIDs 收集团队榜参与聚合的成员 ID（去重）。
func teamRankingMemberIDs(teams []contracts.TeamBrief, membersByTeam map[int64][]contracts.OrgUser) []int64 {
	seen := make(map[int64]struct{})
	ids := make([]int64, 0)
	for _, team := range teams {
		for _, member := range membersByTeam[team.TeamID] {
			if member.UserID <= 0 {
				continue
			}
			if _, ok := seen[member.UserID]; ok {
				continue
			}
			seen[member.UserID] = struct{}{}
			ids = append(ids, member.UserID)
		}
	}
	return ids
}

// rankingClassType 在快照里定位班级类型；不存在返回 ("", false)。
func rankingClassType(snapshot *contracts.OrgRankingSnapshot, classID int64) (string, bool) {
	for _, class := range snapshot.Classes {
		if class.ClassID == classID {
			return class.Type, true
		}
	}
	return "", false
}

// rankingTeamExists 团队是否在快照的 active 团队集合里。
func rankingTeamExists(snapshot *contracts.OrgRankingSnapshot, teamID int64) bool {
	for _, team := range snapshot.Teams {
		if team.TeamID == teamID {
			return true
		}
	}
	return false
}

// filterUsersByClass 按班级类型过滤成员（行政班看 ClassID，选班班看 ElectiveClassID）。
func filterUsersByClass(users []contracts.OrgUser, classID int64, classType string) []contracts.OrgUser {
	result := make([]contracts.OrgUser, 0, len(users))
	for _, user := range users {
		if classType == "elective" {
			if user.ElectiveClassID == classID {
				result = append(result, user)
			}
			continue
		}
		if user.ClassID == classID {
			result = append(result, user)
		}
	}
	return result
}

// filterUsersByTeam 按当前团队过滤成员。
func filterUsersByTeam(users []contracts.OrgUser, teamID int64) []contracts.OrgUser {
	result := make([]contracts.OrgUser, 0, len(users))
	for _, user := range users {
		if user.TeamID == teamID {
			result = append(result, user)
		}
	}
	return result
}

// groupUsersByClass 一次性把用户按行政班/选班班分组，避免逐班遍历全部成员（O(班数×用户数)）。
func groupUsersByClass(users []contracts.OrgUser) (adminMembers, electiveMembers map[int64][]contracts.OrgUser) {
	adminMembers = make(map[int64][]contracts.OrgUser)
	electiveMembers = make(map[int64][]contracts.OrgUser)
	for _, user := range users {
		if user.ClassID > 0 {
			adminMembers[user.ClassID] = append(adminMembers[user.ClassID], user)
		}
		if user.ElectiveClassID > 0 {
			electiveMembers[user.ElectiveClassID] = append(electiveMembers[user.ElectiveClassID], user)
		}
	}
	return adminMembers, electiveMembers
}

// rankingUserIDs 抽取去重后的用户 ID 列表（快照已按用户唯一，这里仍兜底去重）。
func rankingUserIDs(users []contracts.OrgUser) []int64 {
	ids := make([]int64, 0, len(users))
	seen := make(map[int64]struct{}, len(users))
	for _, user := range users {
		if user.UserID <= 0 {
			continue
		}
		if _, ok := seen[user.UserID]; ok {
			continue
		}
		seen[user.UserID] = struct{}{}
		ids = append(ids, user.UserID)
	}
	return ids
}

// sortRankingRowsByAc 用户榜 life 排序：生涯 AC 降序 → userID 升序（稳定）。
func sortRankingRowsByAc(rows []RankingRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].AcCount != rows[j].AcCount {
			return rows[i].AcCount > rows[j].AcCount
		}
		return rows[i].ID < rows[j].ID
	})
}

// sortRankingRowsByWeekAc 用户榜 week 排序：本周 AC 降序 → 生涯 AC 降序 → userID 升序。
func sortRankingRowsByWeekAc(rows []RankingRow) {
	weekAC := func(row RankingRow) int64 {
		if row.Period == nil {
			return 0
		}
		return row.Period.Ac.ThisWeek
	}
	sort.Slice(rows, func(i, j int) bool {
		left, right := weekAC(rows[i]), weekAC(rows[j])
		if left != right {
			return left > right
		}
		if rows[i].AcCount != rows[j].AcCount {
			return rows[i].AcCount > rows[j].AcCount
		}
		return rows[i].ID < rows[j].ID
	})
}

// avgWeekAC 本周人均 AC（向下取整；无成员为 0）。
func avgWeekAC(row RankingRow) int64 {
	if row.Members <= 0 {
		return 0
	}
	return row.WeekAC / row.Members
}

// sortRankingRowsByAvg 班级/团队榜 life 排序：人均 AC 降序 → 合计 AC 降序 → ID 升序（稳定）。
func sortRankingRowsByAvg(rows []RankingRow) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].AvgAC != rows[j].AvgAC {
			return rows[i].AvgAC > rows[j].AvgAC
		}
		if rows[i].TotalAC != rows[j].TotalAC {
			return rows[i].TotalAC > rows[j].TotalAC
		}
		return rows[i].ID < rows[j].ID
	})
}

// sortRankingRowsByAvgWeek 班级/团队榜 week 排序：本周人均 AC 降序 → 本周合计 AC 降序 → ID 升序。
func sortRankingRowsByAvgWeek(rows []RankingRow) {
	sort.Slice(rows, func(i, j int) bool {
		left, right := avgWeekAC(rows[i]), avgWeekAC(rows[j])
		if left != right {
			return left > right
		}
		if rows[i].WeekAC != rows[j].WeekAC {
			return rows[i].WeekAC > rows[j].WeekAC
		}
		return rows[i].ID < rows[j].ID
	})
}

// paginateRankingRows 内存分页：total 恒为全量行数，page 越界返回空数组（不返回 null）。
func paginateRankingRows(rows []RankingRow, page, pageSize int64) ([]RankingRow, int64) {
	total := int64(len(rows))
	if total == 0 {
		return []RankingRow{}, 0
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []RankingRow{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return rows[start:end], total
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
