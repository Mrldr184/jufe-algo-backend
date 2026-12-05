package dal

import (
	"context"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	"time"

	"gorm.io/gorm"
)

// SpiderDal 爬虫数据操作模块。
// 3 批起提交记录/比赛记录不再走 Redis 缓存（详见 GetByUserId 注释），只保留 DB 查询。
type SpiderDal struct {
	db *gorm.DB
}

func NewSpiderDal(data *data.Data) *SpiderDal {
	return &SpiderDal{
		db: data.DB,
	}
}

// GetByUserId 根据 userId 按时间游标分页查询提交记录。
//
// 3 批起直接查 DB，不再维护 Redis ZSet + detail 明细缓存（DATA-12/SPIDER-10）：
//   - 原方案每次读取要 ZRevRange + MGet N 个 detail key，再比对 DB 防"缓存忽悠"，读放大严重；
//   - detail 缓存失效依赖全库 SCAN "core:submit_log:detail:*"，在 Redis 单线程上会卡住线上请求；
//   - 该查询命中 idx_submit_logs_user_time (user_id, time DESC)，直接回源成本可控。
//
// 参数:
//   - userId 用户ID（-1 表示全站）
//   - lastTimeUnix 上次获取的时间戳游标（-1 表示从头开始）
//   - limit 获取数量
func (s *SpiderDal) GetByUserId(ctx context.Context, userId int64, lastTimeUnix int64, limit int64) ([]model.SubmitLog, error) {
	if lastTimeUnix == -1 {
		lastTimeUnix = 33325619029
	}
	t := time.Unix(lastTimeUnix, 0)
	q := s.db.WithContext(ctx).Order("time DESC")
	if userId != -1 {
		q = q.Where("user_id = ? AND time < ?", userId, t)
	} else {
		q = q.Where("time < ?", t)
	}

	var sbLog []model.SubmitLog
	if err := q.Limit(int(limit)).Find(&sbLog).Error; err != nil {
		return nil, err
	}
	return sbLog, nil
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
