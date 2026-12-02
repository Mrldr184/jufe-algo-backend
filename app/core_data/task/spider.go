package task

import (
	"cwxu-algo/app/common/event"
	"cwxu-algo/app/core_data/internal/data"
	"cwxu-algo/app/core_data/internal/data/model"
	"errors"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

var ErrActiveRefreshJob = errors.New("active spider refresh job already exists")

// ErrNilAsynqClient 表示生产者未注入 asynq 客户端（装配错误，必须显式失败而不是静默丢任务）。
var ErrNilAsynqClient = errors.New("spider task: asynq client 为 nil")

const activeRefreshJobTTL = 2 * 60 * 60 // seconds

// SpiderTask 是抓取任务的生产者：先落库 spider_refresh_jobs（queued），
// 再投递 asynq spider 队列；投递失败立即把 job 标记 failed，避免出现"永远排队"的僵尸任务。
type SpiderTask struct {
	client *asynq.Client
	db     *gorm.DB
}

func NewSpiderTask(client *asynq.Client, data *data.Data) *SpiderTask {
	return &SpiderTask{
		client: client,
		db:     data.DB,
	}
}

// Do 投递抓取任务。allowShrink=true 表示允许本次全量结果少于旧数据（用于换绑新账号），
// 传 false 时仍由 fetchAndSave 的 rejectIncompleteFullFetch 拦截疑似不完整结果。
func (t *SpiderTask) Do(userId int64, needAll bool, source string, requesterId int64, platform string, allowShrink bool) (int64, error) {
	activeJob, err := t.findActiveJob(userId, platform)
	if err != nil {
		return 0, err
	}
	if activeJob.ID > 0 {
		return int64(activeJob.ID), ErrActiveRefreshJob
	}

	totalPlatforms := int32(0)
	if platform != "" {
		totalPlatforms = 1
	}
	job := model.SpiderRefreshJob{
		UserID:          userId,
		RequesterID:     requesterId,
		Source:          source,
		Status:          "queued",
		NeedAll:         needAll,
		AllowShrink:     allowShrink,
		TargetPlatform:  platform,
		CurrentPlatform: platform,
		TotalPlatforms:  totalPlatforms,
	}
	if err := t.db.Create(&job).Error; err != nil {
		log.Errorf("SpiderTask: create job failed: %v", err)
		return 0, err
	}

	if err := t.enqueue(event.SpiderRefreshPayload{
		UserId:      userId,
		NeedAll:     needAll,
		JobId:       int64(job.ID),
		Platform:    platform,
		AllowShrink: allowShrink,
	}); err != nil {
		log.Errorf("SpiderTask: enqueue spider task failed: %v", err)
		t.markJobFailed(int64(job.ID), err.Error())
		return int64(job.ID), err
	}
	return int64(job.ID), nil
}

// enqueue 把抓取任务投递到 asynq spider 队列。
// 同 job 重复投递会被 asynq TaskID 去重（ErrDuplicateTask），视为已入队成功（At-Least-Once 幂等）。
func (t *SpiderTask) enqueue(payload event.SpiderRefreshPayload) error {
	if t.client == nil {
		return ErrNilAsynqClient
	}
	task, err := event.NewSpiderRefreshTask(payload)
	if err != nil {
		return err
	}
	if _, err := t.client.Enqueue(task); err != nil {
		if isDuplicateEnqueueErr(err) {
			log.Infof("SpiderTask: job %d 已在队列中，跳过重复投递", payload.JobId)
			return nil
		}
		return err
	}
	return nil
}

// markJobFailed 只在中间态（queued/running）上落 failed，避免覆盖已经到达终态的 job。
func (t *SpiderTask) markJobFailed(jobId int64, errText string) {
	if jobId <= 0 {
		return
	}
	if err := t.db.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND status IN ?", jobId, []string{"queued", "running"}).
		Updates(map[string]interface{}{
			"status": "failed",
			"error":  errText,
		}).Error; err != nil {
		log.Errorf("SpiderTask: mark job %d failed: %v", jobId, err)
	}
}

// isDuplicateEnqueueErr 判断 asynq 是否因为 TaskID 冲突拒绝重复投递。
func isDuplicateEnqueueErr(err error) bool {
	return errors.Is(err, asynq.ErrDuplicateTask) || errors.Is(err, asynq.ErrTaskIDConflict)
}

func (t *SpiderTask) findActiveJob(userId int64, platform string) (model.SpiderRefreshJob, error) {
	if err := t.expireStaleActiveJobs(userId, platform); err != nil {
		return model.SpiderRefreshJob{}, err
	}
	var job model.SpiderRefreshJob
	query := t.db.
		Where("user_id = ?", userId).
		Where("status IN ?", []string{"queued", "running"})
	condition, args := ActiveRefreshConflictCondition(platform)
	query = query.Where(condition, args...)
	err := query.Order("updated_at DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.SpiderRefreshJob{}, nil
	}
	return job, err
}

func (t *SpiderTask) expireStaleActiveJobs(userId int64, platform string) error {
	condition, args := ActiveRefreshConflictCondition(platform)
	query := t.db.Model(&model.SpiderRefreshJob{}).
		Where("user_id = ?", userId).
		Where("status IN ?", []string{"queued", "running"}).
		Where("updated_at < NOW() - (? * INTERVAL '1 second')", activeRefreshJobTTL).
		Where(condition, args...)
	return query.Updates(map[string]interface{}{
		"status": "failed",
		"error":  "抓取任务长时间未更新，已自动标记为失败，可重新发起刷新",
	}).Error
}
