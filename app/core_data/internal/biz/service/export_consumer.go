package service

// export_consumer.go 是历史做题记录异步导出的独立 asynq 消费者（03 §7.3）。
//
// 为什么独立 Server：ZIP 生成会吃 CPU 与 PG 扫描，不能和 spider 抢同一个并发池
// （否则大导出会拖慢抓取，反之亦然）。并发固定 1、重试 1 次、单任务超时 10 分钟。
//
// 启动失败不 fatal：导出是新增能力，module 会把异步接口降级为 503（EXPORT_ENABLED=false 同效），
// 绝不因为新功能拖垮主站。
//
// At-Least-Once：asynq 可能重复投递，worker 入口（RunExportJob）已做幂等
// （success+文件存在直接返回；running 未超时跳过）。

import (
	"context"
	"fmt"
	"sync"
	"time"

	"jufe-algo/app/common/event"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
)

const (
	// exportConsumerConcurrency 导出 worker 并发（05 §2 定稿：并发 1）。
	exportConsumerConcurrency = 1
	// exportQueueWeight export 队列权重（独立 Server 只消费该队列）。
	exportQueueWeight = 1
	// exportShutdownTimeout 优雅停机等待在途 ZIP 生成的时长。
	exportShutdownTimeout = 30 * time.Second
)

// ExportJobRunner 是消费者对导出 worker 的最小依赖（生产实现 *core_data/internal/service.ExportService）。
type ExportJobRunner interface {
	RunExportJob(ctx context.Context, payload event.ExportJobPayload) error
}

// ExportConsumer 持有导出队列的 asynq.Server（Start 前不创建任何后台协程）。
type ExportConsumer struct {
	redisOpt asynq.RedisClientOpt
	runner   ExportJobRunner

	mu     sync.Mutex
	server *asynq.Server
}

// NewExportConsumer 构造导出消费者；server 延迟到 Start 时创建。
func NewExportConsumer(redisOpt asynq.RedisClientOpt, runner ExportJobRunner) *ExportConsumer {
	return &ExportConsumer{redisOpt: redisOpt, runner: runner}
}

// Start 启动 asynq.Server（幂等）并 Ping 一次，确保 Redis 真可用。
// 启动失败由 module 记 error 并把异步接口降级 503，不返回 fatal（03 §16 第 2 条）。
func (c *ExportConsumer) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != nil {
		return nil
	}
	if c.runner == nil {
		return fmt.Errorf("core_data: asynq export 消费者依赖缺失")
	}
	server := asynq.NewServer(c.redisOpt, asynq.Config{
		Concurrency:     exportConsumerConcurrency,
		Queues:          map[string]int{event.QueueExport: exportQueueWeight},
		ShutdownTimeout: exportShutdownTimeout,
	})
	mux := asynq.NewServeMux()
	mux.HandleFunc(event.TypeExportJob, HandleExportJob(c.runner))
	if err := server.Start(mux); err != nil {
		return fmt.Errorf("core_data: 启动 asynq export 消费者失败: %w", err)
	}
	// asynq 连接懒建立：Start 成功不代表 Redis 可用，启动阶段 Ping 一次。
	if err := server.Ping(); err != nil {
		server.Shutdown()
		return fmt.Errorf("core_data: asynq export 消费者连接 Redis 失败: %w", err)
	}
	c.server = server
	log.Infof("core_data: asynq export 消费者已启动（concurrency=%d queue=%s）", exportConsumerConcurrency, event.QueueExport)
	return nil
}

// Shutdown 优雅停机（幂等）：等待在途 ZIP 生成完成，超时任务回到 Redis 由重启后的 worker 重跑。
func (c *ExportConsumer) Shutdown() {
	c.mu.Lock()
	server := c.server
	c.server = nil
	c.mu.Unlock()
	if server != nil {
		log.Info("core_data: asynq export 消费者优雅停机中...")
		server.Shutdown()
	}
}

// HandleExportJob 返回 asynq handler：payload 非法属于永久错误 → SkipRetry；
// 其余错误原样返回，交给 asynq 按 MaxRetry=1 重试（worker 内部已落 failed 状态与审计）。
func HandleExportJob(runner ExportJobRunner) func(ctx context.Context, task *asynq.Task) error {
	return func(ctx context.Context, task *asynq.Task) error {
		if runner == nil {
			return fmt.Errorf("%w: 导出 runner 未注入", asynq.SkipRetry)
		}
		payload, err := event.DecodeExportJobPayload(task.Payload())
		if err != nil {
			log.Errorf("asynq(Export): 丢弃非法 payload: %v", err)
			return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
		}
		return runner.RunExportJob(ctx, payload)
	}
}
