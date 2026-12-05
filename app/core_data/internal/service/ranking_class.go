package service

// 班级详情 / 班级团队列表（spec §10.4 / §12.2.1，B5 新增手写接口）。
//
//	GET /v1/core/statistic/class-detail?classId=  汇总条 + 成员表/班内榜 + 近 365 天每日 AC/活跃序列
//	GET /v1/core/statistic/class-teams?classId=   队长当前属于该班的 active 团队（含团队统计）
//
// 组织数据全部来自 contracts.OrgBridge（GetClassBrief / ListClassMembers /
// ListRankingSnapshot / ListTeamsByLeaderClass），core_data 不 JOIN users/classes/teams。
// 两个接口都缓存 60s：
//   - class-detail：成员 user_id 集合先下推，热力图/活跃曲线只查近 365 天，不做全表扫；
//   - class-teams：先取「队长属于该班」的团队，再用一次排行榜快照 + 一次 AC 聚合算团队统计，
//     不逐队请求成员（避免 N+1）。
//
// 可见性（R4/R17）：学生可看所有班级统计，接口只要求登录态；不返回学号/邮箱等隐私字段。
// 不存在/已归档语义：class-detail 对不存在班级返回 404；已归档班级仍可查看历史（不返回 404）。

import (
	"context"
	"fmt"
	"sort"
	"time"

	"jufe-algo/app/common/contracts"
	data2 "jufe-algo/app/common/data"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
)

// rankingClassDetailDays 班级详情的每日序列窗口（含今天共 365 天，spec §10.4）。
const rankingClassDetailDays = 365

// ClassDetailSummary 班级汇总条：人数 / 合计 AC / 人均 AC / 本周 AC。
type ClassDetailSummary struct {
	ClassID   int64  `json:"classId"`
	ClassName string `json:"className"`
	ClassType string `json:"classType"`
	Term      string `json:"term"`
	Members   int64  `json:"members"`
	TotalAC   int64  `json:"totalAc"`
	AvgAC     int64  `json:"avgAc"`
	WeekAC    int64  `json:"weekAc"`
}

// ClassMemberRow 班级成员行（同时作为班内榜，rank 从 1 开始；学号不下发）。
type ClassMemberRow struct {
	Rank           int64  `json:"rank"`
	UserID         int64  `json:"userId"`
	Username       string `json:"username"`
	Name           string `json:"name"`
	Avatar         string `json:"avatar"`
	TotalAC        int64  `json:"totalAc"`
	WeekAC         int64  `json:"weekAc"`
	LastSubmitTime int64  `json:"lastSubmitTime"`
}

// RankingDailyPoint 每日序列点（date=上海自然日 YYYY-MM-DD，count=该日数值）。
type RankingDailyPoint struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

// ClassDetailData 班级详情数据：summary + members（成员表=班内榜）+ dailyAc/dailyActive（零填充 365 天）。
type ClassDetailData struct {
	Summary     ClassDetailSummary  `json:"summary"`
	Members     []ClassMemberRow    `json:"members"`
	DailyAc     []RankingDailyPoint `json:"dailyAc"`
	DailyActive []RankingDailyPoint `json:"dailyActive"`
}

// ClassDetailResponse 班级详情接口响应。
type ClassDetailResponse struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    ClassDetailData `json:"data"`
}

// ClassTeamRow 本班团队行（队长所在班匹配；members=参与统计的当前成员数，与团队榜同口径）。
type ClassTeamRow struct {
	TeamID     int64  `json:"teamId"`
	TeamName   string `json:"teamName"`
	LeaderID   int64  `json:"leaderId"`
	LeaderName string `json:"leaderName"`
	Members    int64  `json:"members"`
	TotalAC    int64  `json:"totalAc"`
	AvgAC      int64  `json:"avgAc"`
	WeekAC     int64  `json:"weekAc"`
}

// ClassTeamsData 班级团队列表数据。
type ClassTeamsData struct {
	ClassID   int64          `json:"classId"`
	ClassName string         `json:"className"`
	ClassType string         `json:"classType"`
	Term      string         `json:"term"`
	Teams     []ClassTeamRow `json:"teams"`
}

// ClassTeamsResponse 班级团队列表接口响应。
type ClassTeamsResponse struct {
	Code    int64          `json:"code"`
	Message string         `json:"message"`
	Data    ClassTeamsData `json:"data"`
}

