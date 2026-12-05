package service

// consumer.go 是 agent 模块的 asynq 消费者（summary 队列，2A 起替代 RabbitMQ）。
// agent 默认关闭；ENABLE_AGENT=1 时由 agent.Module.StartWorkers 启动本消费者。

import (
	"context"
	"fmt"
	"jufe-algo/app/common/event"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
)

const (
	// summaryConsumerConcurrency asynq 并发 worker 数（AI 调用较慢，保持 2）。
	summaryConsumerConcurrency = 2
	// summaryQueueWeight 只消费 summary 队列；spider 队列由 core_data 消费。
	summaryQueueWeight = 1
	// summaryShutdownTimeout 优雅停机等待在途 AI 任务的时长。
	summaryShutdownTimeout = 30 * time.Second
)

// SummaryGenerator 是消费者对 AI 总结用例的最小依赖（单测可替换为 fake）。
type SummaryGenerator interface {
	PersonalLastDay(userId int64) error
	PersonalRecent(userId int64) error
}

// Consumer 持有 agent 的 asynq.Server（summary 队列）。
type Consumer struct {
	redisOpt asynq.RedisClientOpt
	summary  SummaryGenerator

	mu     sync.Mutex
	server *asynq.Server
}

func NewConsumer(redisOpt asynq.RedisClientOpt, summary SummaryGenerator) *Consumer {
	return &Consumer{
		redisOpt: redisOpt,
		summary:  summary,
	}
}

// Start 启动 asynq.Server（幂等）；失败返回给 cmd/server 转 fatal。
func (c *Consumer) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != nil {
		return nil
	}
	if c.summary == nil {
		return fmt.Errorf("agent: summary 用例依赖缺失")
	}
	srv := asynq.NewServer(c.redisOpt, asynq.Config{
		Concurrency:     summaryConsumerConcurrency,
		Queues:          map[string]int{event.QueueSummary: summaryQueueWeight},
		ShutdownTimeout: summaryShutdownTimeout,
	})
	mux := asynq.NewServeMux()
	mux.HandleFunc(event.TypeSummaryGenerate, c.HandleSummaryGenerate)
	if err := srv.Start(mux); err != nil {
		return fmt.Errorf("agent: 启动 asynq summary 消费者失败: %w", err)
	}
	// asynq 连接懒建立：Start 成功后 Ping 一次，Redis 不可用时启动阶段直接 fatal。
	if err := srv.Ping(); err != nil {
		srv.Shutdown()
		return fmt.Errorf("agent: asynq 连接 Redis 失败: %w", err)
	}
	c.server = srv
	log.Infof("agent: asynq summary 消费者已启动（concurrency=%d queue=%s）", summaryConsumerConcurrency, event.QueueSummary)
	return nil
}

// Shutdown 优雅停机（幂等）。
func (c *Consumer) Shutdown() {
	c.mu.Lock()
	srv := c.server
	c.server = nil
	c.mu.Unlock()
	if srv == nil {
		return
	}
	log.Info("agent: asynq summary 消费者优雅停机中...")
	srv.Shutdown()
}

// HandleSummaryGenerate 是 summary:generate 任务的 asynq handler（导出便于单测）。
func (c *Consumer) HandleSummaryGenerate(ctx context.Context, t *asynq.Task) error {
	payload, err := event.DecodeSummaryGeneratePayload(t.Payload())
	if err != nil {
		log.Errorf("asynq(Summary): 丢弃非法 payload: %v", err)
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}

	var runErr error
	switch payload.Type {
	case event.SummaryTypePersonalLastDay:
		runErr = c.summary.PersonalLastDay(payload.UserId)
	case event.SummaryTypePersonalRecent:
		runErr = c.summary.PersonalRecent(payload.UserId)
	default:
		// 未知类型重试不会变好，直接进 archived 死信等人工处理。
		log.Errorf("asynq(Summary): 未知总结类型 %q（user=%d），跳过重试", payload.Type, payload.UserId)
		return fmt.Errorf("%w: 未知总结类型 %q", asynq.SkipRetry, payload.Type)
	}
	if runErr != nil {
		log.Errorf("asynq(Summary): user=%d type=%s 生成失败，交由 asynq 退避重试: %v", payload.UserId, payload.Type, runErr)
		return runErr
	}
	return nil
}
