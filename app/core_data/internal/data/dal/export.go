package dal

// 「历史做题记录导出」数据访问层（03 §2.2/§7.7）：只读 submit_logs，零 schema 变更。
//
// 查询条件固定为：
//
//	user_id = ? AND time >= ? AND time < ? [AND platform IN (?...)] [AND verdict = 'AC']
//	ORDER BY time ASC, id ASC
//
// 时间窗口由 service 层按 unix 秒换算成 time.Time 后下发；命中现有
// idx_submit_logs_user_time (user_id, time DESC) INCLUDE (platform, verdict, problem_key) 索引。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"

	"gorm.io/gorm"
)

// ExportFilter 是提交流水查询条件（时间窗口为 [From, To)）。
type ExportFilter struct {
	UserID    int64
	From      time.Time
	To        time.Time
	Platforms []string // 空=全部平台
	OnlyAc    bool     // true 时只取 verdict='AC'
}

// ExportDal 是导出功能的数据访问层。
type ExportDal struct {
	db *gorm.DB
}

// NewExportDal 构造导出 DAL。
func NewExportDal(data *data.Data) *ExportDal {
	return &ExportDal{db: data.DB}
}

// exportSubmitLogSelect 只取导出需要的列（不含 contest_id/language/raw_status 等无关列）。
const exportSubmitLogSelect = "SELECT id, user_id, platform, problem_key, problem_name, verdict, time FROM submit_logs"

// exportSubmitLogWhere 拼接 WHERE 条件；userFilter 由调用方拼好（单人 = 或批量 IN）。
func exportSubmitLogWhere(builder *strings.Builder, args *[]any, userFilter string, userArgs []any, filter ExportFilter) {
	builder.WriteString(" WHERE ")
	builder.WriteString(userFilter)
	*args = append(*args, userArgs...)
	builder.WriteString(" AND time >= ? AND time < ?")
	*args = append(*args, filter.From, filter.To)
	if len(filter.Platforms) > 0 {
		builder.WriteString(" AND platform IN (")
		for i, platform := range filter.Platforms {
			if i > 0 {
				builder.WriteString(",")
			}
			builder.WriteString("?")
			*args = append(*args, platform)
		}
		builder.WriteString(")")
	}
	if filter.OnlyAc {
		builder.WriteString(" AND verdict = ?")
		*args = append(*args, "AC")
	}
}

// ExportSubmitLogsSQL 构造单用户流水查询 SQL（ORDER BY time ASC, id ASC，导出文件从早到晚）。
func ExportSubmitLogsSQL(filter ExportFilter) (string, []any) {
	var builder strings.Builder
	builder.WriteString(exportSubmitLogSelect)
	args := make([]any, 0, 6+len(filter.Platforms))
	exportSubmitLogWhere(&builder, &args, "user_id = ?", []any{filter.UserID}, filter)
	builder.WriteString(" ORDER BY time ASC, id ASC")
	return builder.String(), args
}

// ExportSubmitLogCountSQL 构造单用户行数预检 SQL（与 ExportSubmitLogsSQL 同条件，供 413 预检）。
func ExportSubmitLogCountSQL(filter ExportFilter) (string, []any) {
	var builder strings.Builder
	builder.WriteString("SELECT COUNT(*) FROM submit_logs")
	args := make([]any, 0, 6+len(filter.Platforms))
	exportSubmitLogWhere(&builder, &args, "user_id = ?", []any{filter.UserID}, filter)
	return builder.String(), args
}

// ExportSubmitLogCountByUserSQL 构造多用户行数预检 SQL（GROUP BY user_id；PR2 创建任务时用）。
func ExportSubmitLogCountByUserSQL(userIDs []int64, filter ExportFilter) (string, []any) {
	var builder strings.Builder
	builder.WriteString("SELECT user_id, COUNT(*) AS cnt FROM submit_logs")
	args := make([]any, 0, len(userIDs)+6+len(filter.Platforms))
	placeholders := make([]string, len(userIDs))
	for i, userID := range userIDs {
		placeholders[i] = "?"
		args = append(args, userID)
	}
	exportSubmitLogWhere(&builder, &args, "user_id IN ("+strings.Join(placeholders, ",")+")", nil, filter)
	builder.WriteString(" GROUP BY user_id")
	return builder.String(), args
}

// ListSubmitLogs 按条件查询单个用户的全部流水（行数由上游 cap 兜底）。
func (d *ExportDal) ListSubmitLogs(ctx context.Context, filter ExportFilter) ([]model.SubmitLog, error) {
	if d == nil || d.db == nil {
		return nil, fmt.Errorf("export dal: 数据库未初始化")
	}
	query, args := ExportSubmitLogsSQL(filter)
	var rows []model.SubmitLog
	if err := d.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// CountSubmitLogs 返回单个用户在筛选条件下的行数（导出前预检，超上限 413）。
func (d *ExportDal) CountSubmitLogs(ctx context.Context, filter ExportFilter) (int64, error) {
	if d == nil || d.db == nil {
		return 0, fmt.Errorf("export dal: 数据库未初始化")
	}
	query, args := ExportSubmitLogCountSQL(filter)
	var count int64
	if err := d.db.WithContext(ctx).Raw(query, args...).Scan(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// ExportUserRowCount 是多用户行数预检结果的一行。
//
// Count 必须显式映射 SQL 别名 cnt（P0 回归）：GORM 默认按字段名 snake_case 找 "count" 列，
// 与 "COUNT(*) AS cnt" 对不上时不会报错而是静默留 0，导致 20 万行上限完全失效。
type ExportUserRowCount struct {
	UserID int64
	Count  int64 `gorm:"column:cnt"`
}

// CountSubmitLogsByUser 返回多个用户各自在筛选条件下的行数（PR2 创建任务时的整包行数预检）。
func (d *ExportDal) CountSubmitLogsByUser(ctx context.Context, userIDs []int64, filter ExportFilter) ([]ExportUserRowCount, error) {
	if d == nil || d.db == nil {
		return nil, fmt.Errorf("export dal: 数据库未初始化")
	}
	if len(userIDs) == 0 {
		return nil, nil
	}
	query, args := ExportSubmitLogCountByUserSQL(userIDs, filter)
	var rows []ExportUserRowCount
	if err := d.db.WithContext(ctx).Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
