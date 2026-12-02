package dal

import (
	"context"
	"cwxu-algo/app/common/utils"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// SpiderDal 爬虫数据操作模块
type SpiderDal struct {
	db  *gorm.DB
	rdb *redis.Client
}

func NewSpiderDal(data *data.Data) *SpiderDal {
	return &SpiderDal{
		db:  data.DB,
		rdb: data.RDB,
	}
}

// GetByUserId 根据userId获取提交记录
// 设计思路: Redis 查 ID -> Redis 根据ID 查数据 -> 回源DB -> 降级
//
// 参数:
//   - userId 用户ID
//   - lastTimeUnix 上次获取的时间戳
//   - limit 获取数量
func (s *SpiderDal) GetByUserId(ctx context.Context, userId int64, lastTimeUnix int64, limit int64) ([]model.SubmitLog, error) {
	if lastTimeUnix == -1 {
		lastTimeUnix = 33325619029
	}

	cacheKey := fmt.Sprintf("core:submit_log:user:%d", userId)
	res := s.rdb.ZRevRangeByScore(ctx, cacheKey, &redis.ZRangeBy{
		Max:   fmt.Sprintf("(%d", lastTimeUnix),
		Min:   "-inf",
		Count: limit,
	})
	var sbLog []model.SubmitLog
	ids, err := res.Result()
	t := time.Unix(lastTimeUnix, 0)
	q := s.db.Order("time DESC")
	if userId != -1 {
		q = q.Where("user_id = ? AND time < ?", userId, t)
	} else {
		q = q.Where("time < ?", t)
	}
	dbFunc := func() ([]model.SubmitLog, error) {
		// 降级到纯db
		err := q.Limit(int(limit)).Find(&sbLog).Error
		go func() {
			ctx2, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s.SetCache(ctx2, sbLog, userId)
		}()
		return sbLog, err
	}
	if err != nil {
		return dbFunc()
	}
	// 防止缓存忽悠人
	err = q.Limit(1).Find(&sbLog).Error
	if err != nil || len(ids) < int(limit) || len(sbLog) == 0 || strconv.Itoa(int(sbLog[0].ID)) != ids[0] {
		return dbFunc()
	}
	// 到 Redis 的 Global 查这些ID
	// 构建缓存key
	cacheKeys := make([]string, len(ids))
	for i, id := range ids {
		cacheKeys[i] = fmt.Sprintf("core:submit_log:detail:%s", id)
	}
	r := s.rdb.MGet(ctx, cacheKeys...)
	rVal, err := r.Result()

	// 由于缓存列不存在导致回源
	if err != nil || slices.Contains(rVal, nil) {
		return dbFunc()
	}
	// 命中，解析缓存
	sbLog = make([]model.SubmitLog, 0)
	for _, v := range rVal {
		var l model.SubmitLog
		s, ok := v.(string)
		if !ok {
			return dbFunc()
		}
		_ = utils.GobDecoder([]byte(s), &l)

		sbLog = append(sbLog, l)
	}
	log.Info(sbLog)
	return sbLog, nil
}

// SetCache 缓存提交记录
func (s *SpiderDal) SetCache(ctx context.Context, log []model.SubmitLog, userId int64) {
	pipe := s.rdb.Pipeline()
	// 根据 userId 构建 Zset
	for _, v := range log {
		cacheKey := fmt.Sprintf("core:submit_log:user:%d", userId)
		_ = pipe.ZAdd(ctx, cacheKey, redis.Z{
			Score:  float64(v.Time.Unix()),
			Member: v.ID,
		})
		// 构建缓存key
		cacheKey = fmt.Sprintf("core:submit_log:detail:%d", v.ID)
		_ = pipe.Expire(ctx, cacheKey, 24*time.Hour)
		// 缓存提交记录
		vByte, _ := utils.GobEncoder(v)
		_ = pipe.Set(ctx, cacheKey, vByte, 12*time.Hour)
	}
	_, _ = pipe.Exec(ctx)
}

// 比赛查询使用的公共 SELECT 片段：contests 与 contest_participations JOIN。
const (
	// contestParticipationSelect 比赛主体 + 用户参赛记录列。
	contestParticipationSelect = `c.id AS id, c.platform AS platform, cp.user_id AS user_id,
		c.contest_id AS contest_id, c.contest_name AS contest_name, c.contest_url AS contest_url,
		cp.rank AS rank, cp.ac_count AS ac_count, cp.total_count AS total_count`
	// contestListSelect 仅比赛主体列（不 JOIN 参赛记录时使用）。
	contestListSelect = `c.id AS id, c.platform AS platform, c.contest_id AS contest_id,
		c.contest_name AS contest_name, c.contest_url AS contest_url, c.total_count AS total_count`
	// contestTimeSelect 把可空的比赛时间归一化为 Go time.Time 零值语义（NULL -> 零值）。
	contestTimeSelect = `COALESCE(c.time, TIMESTAMPTZ '0001-01-01 00:00:00+00') AS time, COALESCE(c.end_time, TIMESTAMPTZ '0001-01-01 00:00:00+00') AS end_time`
)

// GetContestByUserId 获取用户比赛历史（contests + contest_participations JOIN，时间游标分页）。
func (s *SpiderDal) GetContestByUserId(ctx context.Context, userId int64, cursor int64, limit int64, platform string) ([]model.ContestLog, error) {
	if cursor == 0 {
		cursor = 33325619029
	}
	t := time.Unix(cursor, 0)

	base := s.db.WithContext(ctx).Table("contests AS c")
	var query *gorm.DB
	if userId == -1 {
		query = base.
			Select(contestListSelect+", "+contestTimeSelect).
			Where("c.time < ?", t)
	} else {
		query = base.
			Joins("JOIN contest_participations cp ON cp.contest_ref_id = c.id").
			Select(contestParticipationSelect+", "+contestTimeSelect).
			Where("cp.user_id = ? AND c.time < ?", userId, t)
	}
	if platform != "" {
		query = query.Where("c.platform = ?", platform)
	}

	var contestLogs []model.ContestLog
	if err := query.
		Order("c.time DESC, c.id DESC").
		Limit(int(limit)).
		Scan(&contestLogs).Error; err != nil {
		return nil, err
	}
	return contestLogs, nil
}

// GetContestList 获取比赛列表（contests 表分页；userId != -1 时按参赛记录过滤）。
func (s *SpiderDal) GetContestList(ctx context.Context, userId int64, offset int64, limit int64, platform string) ([]model.ContestLog, int64, error) {
	base := s.db.WithContext(ctx).Table("contests AS c")
	if userId != -1 {
		base = base.Joins("JOIN contest_participations cp ON cp.contest_ref_id = c.id AND cp.user_id = ?", userId)
	}
	if platform != "" {
		base = base.Where("c.platform = ?", platform)
	}

	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []model.ContestLog{}, 0, nil
	}

	var contestLogs []model.ContestLog
	if err := base.
		Select(contestListSelect + ", " + contestTimeSelect).
		Order("c.time DESC NULLS LAST, c.id DESC").
		Offset(int(offset)).
		Limit(int(limit)).
		Scan(&contestLogs).Error; err != nil {
		return nil, 0, err
	}
	return contestLogs, total, nil
}

