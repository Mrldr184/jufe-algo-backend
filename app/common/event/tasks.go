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
