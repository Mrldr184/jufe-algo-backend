package task

import (
	"errors"
	"fmt"
	"jufe-algo/app/common/event"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"strings"
	"time"

	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

var ErrActiveRefreshJob = errors.New("active spider refresh job already exists")

// ErrNilAsynqClient 表示生产者未注入 asynq 客户端（装配错误，必须显式失败而不是静默丢任务）。
var ErrNilAsynqClient = errors.New("spider task: asynq client 为 nil")

// ErrInvalidUserID 表示调用方传入了非法的目标用户（不落库、不投递）。
var ErrInvalidUserID = errors.New("spider task: user_id 必须为正数")

// ErrInvalidJobKind 表示调用方传入了未知任务类型（不落库、不投递）。
var ErrInvalidJobKind = errors.New("spider task: 非法任务类型")

const (
	// activeRefreshJobTTL 活跃任务卡死阈值：queued/running 超过该时长未推进即置 expired，
	// 释放 uq_spider_jobs_active 活跃唯一索引键（否则同范围任务永远建不出来）。
	activeRefreshJobTTL = 2 * time.Hour

	// bindFollowupMinInterval 合并 bind 补跑的最小间隔：防止「成功后立刻再补投」形成自激循环，
	// 更早的待补全量留给下一轮 cron 兜底。
	bindFollowupMinInterval = 60 * time.Second

	// activeJobStatusesSQL 是任务"中间态"的唯一定义。
	// 所有中间态写回都必须带该条件：asynq 是 At-Least-Once，迟到/重复的写入不能把
	// 已经到达终态（success/failed/expired）的任务覆盖回中间态。
	activeJobStatusesSQL = "status IN ('queued','running')"

	// SourceBindFollowup 是「换绑后仍有平台待补全量（spider_sync_statuses.pending_full_sync=TRUE）」
	// 时自动补投的合并全量任务来源标记。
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
	// CreateJob 直接 INSERT spider_refresh_jobs（queued）；范围冲突返回 ErrActiveRefreshJob。
	CreateJob(job *model.SpiderRefreshJob) error
	// ExpireStaleActiveJobs 把长时间未推进的活跃任务置 expired，释放活跃唯一索引键。
	ExpireStaleActiveJobs(userId int64, platform string) error
	// ExpireAllStaleActiveJobs 全局清理卡死任务（cron 定期调用）。
	ExpireAllStaleActiveJobs() error
	// ActiveJobID 返回与本次刷新范围冲突的活跃任务 id（找不到返回 0，仅用于错误响应）。
	ActiveJobID(userId int64, platform string) (int64, error)
	// ActiveBindJobID 返回该用户活跃的合并 bind 任务 id（0=无）。
	ActiveBindJobID(userId int64) (int64, error)
	// HasPendingFullSync 判断该用户是否还有待补全量（pending_full_sync=TRUE）的服务端平台绑定。
	HasPendingFullSync(userId int64) (bool, error)
	// LastBindJobCreatedAt 返回该用户最近一次合并 bind 任务的创建时间（零值=从未创建）。
	LastBindJobCreatedAt(userId int64) (time.Time, error)
	// MarkJobFailed 在活跃态条件下把任务落 failed（投递失败兜底）。
	MarkJobFailed(jobId int64, errorCode string, errText string)
	// MarkPlatformQueued 单平台任务建单时把该平台同步状态写为 queued（仅 server 模式）。
	MarkPlatformQueued(userId int64, platform string)
	// MarkPlatformIdleIfQueued 入队失败时把刚写的 queued 回滚为 idle（仅当仍是 queued）。
	MarkPlatformIdleIfQueued(userId int64, platform string)
}

// SpiderTask 是抓取任务的生产者：先落库 spider_refresh_jobs（queued），
// 再投递 asynq spider 队列；投递失败立即把 job 标记 failed，避免出现"永远排队"的僵尸任务。
type SpiderTask struct {
	client asynqEnqueuer
	store  spiderJobStore
	now    func() time.Time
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
		now:    time.Now,
	}
}

