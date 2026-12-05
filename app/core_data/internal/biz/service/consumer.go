package service

// consumer.go 是 core_data 的后台任务消费者（2A 起由 asynq + Redis 承载，替代 RabbitMQ）。
//
// At-Least-Once 语义（docs/06 §4A）：
//   - asynq 会把任务重复投递（重试 / 可见性超时），因此 handler 必须幂等：
//     同一 job 在进程内串行执行，且只对终态（success / 已失败的重复投递）安全跳过；
//   - 永久错误返回 asynq.SkipRetry（直接进 archived 死信），瞬态错误原样返回 error，
//     由 asynq 按指数退避重试（MaxRetry 见 event.SpiderRefreshMaxRetry）。

import (
	"context"
	stderrors "errors"
	"fmt"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data/model"
	"jufe-algo/app/core_data/internal/spider"
	"jufe-algo/app/core_data/task"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

const (
	// spiderConsumerConcurrency asynq 并发 worker 数（2A 红线：Concurrency 2）。
	spiderConsumerConcurrency = 2
	// spiderQueueWeight spider 队列权重（与 summary 队列分服务器消费；这里只消费 spider）。
	spiderQueueWeight = 6
	// spiderShutdownTimeout 优雅停机时等待在途任务的时长。
	spiderShutdownTimeout = 30 * time.Second
)

// spider_refresh_jobs.status 取值。
const (
	jobStatusQueued  = "queued"
	jobStatusRunning = "running"
	jobStatusSuccess = "success"
	jobStatusFailed  = "failed"
)

// SpiderLoader 是消费者对抓取用例的最小依赖（单测可替换为 fake）。
type SpiderLoader interface {
	LoadData(jobId int64, userId int64, needAll bool, targetPlatform string, allowShrink bool) error
}

// spiderJobStore 是消费者对 spider_refresh_jobs 状态机的最小依赖（单测可替换为 fake）。
type spiderJobStore interface {
	Status(jobId int64) (string, error)
	RequeueFailed(jobId int64) (bool, error)
	// Source 读取任务来源，用于避免 bind_followup 补跑任务自我递归补投。
	Source(jobId int64) (string, error)
}

// PendingFullSyncDispatcher 是"换绑后待补全量自动补跑"的最小依赖（生产实现 task.BindFollowupDispatcher，单测可 fake）。
type PendingFullSyncDispatcher interface {
	// DispatchPendingFullSync 检查 pending_full_sync 并按需补投一次全量任务，返回新任务 id。
	DispatchPendingFullSync(userId int64) (int64, error)
	// Close 释放投递器持有的连接（幂等）。
	Close() error
}

type spiderJobStoreDB struct {
	db *gorm.DB
}

// Status 读取任务当前状态；任务不存在时返回 gorm.ErrRecordNotFound。
func (s spiderJobStoreDB) Status(jobId int64) (string, error) {
	var row struct {
		Status string
	}
	if err := s.db.Model(&model.SpiderRefreshJob{}).
		Select("status").
		Where("id = ?", jobId).
		Take(&row).Error; err != nil {
		return "", err
	}
	return row.Status, nil
}

// RequeueFailed 用 CAS 把失败任务重新置回 queued（asynq 重试场景），返回是否真正更新到行。
// 带 status 条件避免覆盖已经到达终态（例如被另一次执行成功）的任务。
func (s spiderJobStoreDB) RequeueFailed(jobId int64) (bool, error) {
	result := s.db.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND status = ?", jobId, jobStatusFailed).
		Updates(map[string]interface{}{
			"status":      jobStatusQueued,
			"error":       "",
			"started_at":  nil,
			"finished_at": nil,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// Source 读取任务来源（空字符串表示普通任务）。
func (s spiderJobStoreDB) Source(jobId int64) (string, error) {
	var row struct {
		Source string
	}
	if err := s.db.Model(&model.SpiderRefreshJob{}).
		Select("source").
		Where("id = ?", jobId).
		Take(&row).Error; err != nil {
		return "", err
	}
	return row.Source, nil
}

// Consumer 持有 core_data 的 asynq.Server（spider 队列）。
type Consumer struct {
	redisOpt asynq.RedisClientOpt
	spider   SpiderLoader
	jobs     spiderJobStore
	followup PendingFullSyncDispatcher
	locks    jobLocks

	// retryCountFn 读取 asynq 当前投递的重试次数；asynq 只在自己的私有 context key 中携带，
	// 抽成函数字段便于单测覆盖"asynq 重试"分支。
	retryCountFn func(ctx context.Context) int

	mu     sync.Mutex
	server *asynq.Server
}

// NewConsumer 构造消费者；server 延迟到 Start 时创建，保证模块构造阶段没有后台协程。
func NewConsumer(redisOpt asynq.RedisClientOpt, spider SpiderLoader, db *gorm.DB) *Consumer {
	return &Consumer{
		redisOpt:     redisOpt,
		spider:       spider,
		jobs:         spiderJobStoreDB{db: db},
		followup:     task.NewBindFollowupDispatcher(redisOpt, db),
		retryCountFn: taskRetryCount,
	}
}

// Start 启动 asynq.Server（幂等）；启动失败由 cmd/server 转 fatal。
func (c *Consumer) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.server != nil {
		return nil
	}
	if c.spider == nil || c.jobs == nil {
		return fmt.Errorf("core_data: asynq spider 消费者依赖缺失")
	}
	srv := asynq.NewServer(c.redisOpt, asynq.Config{
		Concurrency:     spiderConsumerConcurrency,
		Queues:          map[string]int{event.QueueSpider: spiderQueueWeight},
		ShutdownTimeout: spiderShutdownTimeout,
	})
	mux := asynq.NewServeMux()
	mux.HandleFunc(event.TypeSpiderRefresh, c.HandleSpiderRefresh)
	if err := srv.Start(mux); err != nil {
		return fmt.Errorf("core_data: 启动 asynq spider 消费者失败: %w", err)
	}
	// asynq 的连接是懒建立的，Start 成功不代表 Redis 可用；启动阶段 Ping 一次，
	// 让"Redis 不可用"在进程启动时直接 fatal，而不是带病监听 HTTP。
	if err := srv.Ping(); err != nil {
		srv.Shutdown()
		return fmt.Errorf("core_data: asynq 连接 Redis 失败: %w", err)
	}
	c.server = srv
	log.Infof("core_data: asynq spider 消费者已启动（concurrency=%d queue=%s）", spiderConsumerConcurrency, event.QueueSpider)
	return nil
}

// Shutdown 优雅停机（幂等）：等待在途任务完成，超时后任务回到 Redis。
func (c *Consumer) Shutdown() {
	c.mu.Lock()
	srv := c.server
	c.server = nil
	c.mu.Unlock()
	if srv != nil {
		log.Info("core_data: asynq spider 消费者优雅停机中...")
		srv.Shutdown()
	}
	// 在途 handler 已排空后再释放补跑投递器的 asynq 连接（幂等）。
	if c.followup != nil {
		if err := c.followup.Close(); err != nil {
			log.Warnf("core_data: 关闭 bind_followup 投递器失败: %v", err)
		}
	}
}

// HandleSpiderRefresh 是 spider:refresh 任务的 asynq handler（导出便于单测）。
func (c *Consumer) HandleSpiderRefresh(ctx context.Context, t *asynq.Task) error {
	payload, err := event.DecodeSpiderRefreshPayload(t.Payload())
	if err != nil {
		// payload 非法属于永久错误：重试不可能变好，直接进 archived 等人工处理。
		log.Errorf("asynq(Spider): 丢弃非法 payload（job 字段缺失或 JSON 损坏）: %v", err)
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}

	// 同一 job 在进程内串行执行：asynq 可能重复投递，串行化后第二个执行能看到第一个的终态。
	release := c.locks.acquire(payload.JobId)
	defer release()

	status, err := c.jobs.Status(payload.JobId)
	if err != nil {
		if stderrors.Is(err, gorm.ErrRecordNotFound) {
			log.Errorf("asynq(Spider): job %d 不存在，跳过（永久错误）", payload.JobId)
			return fmt.Errorf("%w: job %d 不存在", asynq.SkipRetry, payload.JobId)
		}
		// 读状态失败视为瞬态（DB 抖动），交给 asynq 退避重试。
		return fmt.Errorf("asynq(Spider): 读取 job %d 状态失败: %w", payload.JobId, err)
	}
	if skip, reason := shouldSkipSpiderJob(status, c.isRetried(ctx)); skip {
		log.Infof("asynq(Spider): job %d 状态=%s，跳过本次投递（%s）", payload.JobId, status, reason)
		return nil
	}
	if status == jobStatusFailed {
		// asynq 重试：把 job 从 failed CAS 回 queued，后续 startJob/finishJob 的条件更新才有中间态可用。
		requeued, err := c.jobs.RequeueFailed(payload.JobId)
		if err != nil {
			return fmt.Errorf("asynq(Spider): 重排队 job %d 失败: %w", payload.JobId, err)
		}
		if !requeued {
			// 状态已被其他执行推进，重新读一次，避免覆盖终态。
			latest, err := c.jobs.Status(payload.JobId)
			if err != nil {
				return fmt.Errorf("asynq(Spider): 重读 job %d 状态失败: %w", payload.JobId, err)
			}
			if latest == jobStatusSuccess {
				return nil
			}
		}
	}

	err = c.spider.LoadData(payload.JobId, payload.UserId, payload.NeedAll, payload.Platform, payload.AllowShrink)
	if err == nil {
		// 主任务已成功且 finishJob 已释放 uq_spider_jobs_active 活跃索引键，
		// 此时检查「换绑后仍待补全量」的绑定并按需补投（docs/06 §4B）。
		c.dispatchPendingFullSync(payload)
		return nil
	}
	if isPermanentSpiderError(err) {
		log.Errorf("asynq(Spider): job %d 永久错误，跳过重试: %v", payload.JobId, err)
		// 多 %w 同时保留原始错误与 asynq.SkipRetry：上层仍可 errors.Is(err, 原始错误) 做判定，
		// asynq 则按官方语义直接归档、不再做 MaxRetry 次无意义重试（B9）。
		return fmt.Errorf("%w: %w", err, asynq.SkipRetry)
	}
	log.Errorf("asynq(Spider): job %d 抓取失败，交由 asynq 指数退避重试: %v", payload.JobId, err)
	return err
}

// shouldSkipSpiderJob 判定重复投递是否应跳过（At-Least-Once 幂等）。
//
//   - success：抓取已完成，任何重复投递都跳过（重跑只会覆盖成功结果）；
//   - failed：首次投递（retried=false）视为重复投递跳过；asynq 重试（retried=true）
//     允许重跑（先 CAS 回 queued），否则 MaxRetry 形同虚设；
//   - queued / running / 未知状态：正常执行。
func shouldSkipSpiderJob(status string, retried bool) (bool, string) {
	switch status {
	case jobStatusSuccess:
		return true, "任务已成功"
	case jobStatusFailed:
		if !retried {
			return true, "任务已失败，等待用户手动重试"
		}
		return false, ""
	default:
		return false, ""
	}
}

// isRetried 判断当前投递是否为 asynq 的显式重试。
func (c *Consumer) isRetried(ctx context.Context) bool {
	if c.retryCountFn == nil {
		return taskRetryCount(ctx) > 0
	}
	return c.retryCountFn(ctx) > 0
}

// taskRetryCount 返回当前投递已被重试的次数；非 asynq 上下文（如单测）视为 0。
func taskRetryCount(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	n, ok := asynq.GetRetryCount(ctx)
	if !ok {
		return 0
	}
	return n
}

// dispatchPendingFullSync 在主任务成功收尾后检查 platforms.pending_full_sync 并补投全量任务。
//
// 语义（docs/06 §4B）：
//   - 补投失败只记 ERROR 日志，绝不影响已经成功的主任务返回值；
//   - bind_followup 任务自身成功时不再递归补投：若 pending_full_sync 因平台限流跳过等原因未复位，
//     递归会形成紧密的重投循环；交给后续 cron/手动任务收尾时再检查，收敛且不会堆积。
func (c *Consumer) dispatchPendingFullSync(payload event.SpiderRefreshPayload) {
	if c.followup == nil {
		return
	}
	source, err := c.jobs.Source(payload.JobId)
	if err != nil {
		log.Errorf("asynq(Spider): job %d 已成功但读取 source 失败，跳过 bind_followup 补投: %v", payload.JobId, err)
		return
	}
	if source == task.SourceBindFollowup {
		return
	}
	jobId, err := c.followup.DispatchPendingFullSync(payload.UserId)
	if err != nil {
		log.Errorf("asynq(Spider): job %d 已成功但补投 bind_followup 全量任务失败（不影响主任务）: %v", payload.JobId, err)
		return
	}
	if jobId > 0 {
		log.Infof("asynq(Spider): job %d 已成功，发现待补全量绑定，已补投 bind_followup 任务 %d（user=%d）", payload.JobId, jobId, payload.UserId)
	}
}

// isPermanentSpiderError 判定抓取错误是否需要用户/管理员处理后才能恢复（重试无意义）。
func isPermanentSpiderError(err error) bool {
	if err == nil {
		return false
	}
	if stderrors.Is(err, ErrRebindEmptyFetch) {
		return true
	}
	// 平台未配置服务端公用抓取账号（洛谷/QOJ 阶段 2 才由浏览器插件同步）：
	// 服务端重试永远不会成功，必须跳过 asynq 的 MaxRetry 次退避重试（B9）。
	if stderrors.Is(err, spider.ErrCredentialsNotConfigured) {
		return true
	}
	text := err.Error()
	// LoadData 会把批量失败聚合成纯文本错误（fmt.Errorf("%s", errText)），errors.Is 链路会断，
	// 这里保留中文标记兜底，确保“未配置服务端抓取账号”仍按永久错误归档（B9）。
	for _, marker := range []string{"未绑定", "平台插件不存在", "平台未实现", "未配置服务端抓取账号"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// jobLocks 是进程内按 jobId 的互斥锁（带引用计数，避免无限增长）。
type jobLocks struct {
	mu    sync.Mutex
	locks map[int64]*jobLock
}

type jobLock struct {
	mu   sync.Mutex
	refs int
}

// acquire 获取某 job 的互斥锁，返回释放函数。
func (l *jobLocks) acquire(id int64) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[int64]*jobLock)
	}
	entry := l.locks[id]
	if entry == nil {
		entry = &jobLock{}
		l.locks[id] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.locks, id)
		}
		l.mu.Unlock()
	}
}
