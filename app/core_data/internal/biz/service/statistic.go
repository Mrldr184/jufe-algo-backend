package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"cwxu-algo/api/core/v1/statistic"
	data2 "cwxu-algo/app/common/data"
	"cwxu-algo/app/core_data/internal/data/dal"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
)

const statisticCacheTTL = time.Minute

const (
	// heatmapDateLayout 热力图日期参数格式。
	heatmapDateLayout = "2006-01-02"
	// maxHeatmapDays 热力图允许的最大日期跨度（含首尾），SEC-13 / API-05。
	maxHeatmapDays = 400
)

// parseHeatmapRange 校验热力图日期区间：格式必须为 YYYY-MM-DD、开始不得晚于结束，
// 且跨度不超过 400 天；返回归一化后的日期字符串供缓存 key 与查询复用。
func parseHeatmapRange(startDate, endDate string) (string, string, error) {
	start, err := time.Parse(heatmapDateLayout, strings.TrimSpace(startDate))
	if err != nil {
		return "", "", errors.BadRequest("参数错误", "日期格式错误，应为 YYYY-MM-DD")
	}
	end, err := time.Parse(heatmapDateLayout, strings.TrimSpace(endDate))
	if err != nil {
		return "", "", errors.BadRequest("参数错误", "日期格式错误，应为 YYYY-MM-DD")
	}
	if start.After(end) {
		return "", "", errors.BadRequest("参数错误", "开始日期不能晚于结束日期")
	}
	if days := int(end.Sub(start).Hours()/24) + 1; days > maxHeatmapDays {
		return "", "", errors.BadRequest("参数错误", "日期跨度不能超过400天")
	}
	return start.Format(heatmapDateLayout), end.Format(heatmapDateLayout), nil
}

// StatisticUseCase 统计业务逻辑层
type StatisticUseCase struct {
	dal *dal.StatisticDal
	rdb *redis.Client
}

// NewStatisticUseCase 创建统计业务逻辑层
func NewStatisticUseCase(dal *dal.StatisticDal, rdb *redis.Client) *StatisticUseCase {
	return &StatisticUseCase{
		dal: dal,
		rdb: rdb,
	}
}

// Heatmap 获取热力图数据
// 参数来自 statistic.proto:
// - userId: 用户ID，0表示所有用户
// - startDate: 开始日期 (YYYY-MM-DD)
// - endDate: 结束日期 (YYYY-MM-DD)
// - isAc: 是否只统计AC提交
func (uc *StatisticUseCase) Heatmap(ctx context.Context, req *statistic.HeatmapReq) (*statistic.HeatmapResp, error) {
	if req.StartDate == "" || req.EndDate == "" {
		return nil, errors.BadRequest("参数错误", "日期参数错误")
	}
	// SEC-13 / API-05：日期格式与跨度上限校验，避免超大范围扫描。
	startDate, endDate, err := parseHeatmapRange(req.StartDate, req.EndDate)
	if err != nil {
		return nil, err
	}

	// 口径由数据访问层保证：HeatmapQuery 在 SQL 里显式 AT TIME ZONE 'Asia/Shanghai' 按上海自然日分组，
	// 并在 Go 层补齐区间内 0 值天；本层只做协议字段映射，日期格式/跨度校验见 parseHeatmapRange（SEC-13）。
	cacheKey := fmt.Sprintf("statistic:heatmap:%d:%s:%s:%t", req.UserId, startDate, endDate, req.IsAc)
	result, _, err := data2.GetCacheDalWithTTL[[]dal.DailyCount](ctx, uc.rdb, cacheKey, statisticCacheTTL, func(data *[]dal.DailyCount) error {
		var err error
		*data, err = uc.dal.HeatmapQuery(ctx, startDate, endDate, req.UserId, req.IsAc)
		return err
	})
	if err != nil {
		log.Errorf("StatisticUseCase.Heatmap: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}

	items := make([]*statistic.HeatmapResp_HeatmapItem, len(*result))
	for i, v := range *result {
		items[i] = &statistic.HeatmapResp_HeatmapItem{
			Date:  v.Day.Format("2006-01-02"),
			Count: v.Cnt,
		}
	}

	return &statistic.HeatmapResp{
		Code: 0,
		Data: items,
	}, nil
}

// PeriodCount 获取时间段统计数据
// 参数来自 statistic.proto:
// - userId: 用户ID，-1表示所有用户
func (uc *StatisticUseCase) PeriodCount(ctx context.Context, req *statistic.PeriodCountReq) (*statistic.PeriodCountResp, error) {
	cacheKey := fmt.Sprintf("statistic:period:%d", req.UserId)

	type PeriodCountData struct {
		Submit dal.PeriodSubmitCount
		Ac     dal.PeriodAcCount
	}

	result, _, err := data2.GetCacheDalWithTTL[PeriodCountData](ctx, uc.rdb, cacheKey, statisticCacheTTL, func(data *PeriodCountData) error {
		var err error
		data.Submit, data.Ac, err = uc.dal.GetPeriodCount(req.UserId)
		return err
	})
	if err != nil {
		log.Errorf("StatisticUseCase.PeriodCount: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}

	return &statistic.PeriodCountResp{
		Code: 0,
		Data: &statistic.PeriodData{
			Submit: &statistic.SubmitCount{
				Today:     result.Submit.Today,
				ThisWeek:  result.Submit.ThisWeek,
				LastWeek:  result.Submit.LastWeek,
				ThisMonth: result.Submit.ThisMonth,
				LastMonth: result.Submit.LastMonth,
				ThisYear:  result.Submit.ThisYear,
				LastYear:  result.Submit.LastYear,
				Total:     result.Submit.Total,
			},
			Ac: &statistic.AcCount{
				Today:     result.Ac.Today,
				ThisWeek:  result.Ac.ThisWeek,
				LastWeek:  result.Ac.LastWeek,
				ThisMonth: result.Ac.ThisMonth,
				LastMonth: result.Ac.LastMonth,
				ThisYear:  result.Ac.ThisYear,
				LastYear:  result.Ac.LastYear,
				Total:     result.Ac.Total,
			},
		},
	}, nil
}

func (uc *StatisticUseCase) PlatformPeriodCount(ctx context.Context, userId int64) ([]dal.PlatformPeriodCount, error) {
	cacheKey := fmt.Sprintf("statistic:platform-period:%d", userId)
	platforms := []string{"AtCoder", "NowCoder", "LuoGu", "CodeForces", "QOJ", "LeetCode"}

	result, _, err := data2.GetCacheDalWithTTL[[]dal.PlatformPeriodCount](ctx, uc.rdb, cacheKey, statisticCacheTTL, func(data *[]dal.PlatformPeriodCount) error {
		var err error
		*data, err = uc.dal.GetPlatformPeriodCount(userId, platforms)
		return err
	})
	if err != nil {
		log.Errorf("StatisticUseCase.PlatformPeriodCount: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}

	return *result, nil
}

func (uc *StatisticUseCase) TeamPeriodCount(ctx context.Context, userIds []int64) ([]dal.TeamMemberPeriodCount, error) {
	if len(userIds) == 0 {
		return []dal.TeamMemberPeriodCount{}, nil
	}
	result, err := uc.dal.GetTeamPeriodCount(userIds)
	if err != nil {
		log.Errorf("StatisticUseCase.TeamPeriodCount: %v", err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	return result, nil
}
