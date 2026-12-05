package task

import (
	"errors"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"strings"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

var ErrActiveRefreshJob = errors.New("active spider refresh job already exists")

// ErrNilAsynqClient 表示生产者未注入 asynq 客户端（装配错误，必须显式失败而不是静默丢任务）。
var ErrNilAsynqClient = errors.New("spider task: asynq client 为 nil")

// ErrInvalidUserID 表示调用方传入了非法的目标用户（不落库、不投递）。
var ErrInvalidUserID = errors.New("spider task: user_id 必须为正数")

const (
	activeRefreshJobTTL = 2 * 60 * 60 // seconds

	// activeJobStatusesSQL 是任务"中间态"的唯一定义（docs/06 §4A/§4B）。
	// 所有中间态写回都必须带该条件：asynq 是 At-Least-Once，迟到/重复的写入不能把
	// 已经到达终态（success/failed）的任务覆盖回中间态。
	activeJobStatusesSQL = "status IN ('queued','running')"

	// jobStatusQueued/jobStatusRunning/jobStatusFailed 与 migrations/0001_v2_schema.sql
	// 的 CHECK 约束以及唯一活跃索引 uq_spider_jobs_active 的条件保持一致。
	jobStatusQueued  = "queued"
	jobStatusRunning = "running"
	jobStatusFailed  = "failed"

	// SourceBindFollowup 是"换绑后仍有平台待补全量（platforms.pending_full_sync=TRUE）"时
	// 自动补投的全量任务来源标记（docs/06 §4B）。
	SourceBindFollowup = "bind_followup"
)

// asynqEnqueuer 是 SpiderTask 对 asynq 生产端的最小依赖（单测可替换为 fake）。
type asynqEnqueuer interface {
	Enqueue(task *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error)
}

// spiderJobStore 是 SpiderTask 对存储层的最小依赖（单测可替换为内存 fake）。
//
// 之所以抽成接口而不是直接持有 *gorm.DB：任务状态机与"换绑补跑"判定是本包的核心逻辑，
// 需要在不依赖真实 PostgreSQL、也不引入 sqlmock 等新依赖的前提下做行为级单测。
type spiderJobStore interface {
	// CreateJob 直接 INSERT spider_refresh_jobs（queued）。
	// 命中活跃任务的部分唯一索引 uq_spider_jobs_active 时返回 PG 23505 错误。
	CreateJob(job *model.SpiderRefreshJob) error
	// ExpireStaleActiveJobs 把长时间未更新的活跃任务推进到 failed，释放唯一活跃索引键。
	ExpireStaleActiveJobs(userId int64, platform string) error
	// ActiveJobID 返回与本次刷新范围冲突的活跃任务 id（找不到返回 0，仅用于错误响应）。
	ActiveJobID(userId int64, platform string) (int64, error)
	// MarkJobFailed 在活跃态条件下把任务落 failed（投递失败兜底）。
	MarkJobFailed(jobId int64, errText string)
	// HasPendingFullSync 判断该用户是否还有 pending_full_sync=TRUE 的平台绑定。
	HasPendingFullSync(userId int64) (bool, error)
}

// SpiderTask 是抓取任务的生产者：先落库 spider_refresh_jobs（queued），
// 再投递 asynq spider 队列；投递失败立即把 job 标记 failed，避免出现"永远排队"的僵尸任务。
type SpiderTask struct {
	client asynqEnqueuer
	store  spiderJobStore
}

func NewSpiderTask(client *asynq.Client, data *data.Data) *SpiderTask {
	return NewSpiderTaskWithDB(client, data.DB)
}

// NewSpiderTaskWithDB 与 NewSpiderTask 等价，但只依赖 *gorm.DB：
// 供已经持有共享 DB 的装配方（如 asynq 消费者侧的补跑投递）复用同一套建单/投递逻辑。
func NewSpiderTaskWithDB(client *asynq.Client, db *gorm.DB) *SpiderTask {
	// 注意：*asynq.Client 为 nil 时不能直接赋给接口（会得到非 nil 接口），必须显式判空。
	var enqueuer asynqEnqueuer
	if client != nil {
		enqueuer = client
	}
	return &SpiderTask{
		client: enqueuer,
		store:  &gormSpiderJobStore{db: db},
	}
}

// Do 投递抓取任务。allowShrink=true 表示允许本次全量结果少于旧数据（用于换绑新账号），
// 传 false 时仍由 fetchAndSave 的 rejectIncompleteFullFetch 拦截疑似不完整结果。
//
// 并发建单（docs/06 §4B）：不再"先查活跃任务再插入"（那存在 TOCTOU 竞态），
// 而是直接 INSERT 并依赖部分唯一索引 uq_spider_jobs_active 兜底；
// 捕获 PG 23505 后先清理过期僵尸任务重试一次，仍冲突才返回 ErrActiveRefreshJob。
func (t *SpiderTask) Do(userId int64, needAll bool, source string, requesterId int64, platform string, allowShrink bool) (int64, error) {
	if userId <= 0 {
		return 0, ErrInvalidUserID
	}
	job := buildRefreshJob(userId, needAll, source, requesterId, platform, allowShrink)
	if err := t.store.CreateJob(&job); err != nil {
		if !isActiveJobUniqueViolation(err) {
			log.Errorf("SpiderTask: create job failed: %v", err)
			return 0, err
		}
		return t.retryAfterExpiringStaleActiveJob(userId, needAll, source, requesterId, platform, allowShrink)
	}
	return t.enqueueJob(job)
}

// retryAfterExpiringStaleActiveJob 处理唯一活跃索引冲突：冲突可能只是过期僵尸任务占着索引键
// （进程被杀 / 长时间无更新），先按 activeRefreshJobTTL 过期它们，再重试一次 INSERT；
// 重试仍冲突说明确有活跃任务在跑，返回 ErrActiveRefreshJob 与活跃任务 id 供上层提示。
func (t *SpiderTask) retryAfterExpiringStaleActiveJob(userId int64, needAll bool, source string, requesterId int64, platform string, allowShrink bool) (int64, error) {
	if err := t.store.ExpireStaleActiveJobs(userId, platform); err != nil {
		log.Errorf("SpiderTask: expire stale active jobs failed: %v", err)
		return 0, err
	}
	job := buildRefreshJob(userId, needAll, source, requesterId, platform, allowShrink)
	if err := t.store.CreateJob(&job); err != nil {
		if !isActiveJobUniqueViolation(err) {
			log.Errorf("SpiderTask: create job failed after expiring stale jobs: %v", err)
			return 0, err
		}
		activeJobId, lookupErr := t.store.ActiveJobID(userId, platform)
		if lookupErr != nil {
			log.Errorf("SpiderTask: lookup active job failed: %v", lookupErr)
		}
		log.Infof("SpiderTask: user=%d platform=%q 已有活跃抓取任务 %d，拒绝重复建单", userId, job.TargetPlatform, activeJobId)
		return activeJobId, ErrActiveRefreshJob
	}
	return t.enqueueJob(job)
}

// enqueueJob 投递刚落库的 job；入队失败立即把任务落 failed（避免"永远排队"的僵尸任务）。
func (t *SpiderTask) enqueueJob(job model.SpiderRefreshJob) (int64, error) {
	jobId := int64(job.ID)
	payload := event.SpiderRefreshPayload{
		UserId:      job.UserID,
		NeedAll:     job.NeedAll,
		JobId:       jobId,
		Platform:    job.TargetPlatform,
		AllowShrink: job.AllowShrink,
	}
	if err := t.enqueue(payload); err != nil {
		log.Errorf("SpiderTask: enqueue spider task failed: %v", err)
		t.store.MarkJobFailed(jobId, err.Error())
		return jobId, err
	}
	return jobId, nil
}

// DispatchPendingFullSync 在任务终态写回（finishJob 释放 uq_spider_jobs_active 活跃键）之后调用：
// 若该用户仍有 platforms.pending_full_sync = TRUE 的绑定（换绑新账号后的待补全量），
// 自动补投一次 needAll=true、allowShrink=true、source=bind_followup 的全量刷新任务（docs/06 §4B）。
//
// 返回补投的任务 id；无待补平台、或已有活跃任务（等它收尾时再检查）时返回 (0, nil)。
func (t *SpiderTask) DispatchPendingFullSync(userId int64) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	pending, err := t.store.HasPendingFullSync(userId)
	if err != nil {
		log.Errorf("SpiderTask: check pending_full_sync of user %d failed: %v", userId, err)
		return 0, err
	}
	if !pending {
		return 0, nil
	}
	jobId, err := t.Do(userId, true, SourceBindFollowup, 0, "", true)
	if errors.Is(err, ErrActiveRefreshJob) {
		// 已有活跃任务：它结束后的收尾还会再检查一次 pending_full_sync，这里不算失败。
		log.Infof("SpiderTask: user=%d 已有活跃任务，bind_followup 补跑留给后续任务收尾", userId)
		return jobId, nil
	}
	if err != nil {
		log.Errorf("SpiderTask: user=%d 补投 bind_followup 全量任务失败: %v", userId, err)
		return jobId, err
	}
	log.Infof("SpiderTask: user=%d 存在待补全量绑定，已补投 bind_followup 任务 %d", userId, jobId)
	return jobId, nil
}