// Do 投递一次刷新任务（cron/manual/rebuild/retry 等显式任务）。
// 并发建单：不"先查活跃任务再插入"（TOCTOU），而是在建单事务内持用户级 advisory lock
// 后检查范围重叠，再用部分唯一索引 uq_spider_jobs_active 兜底；冲突时先过期卡死任务重试一次。
func (t *SpiderTask) Do(userId int64, kind, platform, source string, requesterId int64) (int64, error) {
	job, err := buildRefreshJob(userId, kind, platform, source, requesterId)
	if err != nil {
		return 0, err
	}
	jobId, err := t.createWithStaleExpiry(job)
	if err != nil {
		return jobId, err
	}
	return t.enqueueJob(job, jobId)
}

// EnsureBindJob 是「绑定/换绑后」的合并补跑建单入口（每个用户最多 1 个活跃 bind 任务）：
//   - 已有活跃 bind 任务：直接返回 (0, nil)，pending_full_sync 由该任务收尾补投或 cron 兜底；
//   - 其它范围有活跃任务：也返回 (0, nil)（该任务收尾时会检查 pending 并补投）。
//
// 绑定只落库，不按平台扇出任务：绑 6 个平台最多只有 1 个 kind=bind/platform=” 的合并任务。
func (t *SpiderTask) EnsureBindJob(userId int64, source string, requesterId int64) (int64, error) {
	if userId <= 0 {
		return 0, nil
	}
	activeBindId, err := t.store.ActiveBindJobID(userId)
	if err != nil {
		log.Errorf("SpiderTask: lookup active bind job user=%d failed: %v", userId, err)
		return 0, err
	}
	if activeBindId > 0 {
		return 0, nil
	}
	job, err := buildRefreshJob(userId, model.SpiderJobKindBind, "", source, requesterId)
	if err != nil {
		return 0, err
	}
	jobId, err := t.createWithStaleExpiry(job)
	if errors.Is(err, ErrActiveRefreshJob) {
		// 其它范围（cron/manual/rebuild）正在跑：它成功收尾时会补投 bind，cron 也会兜底。
		log.Infof("SpiderTask: user=%d 已有其它活跃任务 %d，bind 合并任务跳过（留给收尾补投/cron）", userId, jobId)
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return t.enqueueJob(job, jobId)
}

// DispatchBindFollowup 在任务终态写回之后调用：若该用户仍有待补全量的服务端平台，
// 且当前没有活跃任务、距上次合并 bind 建单超过 60s，则补投 1 个 kind=bind/platform=” 的合并任务。
//
// 防自激：60s 最小间隔 + 活跃任务检查；更早的待补全量留给下一轮 cron 兜底。
// 返回补投任务 id；无需补投时返回 (0, nil)。
func (t *SpiderTask) DispatchBindFollowup(userId int64) (int64, error) {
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
	activeBindId, err := t.store.ActiveBindJobID(userId)
	if err != nil {
		return 0, err
	}
	if activeBindId > 0 {
		return 0, nil
	}
	if activeJobId, err := t.store.ActiveJobID(userId, ""); err != nil {
		return 0, err
	} else if activeJobId > 0 {
		return 0, nil
	}
	last, err := t.store.LastBindJobCreatedAt(userId)
	if err != nil {
		return 0, err
	}
	if !last.IsZero() && t.now().Sub(last) < bindFollowupMinInterval {
		log.Infof("SpiderTask: user=%d 距上次 bind 补跑不足 %s，留给下一轮 cron 兜底", userId, bindFollowupMinInterval)
		return 0, nil
	}
	job, err := buildRefreshJob(userId, model.SpiderJobKindBind, "", SourceBindFollowup, 0)
	if err != nil {
		return 0, err
	}
	jobId, err := t.createWithStaleExpiry(job)
	if errors.Is(err, ErrActiveRefreshJob) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return t.enqueueJob(job, jobId)
}

// ExpireStaleActiveJobsAll 全局清理长时间未推进的 queued/running 任务（cron 定期调用）。
func (t *SpiderTask) ExpireStaleActiveJobsAll() {
	if t == nil || t.store == nil {
		return
	}
	if err := t.store.ExpireAllStaleActiveJobs(); err != nil {
		log.Errorf("SpiderTask: expire stale active jobs failed: %v", err)
	}
}

// createWithStaleExpiry 建单；范围冲突时先过期卡死任务再重试一次，仍冲突返回空任务 id + ErrActiveRefreshJob。
func (t *SpiderTask) createWithStaleExpiry(job model.SpiderRefreshJob) (int64, error) {
	err := t.store.CreateJob(&job)
	if err == nil {
		return job.ID, nil
	}
	if !isActiveJobConflict(err) {
		return 0, err
	}
	if expireErr := t.store.ExpireStaleActiveJobs(job.UserID, job.Platform); expireErr != nil {
		return 0, expireErr
	}
	err = t.store.CreateJob(&job)
	if err == nil {
		return job.ID, nil
	}
	if !isActiveJobConflict(err) {
		return 0, err
	}
	activeJobId, lookupErr := t.store.ActiveJobID(job.UserID, job.Platform)
	if lookupErr != nil {
		log.Errorf("SpiderTask: lookup active job failed: %v", lookupErr)
	}
	log.Infof("SpiderTask: user=%d platform=%q kind=%s 已有活跃抓取任务 %d，拒绝重复建单", job.UserID, job.Platform, job.Kind, activeJobId)
	return activeJobId, ErrActiveRefreshJob
}

// enqueueJob 投递刚落库的 job；入队失败立即把任务落 failed（避免"永远排队"的僵尸任务）。
// 单平台任务建单时已把该平台写 queued，入队失败要回滚为 idle，避免状态永远停在 queued。
func (t *SpiderTask) enqueueJob(job model.SpiderRefreshJob, jobId int64) (int64, error) {
	if job.Platform != "" {
		t.store.MarkPlatformQueued(job.UserID, job.Platform)
	}
	payload := event.SpiderRefreshPayload{
		UserId:   job.UserID,
		JobId:    jobId,
		Platform: job.Platform,
		// C2 起 payload 的兼容字段仅保留用于旧消息解析，执行行为以 job 行
		// (kind/platform) 与 spider_sync_statuses 为准，后续版本清理（app/common/event 本轮不改）。
		NeedAll:     job.Kind != model.SpiderJobKindCron,
		AllowShrink: job.Kind == model.SpiderJobKindBind,
	}
	if err := t.enqueue(payload); err != nil {
		log.Errorf("SpiderTask: enqueue spider task failed: %v", err)
		t.store.MarkJobFailed(jobId, "enqueue_failed", err.Error())
		if job.Platform != "" {
			t.store.MarkPlatformIdleIfQueued(job.UserID, job.Platform)
		}
		return jobId, err
	}
	return jobId, nil
}

// buildRefreshJob 构造 queued 状态的刷新任务（platform=” 表示全平台）。
func buildRefreshJob(userId int64, kind, platform, source string, requesterId int64) (model.SpiderRefreshJob, error) {
	if userId <= 0 {
		return model.SpiderRefreshJob{}, ErrInvalidUserID
	}
	kind = strings.TrimSpace(kind)
	switch kind {
	case model.SpiderJobKindCron, model.SpiderJobKindManual, model.SpiderJobKindBind,
		model.SpiderJobKindPlugin, model.SpiderJobKindRebuild:
	default:
		return model.SpiderRefreshJob{}, fmt.Errorf("%w: %q", ErrInvalidJobKind, kind)
	}
	platform = strings.TrimSpace(platform)
	if kind == model.SpiderJobKindBind && platform != "" {
		return model.SpiderRefreshJob{}, fmt.Errorf("%w: bind 任务必须合并为全平台任务", ErrInvalidJobKind)
	}
	return model.SpiderRefreshJob{
		UserID:      userId,
		Platform:    platform,
		Kind:        kind,
		Source:      strings.TrimSpace(source),
		RequestedBy: requesterId,
		Status:      model.SpiderJobStatusQueued,
	}, nil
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

// isActiveJobConflict 识别"与活跃任务范围冲突"：应用层哨兵错误或 uq_spider_jobs_active（PG 23505）。
func isActiveJobConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrActiveRefreshJob) {
		return true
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

// CreateJob 在建单事务内持用户级 advisory lock 后检查范围冲突并 INSERT。
// advisory lock 只锁当前用户，串行化同用户并发建单；部分唯一索引兜底。
func (s *gormSpiderJobStore) CreateJob(job *model.SpiderRefreshJob) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("spider task: 数据库未初始化")
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		lockKey := fmt.Sprintf("spider_refresh_job:%d", job.UserID)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", lockKey).Error; err != nil {
			return err
		}
		var active int64
		condition, args := ActiveRefreshConflictCondition(job.Platform)
		if err := tx.Model(&model.SpiderRefreshJob{}).
			Where("user_id = ? AND "+activeJobStatusesSQL, job.UserID).
			Where(condition, args...).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return ErrActiveRefreshJob
		}
		return tx.Create(job).Error
	})
}

