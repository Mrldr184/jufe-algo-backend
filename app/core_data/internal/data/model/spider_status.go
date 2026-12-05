package model

import "time"

// 同步状态机内部取值（对外 idle 映射为 never，其余同名）。
const (
	SpiderSyncStatusIdle    = "idle"
	SpiderSyncStatusQueued  = "queued"
	SpiderSyncStatusRunning = "running"
	SpiderSyncStatusSuccess = "success"
	SpiderSyncStatusFailed  = "failed"
)

// 同步模式：server=服务端抓取，plugin=浏览器插件同步（洛谷/QOJ）。
const (
	SpiderSyncModeServer = "server"
	SpiderSyncModePlugin = "plugin"
)

// 刷新任务类型。
const (
	SpiderJobKindCron    = "cron"
	SpiderJobKindManual  = "manual"
	SpiderJobKindBind    = "bind"
	SpiderJobKindPlugin  = "plugin" // 预留枚举，本轮不产生
	SpiderJobKindRebuild = "rebuild"
)

// 刷新任务状态（对外只暴露 queued/running/success/failed，expired 映射为 failed）。
const (
	SpiderJobStatusQueued  = "queued"
	SpiderJobStatusRunning = "running"
	SpiderJobStatusSuccess = "success"
	SpiderJobStatusFailed  = "failed"
	SpiderJobStatusExpired = "expired"
)

// SpiderSyncStatus 是 (user_id, platform) 维度的同步状态机：进度、断点、待补全量标记都在这。
// 绑定（platforms）与同步进度解耦；解绑/删号由复合外键级联删除。
type SpiderSyncStatus struct {
	UserID             int64      `gorm:"column:user_id;primaryKey;comment:用户ID"`
	Platform           string     `gorm:"column:platform;primaryKey;comment:平台"`
	Mode               string     `gorm:"column:mode;comment:同步模式 server/plugin"`
	Status             string     `gorm:"column:status;comment:状态 idle/queued/running/success/failed"`
	LastStartedAt      *time.Time `gorm:"column:last_started_at;comment:最近开始抓取时间"`
	LastFinishedAt     *time.Time `gorm:"column:last_finished_at;comment:最近结束抓取时间"`
	LastSuccessAt      *time.Time `gorm:"column:last_success_at;comment:最近成功抓取时间"`
	LastError          string     `gorm:"column:last_error;type:text;comment:最近失败原因"`
	LastFetchedCount   int64      `gorm:"column:last_fetched_count;comment:最近抓取提交数"`
	ConsecutiveFailure int64      `gorm:"column:consecutive_failure;comment:连续失败次数"`
	HeadSubmitID       string     `gorm:"column:head_submit_id;comment:插件同步断点（最新 submit_id，空=从头）"`
	PendingFullSync    bool       `gorm:"column:pending_full_sync;comment:待补全量（新绑/换绑后置 true，成功全量抓取后复位）"`
	UpdatedAt          time.Time  `gorm:"column:updated_at;comment:更新时间"`
}

// TableName 固定表名。
func (SpiderSyncStatus) TableName() string { return "spider_sync_statuses" }

// SpiderRefreshJob 是单一任务状态机：一次刷新任务一行。
// platform=” 表示全平台；活跃唯一 (user_id, platform, kind) WHERE status IN ('queued','running')。
type SpiderRefreshJob struct {
	ID           int64      `gorm:"column:id;primaryKey;comment:任务ID"`
	UserID       int64      `gorm:"column:user_id;comment:目标用户ID"`
	Platform     string     `gorm:"column:platform;comment:平台，空表示全部"`
	Kind         string     `gorm:"column:kind;comment:任务类型 cron/manual/bind/plugin/rebuild"`
	Source       string     `gorm:"column:source;comment:来源标记"`
	RequestedBy  int64      `gorm:"column:requested_by;comment:发起用户ID（0=cron/系统）"`
	Status       string     `gorm:"column:status;comment:状态 queued/running/success/failed/expired"`
	Attempts     int        `gorm:"column:attempts;comment:尝试次数"`
	CreatedAt    time.Time  `gorm:"column:created_at;comment:创建时间"`
	StartedAt    *time.Time `gorm:"column:started_at;comment:开始时间"`
	FinishedAt   *time.Time `gorm:"column:finished_at;comment:结束时间"`
	ErrorCode    string     `gorm:"column:error_code;comment:错误码"`
	ErrorMessage string     `gorm:"column:error_message;type:text;comment:错误信息"`
}

// TableName 固定表名。
func (SpiderRefreshJob) TableName() string { return "spider_refresh_jobs" }
