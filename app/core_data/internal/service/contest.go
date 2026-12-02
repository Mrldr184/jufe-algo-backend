package service

import (
	"context"
	"cwxu-algo/api/core/v1/contest_log"
	"cwxu-algo/app/common/contracts"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/dal"
	"cwxu-algo/app/core_data/internal/data/model"
	"cwxu-algo/app/core_data/internal/spider"
	stderrors "errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type ContestLogService struct {
	contest_log.UnimplementedContestServer
	sbDal *dal.SpiderDal
	db    *gorm.DB
	rdb   *redis.Client
	// userBridge 由 user 模块注入，进程内直调，替代旧的 userRPC。
	userBridge contracts.UserBridge
}

func (c ContestLogService) GetContestList(ctx context.Context, req *contest_log.GetContestListReq) (*contest_log.GetContestListRes, error) {
	logs, total, err := c.sbDal.GetContestList(ctx, req.UserId, req.Offset, req.Limit, req.Platform)
	if err != nil {
		log.Errorf("contest: 查询比赛数据失败: %v", err)
		return nil, errors.InternalServer("内部服务器错误", "服务暂时不可用，请稍后重试")
	}

	items := make([]*contest_log.ContestLog, 0, len(logs))
	for _, v := range logs {
		items = append(items, &contest_log.ContestLog{
			Id:          uint32(v.ID),
			Platform:    v.Platform,
			ContestId:   v.ContestId,
			ContestName: v.ContestName,
			ContestUrl:  v.ContestUrl,
			TotalCount:  int32(v.TotalCount),
			Time:        unixOrZero(v.Time),
			EndTime:     unixOrZero(v.EndTime),
		})
	}

	return &contest_log.GetContestListRes{
		Code:    0,
		Message: "OK",
		Data:    items,
		Total:   total,
	}, nil
}

func (c ContestLogService) GetContestRanking(ctx context.Context, req *contest_log.GetContestRankingReq) (*contest_log.GetContestRankingRes, error) {
	contestRefID, err := strconv.ParseInt(strings.TrimSpace(req.ContestId), 10, 64)
	if err != nil || contestRefID <= 0 {
		return nil, errors.NotFound("比赛不存在", "未找到比赛")
	}
	var contest model.Contest
	if err := c.db.WithContext(ctx).Where("id = ?", contestRefID).First(&contest).Error; err != nil {
		if stderrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.NotFound("比赛不存在", "未找到比赛")
		}
		log.Errorf("contest: 查询比赛数据失败: %v", err)
		return nil, errors.InternalServer("内部服务器错误", "服务暂时不可用，请稍后重试")
	}

	contestProto := &contest_log.ContestLog{
		Id:          uint32(contest.ID),
		Platform:    contest.Platform,
		ContestId:   contest.ContestId,
		ContestName: contest.ContestName,
		ContestUrl:  contest.ContestUrl,
		TotalCount:  int32(contest.TotalCount),
		Time:        unixOrZeroPtr(contest.Time),
		EndTime:     unixOrZeroPtr(contest.EndTime),
	}

	// 进程内直调 user 模块，替代旧的 userRPC（不再建立跨服务连接）。
	var userIds []int64
	if req.GroupId != nil {
		if c.userBridge == nil {
			return nil, errors.InternalServer("内部服务器错误", "user 模块未就绪")
		}
		ids, err := c.userBridge.GetUserIdsByGroup(ctx, *req.GroupId)
		if err != nil {
			log.Errorf("GetUserIdsByGroup failed: %v", err)
			return nil, errors.InternalServer("内部服务器错误", "获取用户组信息失败")
		}
		userIds = ids
		if len(userIds) == 0 {
			return &contest_log.GetContestRankingRes{
				Code:     0,
				Message:  "OK",
				Contest:  contestProto,
				Data:     make([]*contest_log.RankingItem, 0),
				Problems: make([]*contest_log.ProblemColumn, 0),
				Total:    0,
			}, nil
		}
	}

	allLogs, err := c.sbDal.GetContestParticipants(ctx, contest.ContestId, contest.Platform, userIds)
	if err != nil {
		log.Errorf("contest: 查询比赛数据失败: %v", err)
		return nil, errors.InternalServer("内部服务器错误", "服务暂时不可用，请稍后重试")
	}
	var logs []model.ContestLog
	total := int64(len(allLogs))
	if isContestPlatform(contest.Platform, spider.AtCoder) {
		c.applyAtCoderOfficialRanks(ctx, contest.ContestId, allLogs)
		sortContestLogs(allLogs)
		logs = paginateContestLogs(allLogs, req.Offset, req.Limit)
	} else if isContestPlatform(contest.Platform, spider.CodeForces) {
		c.applyCodeforcesOfficialRanks(ctx, contest.ContestId, allLogs)
		sortContestLogs(allLogs)
		logs = paginateContestLogs(allLogs, req.Offset, req.Limit)
	} else {
		logs, total, err = c.sbDal.GetContestRanking(ctx, contest.ContestId, contest.Platform, req.Offset, req.Limit, userIds)
		if err != nil {
			log.Errorf("contest: 查询比赛数据失败: %v", err)
			return nil, errors.InternalServer("内部服务器错误", "服务暂时不可用，请稍后重试")
		}
	}

	// 批量获取用户信息，一次桥接调用替代原来的 N 次 GetById
	nameMap := c.fetchUserNames(ctx, logs)
	matrix := c.buildContestMatrix(ctx, contest, logs, allLogs)
	if len(matrix.Problems) > 0 {
		contestProto.TotalCount = int32(len(matrix.Problems))
	}

	items := make([]*contest_log.RankingItem, 0, len(logs))
	for _, v := range logs {
		u := nameMap[v.UserID]
		acCount := int32(v.AcCount)
		if len(matrix.Problems) > 0 {
			acCount = matrix.ContestAcCountByUser[v.UserID]
		}
		items = append(items, &contest_log.RankingItem{
			Rank:           int64(v.Rank),
			UserId:         v.UserID,
			Username:       u.Username,
			Name:           u.Name,
			Avatar:         u.Avatar,
			AcCount:        acCount,
			TotalCount:     int32(v.TotalCount),
			Penalty:        matrix.PenaltyByUser[v.UserID],
			ProblemResults: matrix.ResultsByUser[v.UserID],
			GroupId:        u.GroupID,
		})
	}

	return &contest_log.GetContestRankingRes{
		Code:           0,
		Message:        "OK",
		Contest:        contestProto,
		Data:           items,
		Total:          total,
		Problems:       matrix.Problems,
		DegradedReason: matrix.DegradedReason,
	}, nil
}

