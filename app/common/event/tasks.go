package event

// tasks.go 是后台任务的事件契约层（2A 起由 asynq + Redis 承载，替代 RabbitMQ）。
//
// 生产端（app/core_data/task）只用 NewXxxTask 构造任务，
// 消费端（app/core_data/internal/biz/service）只用 DecodeXxx 解析，
// 保证 At-Least-Once 语义下双方对 payload 的字段口径完全一致（沿用 2A 前的 JSON 字段名，
// 便于回滚到 RabbitMQ 时旧消息仍可解析）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hibiken/asynq"
)

// 队列名与任务类型（docs/06 §4A：spider 队列）。
const (
	QueueSpider = "spider"

	TypeSpiderRefresh = "spider:refresh"
)

// 任务处理约束：spider 全量抓取最慢（多平台 + 平台内部重试）。
const (
	SpiderRefreshMaxRetry = 3
	SpiderRefreshTimeout  = 10 * time.Minute
)

// ErrInvalidPayload 表示任务 payload 非法（解码失败或关键字段缺失），属于永久错误，消费端必须 SkipRetry。
var ErrInvalidPayload = errors.New("event: invalid task payload")

// SpiderRefreshPayload 是 spider 队列任务（TypeSpiderRefresh）的 payload。
// 字段名与 2A 前的 SpiderEvent 完全一致，回滚 RabbitMQ 时旧消息可直接解析。
type SpiderRefreshPayload struct {
	UserId      int64  `json:"user_id"`
	NeedAll     bool   `json:"need_all"`
	JobId       int64  `json:"job_id"`
	Platform    string `json:"platform"`
	AllowShrink bool   `json:"allow_shrink"` // 允许全量结果少于旧数据（换绑新账号场景）；旧消息缺该字段即为 false
}

// SpiderTaskID 是 spider 任务的唯一标识（asynq TaskID 去重键）：同一 job 重复投递会被 asynq 拒绝。
func SpiderTaskID(jobId int64) string {
	return fmt.Sprintf("spider-job-%d", jobId)
}

// spiderRefreshTaskOptions 返回 spider 任务的投递选项，单独抽出便于单测逐项断言。
func spiderRefreshTaskOptions(jobId int64) []asynq.Option {
	return []asynq.Option{
		asynq.Queue(QueueSpider),
		asynq.MaxRetry(SpiderRefreshMaxRetry),
		asynq.Timeout(SpiderRefreshTimeout),
		asynq.TaskID(SpiderTaskID(jobId)),
	}
}

// NewSpiderRefreshTask 编码 spider 抓取任务（含队列、重试、超时、TaskID 去重）。
func NewSpiderRefreshTask(p SpiderRefreshPayload) (*asynq.Task, error) {
	if p.JobId <= 0 {
		return nil, fmt.Errorf("%w: job_id 必须为正数", ErrInvalidPayload)
	}
	if p.UserId <= 0 {
		return nil, fmt.Errorf("%w: user_id 必须为正数", ErrInvalidPayload)
	}
	payload := p
	payload.Platform = strings.TrimSpace(payload.Platform)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("event: 编码 spider 任务失败: %w", err)
	}
	return asynq.NewTask(TypeSpiderRefresh, body, spiderRefreshTaskOptions(payload.JobId)...), nil
}

// DecodeSpiderRefreshPayload 解析 spider 任务 payload；返回错误时消费端应 SkipRetry。
func DecodeSpiderRefreshPayload(data []byte) (SpiderRefreshPayload, error) {
	var p SpiderRefreshPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}
	if p.JobId <= 0 {
		return p, fmt.Errorf("%w: job_id 必须为正数", ErrInvalidPayload)
	}
	if p.UserId <= 0 {
		return p, fmt.Errorf("%w: user_id 必须为正数", ErrInvalidPayload)
	}
	p.Platform = strings.TrimSpace(p.Platform)
	return p, nil
}

// ---------------------------------------------------------------- 历史做题记录导出（异步 ZIP）

// 导出队列与任务类型（03 §7.2）：独立队列 + 独立消费者（并发 1），不与 spider 抢并发池。
const (
	QueueExport   = "export"
	TypeExportJob = "export:job"
)