// ExpireStaleActiveJobs 只推进"与本次范围重叠、中间态且长时间未推进"的任务，绝不覆盖终态任务。
func (s *gormSpiderJobStore) ExpireStaleActiveJobs(userId int64, platform string) error {
	condition, args := ActiveRefreshConflictCondition(platform)
	return s.db.Model(&model.SpiderRefreshJob{}).
		Where("user_id = ? AND "+activeJobStatusesSQL, userId).
		Where(condition, args...).
		Where("COALESCE(started_at, created_at) < NOW() - (? * INTERVAL '1 second')", int64(activeRefreshJobTTL/time.Second)).
		Updates(map[string]interface{}{
			"status":        model.SpiderJobStatusExpired,
			"error_code":    "expired",
			"error_message": "抓取任务长时间未推进，已自动标记为过期（可重新发起刷新）",
			"finished_at":   gorm.Expr("NOW()"),
		}).Error
}

// ExpireAllStaleActiveJobs 全局清理卡死任务（cron 定期调用）。
func (s *gormSpiderJobStore) ExpireAllStaleActiveJobs() error {
	return s.db.Model(&model.SpiderRefreshJob{}).
		Where(activeJobStatusesSQL).
		Where("COALESCE(started_at, created_at) < NOW() - (? * INTERVAL '1 second')", int64(activeRefreshJobTTL/time.Second)).
		Updates(map[string]interface{}{
			"status":        model.SpiderJobStatusExpired,
			"error_code":    "expired",
			"error_message": "抓取任务长时间未推进，已自动标记为过期（可重新发起刷新）",
			"finished_at":   gorm.Expr("NOW()"),
		}).Error
}

