package model

import "time"

// operation_logs.service 的取值。第 1A 批把 algo_user 与 algo_core_data 两库合并为
// 单库 algo 后，两个模块共用同一张 operation_logs 表，用 service 列区分归属：
// 写入各自填本模块常量，查询一律按 service 过滤，前端接口返回格式保持不变。
const (
	OperationLogServiceUser     = "user"
	OperationLogServiceCoreData = "core_data"
)

// OperationLog 操作日志（user / core_data 共用表）。
type OperationLog struct {
	ID           uint      `gorm:"comment:ID"`
	Service      string    `gorm:"type:varchar(32);not null;default:'';comment:所属模块"`
	OperatorID   int64     `gorm:"index;comment:操作者用户ID"`
	OperatorRole int       `gorm:"comment:操作者角色"`
	Action       string    `gorm:"index;comment:操作动作"`
	TargetType   string    `gorm:"index;comment:目标类型"`
	TargetID     int64     `gorm:"index;comment:目标ID"`
	Detail       string    `gorm:"type:text;comment:操作详情JSON"`
	CreatedAt    time.Time `gorm:"index;comment:创建时间"`
}
