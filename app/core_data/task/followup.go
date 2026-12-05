package task

import (
	"errors"
	"sync"

	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

// ErrBindFollowupDispatcherClosed 表示补跑投递器已关闭（停机后不再接受新任务）。
var ErrBindFollowupDispatcherClosed = errors.New("spider task: bind_followup dispatcher 已关闭")

// BindFollowupDispatcher 是「换绑后待补全量自动补跑」的独立生产者。
//
// 它常驻在 asynq 消费者一侧（任务成功、finishJob 释放 uq_spider_jobs_active 活跃键之后触发），
// 因此自己持有 asynq.Client 的生命周期：懒连接 + Close 释放，避免与 HTTP 侧共享同一个 Client。
// 补跑是合并的 kind=bind/platform=” 任务（每用户最多 1 个），不再按平台扇出。
type BindFollowupDispatcher struct {
	redisOpt asynq.RedisClientOpt
	db       *gorm.DB

	mu     sync.Mutex
	task   *SpiderTask
	closed bool
}

func NewBindFollowupDispatcher(redisOpt asynq.RedisClientOpt, db *gorm.DB) *BindFollowupDispatcher {
	return &BindFollowupDispatcher{
		redisOpt: redisOpt,
		db:       db,
	}
}

// DispatchBindFollowup 见 SpiderTask.DispatchBindFollowup。
func (d *BindFollowupDispatcher) DispatchBindFollowup(userId int64) (int64, error) {
	t, err := d.spiderTask()
	if err != nil {
		return 0, err
	}
	return t.DispatchBindFollowup(userId)
}

// Close 释放懒创建的 asynq 连接（幂等；未投递过时无任何网络连接需要释放）。
func (d *BindFollowupDispatcher) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	if d.task == nil || d.task.client == nil {
		return nil
	}
	if closer, ok := d.task.client.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

// spiderTask 懒创建复用同一套建单/投递逻辑的 SpiderTask（首次补跑时才建立 asynq 连接）。
func (d *BindFollowupDispatcher) spiderTask() (*SpiderTask, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, ErrBindFollowupDispatcherClosed
	}
	if d.task == nil {
		if d.db == nil {
			return nil, errors.New("spider task: bind_followup dispatcher 缺少 DB")
		}
		d.task = NewSpiderTaskWithDB(asynq.NewClient(d.redisOpt), d.db)
	}
	return d.task, nil
}
