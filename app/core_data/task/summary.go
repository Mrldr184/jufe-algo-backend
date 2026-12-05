package task

import (
	"jufe-algo/app/common/event"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
)

// SummaryTask 是 AI 总结任务的生产者（summary 队列，低权重）。
type SummaryTask struct {
	client *asynq.Client
}

func NewSummaryTask(client *asynq.Client) *SummaryTask {
	return &SummaryTask{
		client: client,
	}
}

func (t *SummaryTask) Do(userId int64, typ string) {
	task, err := event.NewSummaryGenerateTask(event.SummaryGeneratePayload{UserId: userId, Type: typ})
	if err != nil {
		log.Errorf("SummaryTask: 构造任务失败: %v", err)
		return
	}
	if t.client == nil {
		log.Errorf("SummaryTask: asynq client 为 nil，跳过投递 user=%d type=%s", userId, typ)
		return
	}
	if _, err := t.client.Enqueue(task); err != nil {
		if isDuplicateEnqueueErr(err) {
			log.Infof("SummaryTask: user=%d type=%s 的任务已在队列中", userId, typ)
			return
		}
		log.Errorf("SummaryTask: 投递 summary 任务失败: %v", err)
	}
}