// 导出任务处理约束（05 §2）：最多重试 1 次、单任务超时 10 分钟（不支持取消）。
const (
	ExportJobMaxRetry = 1
	ExportJobTimeout  = 10 * time.Minute
)

// ExportJobPayload 是导出队列任务（TypeExportJob）的 payload。
//
// Redis hash（export:job:v1:<jobId>）是任务状态唯一真相；payload 只携带生成 ZIP 所需的
// 查询参数（from/to/platforms/onlyAc 不在 hash 里）。worker 会重新解析成员并重算行数，
// 因此排队期间班级/团队变化不会导出过期名单。
type ExportJobPayload struct {
	JobID      string   `json:"job_id"`
	OperatorID int64    `json:"operator_id"`
	Scope      string   `json:"scope"`
	TargetID   int64    `json:"target_id"`
	From       int64    `json:"from"`
	To         int64    `json:"to"`
	Platforms  []string `json:"platforms"`
	OnlyAc     bool     `json:"only_ac"`
	Format     string   `json:"format"`
}

// ExportJobTaskID 是导出任务的 asynq 唯一标识（TaskID=jobId）：同一 job 重复投递会被 asynq 拒绝。
func ExportJobTaskID(jobID string) string {
	return jobID
}

// exportJobTaskOptions 返回导出任务的投递选项，单独抽出便于单测逐项断言。
func exportJobTaskOptions(jobID string) []asynq.Option {
	return []asynq.Option{
		asynq.Queue(QueueExport),
		asynq.MaxRetry(ExportJobMaxRetry),
		asynq.Timeout(ExportJobTimeout),
		asynq.TaskID(ExportJobTaskID(jobID)),
	}
}

// NewExportJobTask 编码导出任务（含队列、重试、超时、TaskID 去重）。
func NewExportJobTask(p ExportJobPayload) (*asynq.Task, error) {
	payload, err := normalizeExportJobPayload(p)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("event: 编码导出任务失败: %w", err)
	}
	return asynq.NewTask(TypeExportJob, body, exportJobTaskOptions(payload.JobID)...), nil
}

// DecodeExportJobPayload 解析导出任务 payload；返回错误时消费端应 SkipRetry。
func DecodeExportJobPayload(data []byte) (ExportJobPayload, error) {
	var p ExportJobPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return p, fmt.Errorf("%w: %v", ErrInvalidPayload, err)
	}
	return normalizeExportJobPayload(p)
}

// normalizeExportJobPayload 归一化并校验 payload（jobId 必须是 32 位小写 hex）。
func normalizeExportJobPayload(p ExportJobPayload) (ExportJobPayload, error) {
	p.JobID = strings.TrimSpace(p.JobID)
	if !IsExportJobID(p.JobID) {
		return p, fmt.Errorf("%w: job_id 必须是 32 位小写 hex", ErrInvalidPayload)
	}
	if p.OperatorID <= 0 {
		return p, fmt.Errorf("%w: operator_id 必须为正数", ErrInvalidPayload)
	}
	p.Scope = strings.TrimSpace(p.Scope)
	if p.Scope != "class" && p.Scope != "team" {
		return p, fmt.Errorf("%w: scope 只能是 class/team", ErrInvalidPayload)
	}
	if p.TargetID <= 0 {
		return p, fmt.Errorf("%w: target_id 必须为正数", ErrInvalidPayload)
	}
	p.Format = strings.ToLower(strings.TrimSpace(p.Format))
	if p.Format != "csv" && p.Format != "txt" {
		return p, fmt.Errorf("%w: format 只能是 csv/txt", ErrInvalidPayload)
	}
	if p.From < 0 || p.To <= p.From {
		return p, fmt.Errorf("%w: 非法时间窗口 from=%d to=%d", ErrInvalidPayload, p.From, p.To)
	}
	platforms := make([]string, 0, len(p.Platforms))
	for _, platform := range p.Platforms {
		if trimmed := strings.TrimSpace(platform); trimmed != "" {
			platforms = append(platforms, trimmed)
		}
	}
	p.Platforms = platforms
	return p, nil
}

// IsExportJobID 判断 jobId 是否为 32 位小写 hex（crypto/rand 16 字节；下载路径白名单校验复用）。
func IsExportJobID(jobID string) bool {
	if len(jobID) != 32 {
		return false
	}
	for i := 0; i < len(jobID); i++ {
		c := jobID[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
