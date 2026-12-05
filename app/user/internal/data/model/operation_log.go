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
// v1 起 detail 列是 JSONB（NOT NULL DEFAULT '{}'），Go 侧仍用 string 承接：
// PG 会把 text 参数赋值给 jsonb 列，但**所有写入必须是合法 JSON**（统一走 json.Marshal，
// 禁止空串/裸 Sprintf 拼接）；读取侧对非法/空串按 {} 兜底。
// operator_role 由 DB CHECK 约束在 0..3。
type OperationLog struct {
	ID           uint      `gorm:"comment:ID"`
	Service      string    `gorm:"type:varchar(32);not null;default:'';comment:所属模块"`
	OperatorID   int64     `gorm:"index;comment:操作者用户ID"`
	OperatorRole int       `gorm:"comment:操作者角色（0..3）"`
	Action       string    `gorm:"index;comment:操作动作"`
	TargetType   string    `gorm:"index;comment:目标类型"`
	TargetID     int64     `gorm:"index;comment:目标ID"`
	Detail       string    `gorm:"column:detail;type:jsonb;comment:操作详情JSON（DB JSONB；写入必须合法 JSON）"`
	CreatedAt    time.Time `gorm:"index;comment:创建时间"`
}