// buildRefreshJob 构造 queued 状态的刷新任务（target_platform 为空表示刷新全部绑定平台）。
func buildRefreshJob(userId int64, needAll bool, source string, requesterId int64, platform string, allowShrink bool) model.SpiderRefreshJob {
	platform = strings.TrimSpace(platform)
	totalPlatforms := int32(0)
	if platform != "" {
		totalPlatforms = 1
	}
	return model.SpiderRefreshJob{
		UserID:          userId,
		RequesterID:     requesterId,
		Source:          source,
		Status:          jobStatusQueued,
		NeedAll:         needAll,
		AllowShrink:     allowShrink,
		TargetPlatform:  platform,
		CurrentPlatform: platform,
		TotalPlatforms:  totalPlatforms,
	}
}

// enqueue 把抓取任务投递到 asynq spider 队列。
// 同 job 重复投递会被 asynq TaskID 去重（ErrDuplicateTask/ErrTaskIDConflict），视为已入队成功（At-Least-Once 幂等）。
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

// isDuplicateEnqueueErr 判断 asynq 是否因为 TaskID 冲突拒绝重复投递。
func isDuplicateEnqueueErr(err error) bool {
	return errors.Is(err, asynq.ErrDuplicateTask) || errors.Is(err, asynq.ErrTaskIDConflict)
}