func sortContestLogs(logs []model.ContestLog) {
	sort.SliceStable(logs, func(i, j int) bool {
		leftRanked := logs[i].Rank > 0
		rightRanked := logs[j].Rank > 0
		if leftRanked != rightRanked {
			return leftRanked
		}
		if logs[i].Rank != logs[j].Rank {
			if logs[i].Rank <= 0 {
				return false
			}
			if logs[j].Rank <= 0 {
				return true
			}
			return logs[i].Rank < logs[j].Rank
		}
		if logs[i].AcCount != logs[j].AcCount {
			return logs[i].AcCount > logs[j].AcCount
		}
		if logs[i].TotalCount != logs[j].TotalCount {
			return logs[i].TotalCount > logs[j].TotalCount
		}
		return logs[i].UserID < logs[j].UserID
	})
}

func paginateContestLogs(logs []model.ContestLog, offset int64, limit int64) []model.ContestLog {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = int64(len(logs))
	}
	start := int(offset)
	if start >= len(logs) {
		return []model.ContestLog{}
	}
	end := start + int(limit)
	if end > len(logs) {
		end = len(logs)
	}
	return logs[start:end]
}

type userInfo struct {
	Avatar   string
	Name     string
	Username string
	GroupID  int64
}

// fetchUserNames 批量获取用户姓名和头像，一次桥接调用。
func (c ContestLogService) fetchUserNames(ctx context.Context, logs []model.ContestLog) map[int64]userInfo {
	result := map[int64]userInfo{}
	if c.userBridge == nil || len(logs) == 0 {
		return result
	}

	// 去重收集 userId
	idSet := map[int64]struct{}{}
	for _, v := range logs {
		if v.UserID != 0 {
			idSet[v.UserID] = struct{}{}
		}
	}
	userIds := make([]int64, 0, len(idSet))
	for id := range idSet {
		userIds = append(userIds, id)
	}

	profiles, err := c.userBridge.GetUsersByIDs(ctx, userIds)
	if err != nil {
		log.Errorf("GetUsersByIDs batch failed: %v", err)
		return result
	}
	for id, p := range profiles {
		result[id] = userInfo{Name: p.Name, Username: p.Username, Avatar: p.Avatar, GroupID: p.GroupID}
	}
	return result
}

func (c ContestLogService) GetUserContestHistory(ctx context.Context, req *contest_log.GetUserContestHistoryReq) (*contest_log.GetUserContestHistoryRes, error) {
	logs, err := c.sbDal.GetContestByUserId(ctx, req.UserId, req.Cursor, req.Limit, req.Platform)
	if err != nil {
		log.Errorf("contest: 查询比赛数据失败: %v", err)
		return nil, errors.InternalServer("内部服务器错误", "服务暂时不可用，请稍后重试")
	}

	items := make([]*contest_log.ContestLog, 0, len(logs))
	for _, v := range logs {
		items = append(items, &contest_log.ContestLog{
			Id:          uint32(v.ID),
			Platform:    v.Platform,
			ContestId:   v.ContestId,
			ContestName: v.ContestName,
			ContestUrl:  v.ContestUrl,
			TotalCount:  int32(v.TotalCount),
			Time:        unixOrZero(v.Time),
			EndTime:     unixOrZero(v.EndTime),
		})
	}

	return &contest_log.GetUserContestHistoryRes{
		Code:    0,
		Message: "OK",
		Data:    items,
	}, nil
}

func unixOrZero(value time.Time) int64 {
	// COALESCE 的 year-1 是 SQL 侧 NULL 的哨兵；驱动按 time.Local 解析时 IsZero 可能为 false，
	// 这里按年份兜底，避免把 NULL 时间输出成 1970 之前的异常时间戳。
	if value.IsZero() || value.Year() <= 1 {
		return 0
	}
	return value.Unix()
}

// unixOrZeroPtr 把可空时间转为 Unix 秒，nil 或零值返回 0。
func unixOrZeroPtr(value *time.Time) int64 {
	if value == nil {
		return 0
	}
	return unixOrZero(*value)
}

func NewContestLogService(sbDal *dal.SpiderDal, data *data.Data, userBridge contracts.UserBridge) *ContestLogService {
	return &ContestLogService{
		sbDal:      sbDal,
		db:         data.DB,
		rdb:        data.RDB,
		userBridge: userBridge,
	}
}