// ActiveJobID 在冲突路径上补查活跃任务 id（仅用于响应提示，不参与建单决策）。
func (s *gormSpiderJobStore) ActiveJobID(userId int64, platform string) (int64, error) {
	condition, args := ActiveRefreshConflictCondition(platform)
	var job model.SpiderRefreshJob
	err := s.db.Model(&model.SpiderRefreshJob{}).
		Where("user_id = ? AND "+activeJobStatusesSQL, userId).
		Where(condition, args...).
		Order("created_at DESC").
		First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return job.ID, nil
}

// ActiveBindJobID 返回该用户活跃的合并 bind 任务 id。
func (s *gormSpiderJobStore) ActiveBindJobID(userId int64) (int64, error) {
	var job model.SpiderRefreshJob
	err := s.db.Model(&model.SpiderRefreshJob{}).
		Where("user_id = ? AND platform = '' AND kind = ? AND "+activeJobStatusesSQL, userId, model.SpiderJobKindBind).
		Order("created_at DESC").
		First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return job.ID, nil
}

// LastBindJobCreatedAt 返回该用户最近一次合并 bind 任务的创建时间。
func (s *gormSpiderJobStore) LastBindJobCreatedAt(userId int64) (time.Time, error) {
	var row struct {
		CreatedAt *time.Time
	}
	err := s.db.Model(&model.SpiderRefreshJob{}).
		Select("MAX(created_at) AS created_at").
		Where("user_id = ? AND platform = '' AND kind = ?", userId, model.SpiderJobKindBind).
		Scan(&row).Error
	if err != nil {
		return time.Time{}, err
	}
	if row.CreatedAt == nil {
		return time.Time{}, nil
	}
	return *row.CreatedAt, nil
}