// isActiveJobUniqueViolation 识别 uq_spider_jobs_active 部分唯一索引冲突（PG SQLSTATE 23505）。
// 优先用 pgx/libpq 提供的 SQLState() 接口（零驱动依赖），再兜底匹配错误文本。
func isActiveJobUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var sqlState interface{ SQLState() string }
	if errors.As(err, &sqlState) && sqlState.SQLState() == "23505" {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "23505") ||
		strings.Contains(text, "uq_spider_jobs_active") ||
		strings.Contains(text, "duplicate key value violates unique constraint")
}

// gormSpiderJobStore 是 spiderJobStore 的 PostgreSQL/GORM 实现。
type gormSpiderJobStore struct {
	db *gorm.DB
}

// CreateJob 直接 INSERT，冲突由 uq_spider_jobs_active 裁决（不做先查后插）。
func (s *gormSpiderJobStore) CreateJob(job *model.SpiderRefreshJob) error {
	return s.db.Create(job).Error
}

// ExpireStaleActiveJobs 只推进"中间态且长时间未更新"的任务，绝不覆盖终态任务。
func (s *gormSpiderJobStore) ExpireStaleActiveJobs(userId int64, platform string) error {
	return expireStaleActiveJobsScope(s.db, userId, platform).
		Updates(map[string]interface{}{
			"status": jobStatusFailed,
			"error":  "抓取任务长时间未更新，已自动标记为失败，可重新发起刷新",
		}).Error
}