// GetContestRanking 获取比赛排行榜（contests + contest_participations JOIN）。
func (s *SpiderDal) GetContestRanking(ctx context.Context, contestId string, platform string, offset int64, limit int64, userIds []int64) ([]model.ContestLog, int64, error) {
	base := s.db.WithContext(ctx).
		Table("contests AS c").
		Joins("JOIN contest_participations cp ON cp.contest_ref_id = c.id").
		Where("c.contest_id = ? AND c.platform = ?", contestId, platform)
	if len(userIds) > 0 {
		base = base.Where("cp.user_id IN ?", userIds)
	}

	var total int64
	if err := base.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var contestLogs []model.ContestLog
	if err := base.
		Select(contestParticipationSelect + ", " + contestTimeSelect).
		Order("CASE WHEN cp.rank > 0 THEN 0 ELSE 1 END ASC").
		Order("cp.rank ASC").
		Order("cp.ac_count DESC").
		Order("cp.total_count DESC").
		Order("cp.user_id ASC").
		Offset(int(offset)).
		Limit(int(limit)).
		Scan(&contestLogs).Error; err != nil {
		return nil, 0, err
	}
	return contestLogs, total, nil
}

// GetContestParticipants 获取比赛全部参赛记录，用于构建逐题矩阵和表头统计。
func (s *SpiderDal) GetContestParticipants(ctx context.Context, contestId string, platform string, userIds []int64) ([]model.ContestLog, error) {
	base := s.db.WithContext(ctx).
		Table("contests AS c").
		Joins("JOIN contest_participations cp ON cp.contest_ref_id = c.id").
		Where("c.contest_id = ? AND c.platform = ?", contestId, platform)
	if len(userIds) > 0 {
		base = base.Where("cp.user_id IN ?", userIds)
	}

	var contestLogs []model.ContestLog
	if err := base.
		Select(contestParticipationSelect + ", " + contestTimeSelect).
		Order("CASE WHEN cp.rank > 0 THEN 0 ELSE 1 END ASC").
		Order("cp.rank ASC").
		Order("cp.ac_count DESC").
		Order("cp.total_count DESC").
		Order("cp.user_id ASC").
		Scan(&contestLogs).Error; err != nil {
		return nil, err
	}
	return contestLogs, nil
}

// SetContestCache 缓存比赛记录
func (s *SpiderDal) SetContestCache(ctx context.Context, logs []model.ContestLog, userId int64, platform string) {
	pipe := s.rdb.Pipeline()

	cacheKey := fmt.Sprintf("core:contest_log:user:%d", userId)
	if platform != "" {
		cacheKey = fmt.Sprintf("core:contest_log:user:%d:%s", userId, platform)
	}

	for _, v := range logs {
		_ = pipe.ZAdd(ctx, cacheKey, redis.Z{
			Score:  float64(v.Time.Unix()),
			Member: v.ID,
		})
		detailKey := fmt.Sprintf("core:contest_log:detail:%d", v.ID)
		_ = pipe.Expire(ctx, detailKey, 24*time.Hour)
		vByte, _ := utils.GobEncoder(v)
		_ = pipe.Set(ctx, detailKey, vByte, 12*time.Hour)
	}
	_, _ = pipe.Exec(ctx)
}