// MarkJobFailed 只在中间态（queued/running）上落 failed，避免覆盖已经到达终态的 job。
func (s *gormSpiderJobStore) MarkJobFailed(jobId int64, errorCode string, errText string) {
	if jobId <= 0 {
		return
	}
	if err := s.db.Model(&model.SpiderRefreshJob{}).
		Where("id = ? AND "+activeJobStatusesSQL, jobId).
		Updates(map[string]interface{}{
			"status":        model.SpiderJobStatusFailed,
			"error_code":    errorCode,
			"error_message": errText,
			"finished_at":   gorm.Expr("NOW()"),
		}).Error; err != nil {
		log.Errorf("SpiderTask: mark job %d failed: %v", jobId, err)
	}
}

// MarkPlatformQueued 单平台任务建单时把该平台同步状态写 queued（仅 server 模式且不在运行中）。
func (s *gormSpiderJobStore) MarkPlatformQueued(userId int64, platform string) {
	if userId <= 0 || platform == "" {
		return
	}
	if err := s.db.Exec(
		"UPDATE spider_sync_statuses SET status = ?, updated_at = NOW() "+
			"WHERE user_id = ? AND platform = ? AND mode = ? AND status <> ?",
		model.SpiderSyncStatusQueued, userId, platform, model.SpiderSyncModeServer, model.SpiderSyncStatusRunning,
	).Error; err != nil {
		log.Errorf("SpiderTask: mark platform %s queued failed: %v", platform, err)
	}
}

// MarkPlatformIdleIfQueued 入队失败时把 queued 回滚为 idle（仅当状态仍是 queued，不覆盖 running/success/failed）。
func (s *gormSpiderJobStore) MarkPlatformIdleIfQueued(userId int64, platform string) {
	if userId <= 0 || platform == "" {
		return
	}
	if err := s.db.Exec(
		"UPDATE spider_sync_statuses SET status = ?, updated_at = NOW() "+
			"WHERE user_id = ? AND platform = ? AND status = ?",
		model.SpiderSyncStatusIdle, userId, platform, model.SpiderSyncStatusQueued,
	).Error; err != nil {
		log.Errorf("SpiderTask: rollback platform %s queued failed: %v", platform, err)
	}
}

// HasPendingFullSync 查 spider_sync_statuses.pending_full_sync（换绑/新绑后需要重建全量数据的标记），
// 且只有仍具备服务端自动抓取能力的平台才算数。
//
// 无服务端凭据的平台（洛谷/QOJ，由浏览器插件同步）即使历史脏标为 TRUE 也不得触发
// bind 合并补跑，否则每小时会给全站用户额外补投一次全平台全量重爬。
func (s *gormSpiderJobStore) HasPendingFullSync(userId int64) (bool, error) {
	var platforms []string
	err := s.db.Model(&model.SpiderSyncStatus{}).
		Where("user_id = ? AND pending_full_sync = ? AND mode = ?", userId, true, model.SpiderSyncModeServer).
		Pluck("platform", &platforms).Error
	if err != nil {
		return false, err
	}
	return hasRunnablePendingFullSync(platforms), nil
}

// hasRunnablePendingFullSync 过滤掉只能走浏览器插件同步的平台：只要还有一个平台
// 具备服务端抓取能力就返回 true，绝不能因为洛谷/QOJ 的脏标把 CodeForces 的正常补跑吞掉。
func hasRunnablePendingFullSync(platforms []string) bool {
	for _, platform := range platforms {
		if spiderpkg.IsServerSyncEnabled(platform) {
			return true
		}
	}
	return false
}