// ActiveJobID 在冲突路径上补查活跃任务 id（仅用于响应提示，不参与建单决策）。
func (s *gormSpiderJobStore) ActiveJobID(userId int64, platform string) (int64, error) {
	var job model.SpiderRefreshJob
	err := activeRefreshJobScope(s.db, userId, platform).Order("updated_at DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return int64(job.ID), nil
}

// MarkJobFailed 只在中间态（queued/running）上落 failed，避免覆盖已经到达终态的 job。
func (s *gormSpiderJobStore) MarkJobFailed(jobId int64, errText string) {
	if jobId <= 0 {
		return
	}
	if err := markJobFailedScope(s.db, jobId).
		Updates(map[string]interface{}{
			"status": jobStatusFailed,
			"error":  errText,
		}).Error; err != nil {
		log.Errorf("SpiderTask: mark job %d failed: %v", jobId, err)
	}
}

// HasPendingFullSync 查 platforms.pending_full_sync（换绑后需要重建全量数据的标记），
// 且只有仍具备服务端自动抓取能力的平台才算数。
//
// 无服务端凭据的平台（洛谷/QOJ，阶段 2 由浏览器插件同步）即使历史脏标为 TRUE 也不得触发
// bind_followup 补跑，否则每小时会给全站用户额外补投一次全平台全量重爬（B1）。
func (s *gormSpiderJobStore) HasPendingFullSync(userId int64) (bool, error) {
	platforms, err := pendingFullSyncPlatforms(s.db, userId)
	if err != nil {
		return false, err
	}
	return hasRunnablePendingFullSync(platforms), nil
}

// pendingFullSyncPlatforms 返回该用户 pending_full_sync = TRUE 的平台名列表。
func pendingFullSyncPlatforms(db *gorm.DB, userId int64) ([]string, error) {
	var platforms []string
	err := pendingFullSyncScope(db, userId).Pluck("platform", &platforms).Error
	return platforms, err
}

// hasRunnablePendingFullSync 过滤掉只能走浏览器插件同步的平台：只要还有一个平台
// 具备服务端抓取能力就返回 true，绝不能因为洛谷的脏标把 CodeForces 的正常补跑吞掉。
func hasRunnablePendingFullSync(platforms []string) bool {
	for _, platform := range platforms {
		if spiderpkg.IsServerSyncEnabled(platform) {
			return true
		}
	}
	return false
}

// pendingFullSyncScope 是"存在待补全量绑定"的查询 scope。
func pendingFullSyncScope(db *gorm.DB, userId int64) *gorm.DB {
	return db.Model(&model.Platform{}).
		Where("user_id = ? AND pending_full_sync = ?", userId, true)
}

// markJobFailedScope 带状态机条件的 UPDATE scope（抽出便于单测断言 SQL 条件不被弱化）。
func markJobFailedScope(db *gorm.DB, jobId int64) *gorm.DB {
	return db.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatusesSQL, jobId)
}

// activeRefreshJobScope 是"与本次刷新范围冲突的活跃任务"查询 scope。
func activeRefreshJobScope(db *gorm.DB, userId int64, platform string) *gorm.DB {
	condition, args := ActiveRefreshConflictCondition(platform)
	return db.Model(&model.SpiderRefreshJob{}).
		Where("user_id = ? AND "+activeJobStatusesSQL, userId).
		Where(condition, args...)
}

// expireStaleActiveJobsScope 是"长时间未更新的活跃任务"查询 scope。
func expireStaleActiveJobsScope(db *gorm.DB, userId int64, platform string) *gorm.DB {
	return activeRefreshJobScope(db, userId, platform).
		Where("updated_at < NOW() - (? * INTERVAL '1 second')", activeRefreshJobTTL)
}
