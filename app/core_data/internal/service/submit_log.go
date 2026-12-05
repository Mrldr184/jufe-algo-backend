package service

import (
	"context"
	"fmt"
	"jufe-algo/api/core/v1/submit_log"
	"jufe-algo/app/common/utils"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"
	"strconv"
	"time"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 提交记录接口单页上限（API-05 / SEC-13）：防止一次拉取全量提交记录。
const (
	maxSubmitLogLimit     = 200
	defaultSubmitLogLimit = 20
)

// normalizeSubmitLogLimit 将调用方传入的 limit 收敛到 [1, maxSubmitLogLimit]，
// 非正数回落到默认值，超限按上限截断。
func normalizeSubmitLogLimit(limit int64) int64 {
	if limit <= 0 {
		return defaultSubmitLogLimit
	}
	if limit > maxSubmitLogLimit {
		return maxSubmitLogLimit
	}
	return limit
}

type SubmitLogService struct {
	submit_log.UnimplementedSubmitServer
	sbDal *dal.SpiderDal
	db    *gorm.DB
	rdb   *redis.Client
}

func (s SubmitLogService) GetSubmitLog(ctx context.Context, req *submit_log.GetSubmitLogReq) (*submit_log.GetSubmitLogRes, error) {
	// 整页提交记录属于敏感体量数据，禁止整对象 INFO 日志（SEC-10）。
	d, err := s.sbDal.GetByUserId(ctx, req.UserId, req.Cursor, normalizeSubmitLogLimit(req.Limit))
	if err != nil {
		log.Errorf("GetSubmitLog: query user=%d failed: %v", req.UserId, err)
		return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
	}
	r := make([]*submit_log.SubmitLog, 0, len(d))
	for _, v := range d {
		r = append(r, submitLogToPB(v))
	}
	return &submit_log.GetSubmitLogRes{
		Data: r,
	}, nil
}

// submitLogToPB 把 v1 表行映射为对外 proto 结构。
// v1 只改 DB 列名（contest_id/problem_name/language），对外 JSON 字段仍是 contest/problem/lang，语义不变。
func submitLogToPB(v model.SubmitLog) *submit_log.SubmitLog {
	return &submit_log.SubmitLog{
		Id:       uint32(v.ID),
		UserId:   v.UserID,
		Platform: v.Platform,
		SubmitId: v.SubmitID,
		Contest:  v.ContestID,
		Problem:  v.ProblemName,
		Lang:     v.Language,
		Status:   v.Verdict,
		Time:     v.Time.Unix(),
	}
}

func (s SubmitLogService) LastSubmitTime(ctx context.Context, req *submit_log.LastSubmitTimeReq) (*submit_log.LastSubmitTimeRes, error) {
	var d []model.SubmitLog
	timesMap := make(map[int64]int64)
	pipe := s.rdb.Pipeline()
	keys := make([]string, 0)
	for _, v := range req.UserIds {
		keys = append(keys, fmt.Sprintf("user:%d:lastSubmitTime", v))
	}
	// 到缓存查
	rVal, _ := s.rdb.MGet(ctx, keys...).Result()
	missUser := make([]int64, 0)
	for i, v := range rVal {
		if v == nil {
			missUser = append(missUser, req.UserIds[i])
			continue
		}
		in, ok := v.(string)
		if !ok {
			continue
		}
		val, _ := strconv.ParseInt(in, 10, 64)
		timesMap[req.UserIds[i]] = val
	}
	// 回源
	if len(missUser) > 0 {
		err := s.db.
			Table("submit_logs").
			Select("DISTINCT ON (user_id) user_id, time").
			Where("user_id IN ?", missUser).
			Order("user_id, time DESC").
			Scan(&d).Error
		if err != nil {
			log.Errorf("LastSubmitTime: query failed: %v", err)
			return nil, errors.InternalServer("内部错误", "服务器内部错误，请稍后重试")
		}
		for _, v := range d {
			timesMap[v.UserID] = v.Time.Unix()
			// 塞入缓存
			pipe.Set(ctx, fmt.Sprintf("user:%d:lastSubmitTime", v.UserID), v.Time.Unix(), 1*time.Hour)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			log.Errorf("LastSubmitTime: pipeline exec failed: %v", err)
		}
	}
	encoded, err := utils.GobEncoder(timesMap)
	if err != nil {
		return nil, errors.InternalServer("内部错误", "编码错误")
	}
	return &submit_log.LastSubmitTimeRes{TimeMap: encoded}, nil
}

func NewSubmitLogService(sbDal *dal.SpiderDal, data *data.Data) *SubmitLogService {
	return &SubmitLogService{
		sbDal: sbDal,
		db:    data.DB,
		rdb:   data.RDB,
	}
}
