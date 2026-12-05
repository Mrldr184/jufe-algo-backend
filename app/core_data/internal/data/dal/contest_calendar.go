package dal

import (
	"context"
	"time"

	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ContestCalendarDal 是平台赛历（contest_calendar）的数据访问层。
type ContestCalendarDal struct {
	db *gorm.DB
}

// NewContestCalendarDal 构造赛历 DAL。
func NewContestCalendarDal(data *data.Data) *ContestCalendarDal {
	return &ContestCalendarDal{db: data.DB}
}

// ContestCalendarListFilter 是赛历列表查询条件（时间均为 UTC）。
type ContestCalendarListFilter struct {
	From      time.Time
	To        time.Time
	Platforms []string
	Phase     string // upcoming / ongoing / finished / all
	Now       time.Time
	Limit     int
	Offset    int
}

// contestPhaseCondition 返回 phase 过滤 SQL（phase 不落库，查询时按 now 与 start_at/end_at 计算）。
func contestPhaseCondition(phase string, now time.Time) (string, []any) {
	switch phase {
	case "upcoming":
		return "start_at > ?", []any{now}
	case "ongoing":
		return "start_at <= ? AND end_at > ?", []any{now, now}
	case "finished":
		return "end_at <= ?", []any{now}
	default: // all / 空
		return "", nil
	}
}

// contestCalendarOrderClause 返回稳定排序（并列一律 platform, platform_contest_id 升序，保证分页稳定）：
//   - upcoming：start_at ASC（最近开赛在前）；
//   - ongoing：end_at ASC（最快结束在前）；
//   - finished：start_at DESC（最近结束在前）；
//   - all：start_at ASC（兜底，与 upcoming 自然顺序一致）。
func contestCalendarOrderClause(phase string) string {
	switch phase {
	case "ongoing":
		return "end_at ASC, platform ASC, platform_contest_id ASC"
	case "finished":
		return "start_at DESC, platform ASC, platform_contest_id ASC"
	default:
		return "start_at ASC, platform ASC, platform_contest_id ASC"
	}
}

// UpsertEvents 批量幂等写入赛历：按 (platform, platform_contest_id) ON CONFLICT 更新，
// first_seen_at 保留首次值，last_seen_at 每轮刷新，raw 必须是合法 JSONB。
func (d *ContestCalendarDal) UpsertEvents(ctx context.Context, events []model.ContestEvent, now time.Time) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	rows := make([]model.ContestEvent, 0, len(events))
	for _, event := range events {
		event.FirstSeenAt = now
		event.LastSeenAt = now
		event.CreatedAt = now
		event.UpdatedAt = now
		rows = append(rows, event)
	}
	result := d.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "platform"}, {Name: "platform_contest_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"title", "url", "start_at", "duration_seconds", "end_at",
			"rule_type", "kind", "source", "raw", "last_seen_at", "updated_at",
		}),
	}).CreateInBatches(&rows, 500)
	if result.Error != nil {
		return 0, result.Error
	}
	return len(rows), nil
}

// List 返回筛选后的赛历行与总数（分页前）；phase 条件与排序见 contestPhaseCondition/contestCalendarOrderClause。
func (d *ContestCalendarDal) List(ctx context.Context, filter ContestCalendarListFilter) ([]model.ContestEvent, int64, error) {
	query := d.db.WithContext(ctx).Model(&model.ContestEvent{}).
		Where("end_at >= ? AND start_at <= ?", filter.From, filter.To)
	if len(filter.Platforms) > 0 {
		query = query.Where("platform IN ?", filter.Platforms)
	}
	if condition, args := contestPhaseCondition(filter.Phase, filter.Now); condition != "" {
		query = query.Where(condition, args...)
	}

	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []model.ContestEvent{}, 0, nil
	}
	var rows []model.ContestEvent
	if err := query.
		Order(contestCalendarOrderClause(filter.Phase)).
		Offset(filter.Offset).
		Limit(filter.Limit).
		Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// LastSyncedAt 返回「筛选后的平台集合」的 MAX(last_seen_at)：
// platforms 为空表示全部平台；无数据返回 (nil, nil)，由调用方映射为 0。
// 刻意不受 from/to 影响（数据新鲜度是平台维度，不是时间窗维度）。
func (d *ContestCalendarDal) LastSyncedAt(ctx context.Context, platforms []string) (*time.Time, error) {
	query := d.db.WithContext(ctx).Model(&model.ContestEvent{})
	if len(platforms) > 0 {
		query = query.Where("platform IN ?", platforms)
	}
	var row struct {
		LastSeenAt *time.Time
	}
	if err := query.Select("MAX(last_seen_at) AS last_seen_at").Scan(&row).Error; err != nil {
		return nil, err
	}
	return row.LastSeenAt, nil
}