// ClassDetail 班级详情：汇总 + 成员（班内榜）+ 近 365 天每日 AC 合计/活跃人数，60s 缓存。
func (s *StatisticService) ClassDetail(ctx context.Context, classID int64) (*ClassDetailResponse, error) {
	if classID <= 0 {
		return nil, errors.BadRequest("参数错误", "classId 参数错误")
	}
	data, _, err := data2.GetCacheDalWithTTL[ClassDetailData](ctx, s.data.RDB, classDetailCacheKey(classID), rankingCacheTTL,
		func(dst *ClassDetailData) error {
			built, err := s.buildClassDetail(ctx, classID)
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
		log.Errorf("StatisticService.ClassDetail: classId=%d err=%v", classID, err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	return &ClassDetailResponse{Code: 0, Message: "获取班级详情成功", Data: *data}, nil
}

// buildClassDetail 构建班级详情（缓存回源时执行）。
func (s *StatisticService) buildClassDetail(ctx context.Context, classID int64) (*ClassDetailData, error) {
	class, err := s.loadClassBrief(ctx, classID)
	if err != nil {
		return nil, err
	}
	if class == nil {
		return nil, errors.NotFound("班级不存在", "班级不存在")
	}
	members, err := s.loadClassRankingMembers(ctx, classID)
	if err != nil {
		return nil, err
	}
	now := rankingNow()
	ids := make([]int64, 0, len(members))
	for _, member := range members {
		ids = append(ids, member.UserID)
	}
	stats, err := s.loadBasicStats(ctx, ids, now)
	if err != nil {
		return nil, err
	}

	memberRows, total, week := buildClassMemberRows(members, stats)
	summary := ClassDetailSummary{
		ClassID:   class.ClassID,
		ClassName: class.Name,
		ClassType: class.Type,
		Term:      class.Term,
		Members:   int64(len(memberRows)),
		TotalAC:   total,
		WeekAC:    week,
	}
	if summary.Members > 0 {
		summary.AvgAC = total / summary.Members
	}

	start, end := rankingClassDailyRange(now)
	acByDate, activeByDate, err := s.loadClassDaily(ctx, ids, start, end)
	if err != nil {
		return nil, err
	}
	return &ClassDetailData{
		Summary:     summary,
		Members:     memberRows,
		DailyAc:     fillRankingDailySeries(start, rankingClassDetailDays, acByDate),
		DailyActive: fillRankingDailySeries(start, rankingClassDetailDays, activeByDate),
	}, nil
}

// ClassTeams 本班团队列表：队长当前属于该班（行政班/选班班按班级 type 匹配）的 active 团队，
// 团队统计与团队榜同口径（当前成员生涯 AC 合计/人均/本周），60s 缓存。
func (s *StatisticService) ClassTeams(ctx context.Context, classID int64) (*ClassTeamsResponse, error) {
	if classID <= 0 {
		return nil, errors.BadRequest("参数错误", "classId 参数错误")
	}
	data, _, err := data2.GetCacheDalWithTTL[ClassTeamsData](ctx, s.data.RDB, classTeamsCacheKey(classID), rankingCacheTTL,
		func(dst *ClassTeamsData) error {
			built, err := s.buildClassTeams(ctx, classID)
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
		log.Errorf("StatisticService.ClassTeams: classId=%d err=%v", classID, err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	return &ClassTeamsResponse{Code: 0, Message: "获取班级团队成功", Data: *data}, nil
}

// buildClassTeams 构建班级团队列表（缓存回源时执行）。
func (s *StatisticService) buildClassTeams(ctx context.Context, classID int64) (*ClassTeamsData, error) {
	class, err := s.loadClassBrief(ctx, classID)
	if err != nil {
		return nil, err
	}
	if class == nil {
		return nil, errors.NotFound("班级不存在", "班级不存在")
	}
	result := &ClassTeamsData{
		ClassID:   class.ClassID,
		ClassName: class.Name,
		ClassType: class.Type,
		Term:      class.Term,
		Teams:     []ClassTeamRow{},
	}
	if s.userBridge == nil {
		return nil, fmt.Errorf("排行榜组织桥未绑定")
	}
	teams, err := s.userBridge.ListTeamsByLeaderClass(ctx, classID)
	if err != nil {
		return nil, err
	}
	if len(teams) == 0 {
		return result, nil
	}

	snapshot, err := s.loadRankingSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	usersByTeam := make(map[int64][]contracts.OrgUser, len(teams))
	usersByID := make(map[int64]contracts.OrgUser, len(snapshot.Users))
	ids := make([]int64, 0, len(snapshot.Users))
	for _, user := range snapshot.Users {
		usersByID[user.UserID] = user
		ids = append(ids, user.UserID)
		if user.TeamID > 0 {
			usersByTeam[user.TeamID] = append(usersByTeam[user.TeamID], user)
		}
	}
	now := rankingNow()
	stats, err := s.loadBasicStats(ctx, ids, now)
	if err != nil {
		return nil, err
	}

	leaderNames, err := s.loadLeaderNames(ctx, teams, usersByID)
	if err != nil {
		return nil, err
	}

	result.Teams = aggregateClassTeamRows(teams, usersByTeam, leaderNames, stats)
	return result, nil
}

// aggregateClassTeamRows 纯聚合：本班团队行（成员/合计/人均/本周/队长名），按合计 AC 降序、teamID 升序。
func aggregateClassTeamRows(
	teams []contracts.TeamBrief,
	usersByTeam map[int64][]contracts.OrgUser,
	leaderNames map[int64]string,
	stats map[int64]rankingBasicStat,
) []ClassTeamRow {
	rows := make([]ClassTeamRow, 0, len(teams))
	for _, team := range teams {
		members := usersByTeam[team.TeamID]
		row := ClassTeamRow{
			TeamID:     team.TeamID,
			TeamName:   team.Name,
			LeaderID:   team.LeaderID,
			LeaderName: leaderNames[team.LeaderID],
			Members:    int64(len(members)),
		}
		total, week := int64(0), int64(0)
		for _, member := range members {
			stat := stats[member.UserID]
			total += stat.TotalAC
			week += stat.WeekAC
		}
		row.TotalAC = total
		row.WeekAC = week
		if row.Members > 0 {
			row.AvgAC = total / row.Members
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TotalAC != rows[j].TotalAC {
			return rows[i].TotalAC > rows[j].TotalAC
		}
		return rows[i].TeamID < rows[j].TeamID
	})
	return rows
}

// buildClassMemberRows 纯函数：把班级成员 + 统计映射为班内榜行（按生涯 AC 降序、userID 升序），
// 同时返回合计 AC 与本周 AC。零贡献成员也保留（R19）。
func buildClassMemberRows(members []contracts.OrgUser, stats map[int64]rankingBasicStat) ([]ClassMemberRow, int64, int64) {
	rows := make([]ClassMemberRow, 0, len(members))
	total, week := int64(0), int64(0)
	for _, member := range members {
		stat := stats[member.UserID]
		total += stat.TotalAC
		week += stat.WeekAC
		rows = append(rows, ClassMemberRow{
			UserID:         member.UserID,
			Username:       member.Username,
			Name:           member.Name,
			Avatar:         member.Avatar,
			TotalAC:        stat.TotalAC,
			WeekAC:         stat.WeekAC,
			LastSubmitTime: stat.LastSubmitTime,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].TotalAC != rows[j].TotalAC {
			return rows[i].TotalAC > rows[j].TotalAC
		}
		return rows[i].UserID < rows[j].UserID
	})
	for i := range rows {
		rows[i].Rank = int64(i + 1)
	}
	return rows, total, week
}

// loadClassBrief 读取班级摘要；班级不存在返回 (nil, nil)。
func (s *StatisticService) loadClassBrief(ctx context.Context, classID int64) (*contracts.ClassBrief, error) {
	if s.userBridge == nil {
		return nil, fmt.Errorf("排行榜组织桥未绑定")
	}
	return s.userBridge.GetClassBrief(ctx, classID)
}

// loadClassRankingMembers 读取班级当前成员并过滤榜单参与资格。
func (s *StatisticService) loadClassRankingMembers(ctx context.Context, classID int64) ([]contracts.OrgUser, error) {
	if s.userBridge == nil {
		return nil, fmt.Errorf("排行榜组织桥未绑定")
	}
	members, err := s.userBridge.ListClassMembers(ctx, classID)
	if err != nil {
		return nil, err
	}
	result := make([]contracts.OrgUser, 0, len(members))
	for _, member := range members {
		if !isRankingEligibleUser(member) {
			continue
		}
		result = append(result, member)
	}
	return result, nil
}

// loadLeaderNames 批量补队长展示名：优先用排行榜快照，缺失的（如测试号队长）再经
// contracts.OrgBridge.GetUserOrgs 一次补齐；取不到时留空，不阻塞团队列表。
func (s *StatisticService) loadLeaderNames(ctx context.Context, teams []contracts.TeamBrief, usersByID map[int64]contracts.OrgUser) (map[int64]string, error) {
	names := make(map[int64]string, len(teams))
	missing := make([]int64, 0, len(teams))
	for _, team := range teams {
		if team.LeaderID <= 0 {
			continue
		}
		if user, ok := usersByID[team.LeaderID]; ok {
			names[team.LeaderID] = user.Name
			continue
		}
		missing = append(missing, team.LeaderID)
	}
	if len(missing) == 0 || s.userBridge == nil {
		return names, nil
	}
	orgs, err := s.userBridge.GetUserOrgs(ctx, missing)
	if err != nil {
		return nil, err
	}
	for userID, org := range orgs {
		names[userID] = org.Name
	}
	return names, nil
}

// rankingClassDailyRange 返回班级详情每日序列的时间范围 [start, end)：含今天共 365 天，
// 边界按 Asia/Shanghai 自然日对齐（今天 00:00 往前 364 天 ~ 明天 00:00）。
func rankingClassDailyRange(now time.Time) (time.Time, time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start := today.AddDate(0, 0, -(rankingClassDetailDays - 1))
	end := today.AddDate(0, 0, 1)
	return start, end
}

// fillRankingDailySeries 把稀疏的「日期→数值」零填充为连续 dailySeriesDays 天序列。
func fillRankingDailySeries(start time.Time, days int, byDate map[string]int64) []RankingDailyPoint {
	points := make([]RankingDailyPoint, 0, days)
	for i := 0; i < days; i++ {
		date := start.AddDate(0, 0, i).Format("2006-01-02")
		points = append(points, RankingDailyPoint{Date: date, Count: byDate[date]})
	}
	return points
}
