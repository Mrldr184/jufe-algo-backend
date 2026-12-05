package service

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"jufe-algo/api/core/v1/spider"
	"jufe-algo/app/common/event"
	"jufe-algo/app/common/utils/auth"
	bizservice "jufe-algo/app/core_data/internal/biz/service"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/model"
	spiderpkg "jufe-algo/app/core_data/internal/spider"
	"jufe-algo/app/core_data/task"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
)

var (
	SetForbidden             = errors.Forbidden("权限错误", "权限不允许，设置失败")
	InternalError            = errors.InternalServer("内部错误", "内部错误，操作失败")
	UpdateForbidden          = errors.Forbidden("权限错误", "权限不允许，不允许手动申请全量更新他人数据")
	RateLimitError           = errors.New(429, "TOO_MANY_REQUESTS", "请求过于频繁，请稍后再试")
	CodeforcesRateLimitError = errors.New(429, "TOO_MANY_REQUESTS", "Codeforces 官方 API 限流较严格，请不要频繁刷新，建议 30 分钟后再试")
	// DuplicateBindingError 对应 PG 23505（uq_platforms_platform_username）：该 OJ 账号已被他人绑定。
	DuplicateBindingError = errors.BadRequest("OJ 账号已被绑定", "该 OJ 账号已被其他同学绑定，如有误绑请联系教练或管理员处理")
)

const (
	staleAfter                    = 24 * time.Hour
	codeforcesPlatformName        = "CodeForces"
	codeforcesManualRefreshWindow = 30 * time.Minute
	defaultManualRefreshWindow    = 60 * time.Second
	// bindCooldown 绑定/换绑冷却：按「用户+平台」分桶，同平台 30s 冷却、不同平台互不影响（10 §1）。
	bindCooldown = 30 * time.Second
)

type SpiderService struct {
	spider.UnimplementedSpiderServer
	db         *gorm.DB
	rdb        *redis.Client
	spider     *task.SpiderTask
	inspector  *asynq.Inspector
	limiterMap sync.Map // map[string]*rate.Limiter
	// clientSyncPurger 由 core_data 模块装配时注入（client sync 服务），用于换绑/解绑后
	// best-effort 终止 Redis 活跃同步会话；为 nil 时跳过（不影响 DB 主流程）。
	clientSyncPurger clientSyncSessionPurger
}

// clientSyncSessionPurger 终止某用户某平台的 Redis 活跃同步会话（阶段 2 插件同步）。
type clientSyncSessionPurger interface {
	PurgeClientSyncSessions(ctx context.Context, userID int64, platform string)
}

// BindClientSyncPurger 注入插件同步会话清理器（模块装配期调用一次）。
func (s *SpiderService) BindClientSyncPurger(purger clientSyncSessionPurger) {
	if s != nil {
		s.clientSyncPurger = purger
	}
}

// purgeClientSyncSessions 在换绑/解绑事务提交后清理该平台的 Redis 活跃会话与冷却键。
func (s *SpiderService) purgeClientSyncSessions(ctx context.Context, userID int64, platform string) {
	if s == nil || s.clientSyncPurger == nil {
		return
	}
	s.clientSyncPurger.PurgeClientSyncSessions(ctx, userID, platform)
}

type RetryJobReply struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	JobId   int64  `json:"jobId"`
}

type RebuildAllReply struct {
	Code       int64   `json:"code"`
	Message    string  `json:"message"`
	TotalUsers int64   `json:"totalUsers"`
	QueuedJobs int64   `json:"queuedJobs"`
	Skipped    int64   `json:"skipped"`
	JobIds     []int64 `json:"jobIds"`
}

// HealthReply 是 /v1/core/spider/health 的响应体。
//
// 2A 起队列指标的真实来源是 asynq（Redis）：queued/running/failedToday/generatedAt
// 四个字段沿用 1B 前端契约（api.ts SpiderHealthResponse / Dashboard System.vue），
// 新增字段是 asynq 队列原始快照（pending/active/scheduled/retry/archived/activeWorkers）。
type HealthReply struct {
	Code        int64  `json:"code"`
	Message     string `json:"message"`
	Status      string `json:"status"`
	Queued      int64  `json:"queued"`
	Running     int64  `json:"running"`
	FailedToday int64  `json:"failedToday"`
	GeneratedAt int64  `json:"generatedAt"`

	Queue         string `json:"queue"`
	Pending       int64  `json:"pending"`
	Active        int64  `json:"active"`
	Scheduled     int64  `json:"scheduled"`
	Retry         int64  `json:"retry"`
	Archived      int64  `json:"archived"`
	ActiveWorkers int64  `json:"activeWorkers"`
}

func (s *SpiderService) getLimiterByKey(key string, interval time.Duration) *rate.Limiter {
	if l, ok := s.limiterMap.Load(key); ok {
		return l.(*rate.Limiter)
	}
	// 1 request per interval, burst 1
	l := rate.NewLimiter(rate.Every(interval), 1)
	actual, _ := s.limiterMap.LoadOrStore(key, l)
	return actual.(*rate.Limiter)
}

// bindLimiterKey 绑定/换绑限流 key：按「用户+平台」分桶（10 §1）。
func bindLimiterKey(userId int64, platform string) string {
	return fmt.Sprintf("bind:%d:%s", userId, platform)
}

func isCodeforcesPlatform(platform string) bool {
	return strings.EqualFold(strings.TrimSpace(platform), codeforcesPlatformName)
}

func samePlatformUsername(platform string, current string, next string) bool {
	current = strings.TrimSpace(current)
	next = strings.TrimSpace(next)
	if isCodeforcesPlatform(platform) {
		return strings.EqualFold(current, next)
	}
	return current == next
}

func manualRefreshWindow(platform string) time.Duration {
	if isCodeforcesPlatform(platform) {
		return codeforcesManualRefreshWindow
	}
	return defaultManualRefreshWindow
}

func (s *SpiderService) platformRefreshStartedWithin(userId int64, platform string, window time.Duration) bool {
	if window <= 0 {
		return false
	}
	var status model.SpiderSyncStatus
	if err := s.db.Where("user_id = ? AND platform = ?", userId, platform).First(&status).Error; err != nil {
		return false
	}
	if status.LastStartedAt == nil {
		return false
	}
	return time.Since(*status.LastStartedAt) < window
}

func (s *SpiderService) Update(ctx context.Context, req *spider.UpdateReq) (*spider.UpdateRes, error) {
	// 鉴权：本人或教练/管理员可触发刷新（CanOperateUser 能力方法）。
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(req.UserId) {
		return nil, UpdateForbidden
	}
	platform := strings.TrimSpace(req.GetPlatform())
	if platform == "" {
		if header, ok := transport.FromServerContext(ctx); ok {
			platform = strings.TrimSpace(header.RequestHeader().Get("X-Spider-Platform"))
		}
	}
	// 无服务端凭据平台（洛谷/QOJ）只能由阶段 2 浏览器插件在本人登录态下同步：
	// 单平台手动刷新直接友好返回，不入队必然失败的服务端抓取任务（B9）。
	if isClientSyncOnlyPlatform(platform) {
		return &spider.UpdateRes{
			Code:    0,
			Message: fmt.Sprintf("%s 服务端抓取已下线，请安装浏览器同步插件同步数据", platform),
			JobId:   0,
		}, nil
	}
	limiterKey := fmt.Sprintf("update:%d:all", req.UserId)
	if platform != "" {
		limiterKey = fmt.Sprintf("update:%d:%s", req.UserId, platform)
	}
	if isCodeforcesPlatform(platform) && s.platformRefreshStartedWithin(req.UserId, platform, codeforcesManualRefreshWindow) {
		return &spider.UpdateRes{
			Code:    0,
			Message: "Codeforces 官方 API 限流较严格，最近已刷新过，请 30 分钟后再试",
			JobId:   0,
		}, nil
	}
	limiter := s.getLimiterByKey(limiterKey, manualRefreshWindow(platform))
	if !limiter.Allow() {
		if isCodeforcesPlatform(platform) {
			return nil, CodeforcesRateLimitError
		}
		return nil, RateLimitError
	}
	requesterId := sess.UserID
	// 手动刷新保持旧语义：单平台 kind=manual/platform=X，全部同步 kind=manual/platform=''（全量）。
	jobId, err := s.spider.Do(req.UserId, model.SpiderJobKindManual, platform, "manual", requesterId)
	if err != nil {
		if stderrors.Is(err, task.ErrActiveRefreshJob) {
			return &spider.UpdateRes{
				Code:    0,
				Message: "已有抓取任务正在进行，请稍等",
				JobId:   jobId,
			}, nil
		}
		return nil, InternalError
	}
	message := "更新成功，请稍等片刻，您的全量OJ数据正在更新"
	if platform != "" {
		message = fmt.Sprintf("更新成功，请稍等片刻，%s 数据正在更新", platform)
	}
	recordCoreOperation(ctx, s.db, "spider.update", "user", req.UserId, map[string]any{
		"platform": platform,
		"jobId":    jobId,
		"source":   "manual",
	})
	return &spider.UpdateRes{
		Code:    0,
		Message: message,
		JobId:   jobId,
	}, nil
}

func (s *SpiderService) GetSpider(ctx context.Context, req *spider.GetSpiderReq) (*spider.GetSpiderRep, error) {
	var plats []model.Platform
	err := s.db.Where("user_id = ?", req.UserId).Find(&plats).Error
	if err != nil {
		return nil, InternalError
	}
	res := make([]*spider.GetSpiderRep_Data, 0)
	for _, v := range plats {
		res = append(res, &spider.GetSpiderRep_Data{
			Platform: v.Platform,
			Username: v.Username,
		})
	}
	return &spider.GetSpiderRep{
		Data: res,
	}, nil
}

func toUnix(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

// requireSession 从请求上下文取当前登录会话；全局 SessionAuthMiddleware 已强制登录，
// 这里兜底处理直接调用 service 的场景（单测等）。
func requireSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, errors.Unauthorized("未登录", "请先登录")
	}
	return sess, nil
}

// internalError 记录内部原始错误，对外仅返回通用中文提示（SEC-17）。
func internalError(reason, operation string, cause error) error {
	log.Errorf("%s failed: %v", operation, cause)
	return errors.InternalServer(reason, "服务器内部错误，请稍后重试")
}

// externalSyncStatusText 把内部同步状态映射为对外文本：idle → never，其余同名（兼容前端 ChangeProfile）。
func externalSyncStatusText(internal string) string {
	if internal == "" || internal == model.SpiderSyncStatusIdle {
		return "never"
	}
	return internal
}

// externalJobStatus 把内部任务状态映射为对外状态：
// expired 对外映射为 failed（error 里保留过期原因），避免前端轮询状态机出现未知值。
func externalJobStatus(internal string) string {
	if internal == model.SpiderJobStatusExpired {
		return model.SpiderJobStatusFailed
	}
	return internal
}

// jobToPb 把任务行映射为前端 JobInfo；proto 字段保持不变，新列按近似语义映射：
//   - requesterId ← requested_by；needAll ← kind!='cron'；currentPlatform ← platform；
//   - totalPlatforms ← 单平台任务=1，全平台=0；finishedPlatforms ← 单平台成功=1，其余=0；
//   - error ← error_message（无权限时为空）；updatedAt ← finishedAt/startedAt/createdAt。
func jobToPb(job model.SpiderRefreshJob, canViewError bool) *spider.JobInfo {
	errText := job.ErrorMessage
	if !canViewError {
		errText = ""
	}
	updatedAt := job.CreatedAt
	if job.StartedAt != nil {
		updatedAt = *job.StartedAt
	}
	if job.FinishedAt != nil {
		updatedAt = *job.FinishedAt
	}
	needAll := job.Kind != model.SpiderJobKindCron
	totalPlatforms := int32(0)
	finishedPlatforms := int32(0)
	if job.Platform != "" {
		totalPlatforms = 1
		if job.Status == model.SpiderJobStatusSuccess {
			finishedPlatforms = 1
		}
	}
	return &spider.JobInfo{
		JobId:             job.ID,
		UserId:            job.UserID,
		RequesterId:       job.RequestedBy,
		Source:            job.Source,
		Status:            externalJobStatus(job.Status),
		NeedAll:           needAll,
		CurrentPlatform:   job.Platform,
		TotalPlatforms:    totalPlatforms,
		FinishedPlatforms: finishedPlatforms,
		Error:             errText,
		CreatedAt:         job.CreatedAt.Unix(),
		StartedAt:         toUnix(job.StartedAt),
		FinishedAt:        toUnix(job.FinishedAt),
		UpdatedAt:         updatedAt.Unix(),
	}
}

func (s *SpiderService) Job(ctx context.Context, req *spider.JobReq) (*spider.JobRes, error) {
	if req.JobId <= 0 {
		return nil, errors.BadRequest("参数错误", "jobId不能为空")
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	var job model.SpiderRefreshJob
	if err := s.db.Where("id = ?", req.JobId).First(&job).Error; err != nil {
		return nil, errors.NotFound("任务不存在", "未找到抓取任务")
	}
	if !sess.CanOperateUser(job.UserID) {
		return nil, errors.Forbidden("权限错误", "无权查看该任务")
	}
	return &spider.JobRes{
		Code:    0,
		Message: "获取抓取任务成功",
		Data:    jobToPb(job, true),
	}, nil
}

// normalizeJobsStatusFilter 把对外状态过滤映射为内部 SQL 条件：
// 对外只有 queued/running/success/failed；failed 过滤同时命中内部 expired（对外映射为 failed）。
func normalizeJobsStatusFilter(status string) (string, []any) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "":
		return "", nil
	case "failed", "expired":
		return "status IN ('failed','expired')", nil
	case "queued", "running", "success":
		return "status = ?", []any{strings.ToLower(strings.TrimSpace(status))}
	default:
		return "status = ?", []any{strings.ToLower(strings.TrimSpace(status))}
	}
}

func (s *SpiderService) Jobs(ctx context.Context, req *spider.JobsReq) (*spider.JobsRes, error) {
	page := req.Page
	if page <= 0 {
		page = 1
	}
	pageSize := req.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}

	query := s.db.Model(&model.SpiderRefreshJob{})
	scope := req.Scope
	if scope == "" {
		scope = "mine"
	}
	if scope == "all" {
		if !sess.IsCoachOrAdmin() {
			return nil, errors.Forbidden("权限错误", "无权查看全站抓取任务")
		}
		if req.UserId > 0 {
			query = query.Where("user_id = ?", req.UserId)
		}
	} else {
		query = query.Where("user_id = ? OR requested_by = ?", sess.UserID, sess.UserID)
	}
	if condition, args := normalizeJobsStatusFilter(req.Status); condition != "" {
		query = query.Where(condition, args...)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, InternalError
	}
	var jobs []model.SpiderRefreshJob
	if err := query.Order("created_at DESC, id DESC").Offset(int((page - 1) * pageSize)).Limit(int(pageSize)).Find(&jobs).Error; err != nil {
		return nil, InternalError
	}
	list := make([]*spider.JobInfo, 0, len(jobs))
	for _, job := range jobs {
		list = append(list, jobToPb(job, sess.CanOperateUser(job.UserID)))
	}
	return &spider.JobsRes{
		Code:    0,
		Message: "获取抓取任务列表成功",
		Data:    list,
		Total:   total,
	}, nil
}

// Health 返回 Spider 队列健康状态。
//
// 2A 起以 asynq.Inspector 为唯一队列数据源：
//   - GetQueueInfo("spider") 提供 pending/active/scheduled/retry/archived 快照；
//   - Servers() 统计正在消费 spider 队列的活跃 worker 数（判断消费者是否存活）。
//
// failedToday 仍是 DB 口径（spider_refresh_jobs 近 24h failed 数，含已过期任务），供前端看业务失败趋势。
func (s *SpiderService) Health(ctx context.Context) (*HealthReply, error) {
	if _, err := requireSession(ctx); err != nil {
		return nil, err
	}

	var (
		queueInfo  *asynq.QueueInfo
		infoErr    error
		servers    []*asynq.ServerInfo
		serversErr error
	)
	if s.inspector == nil {
		infoErr = fmt.Errorf("asynq inspector 未初始化")
	} else {
		// asynq v0.26 的 Inspector.GetQueueInfo 在队列从未创建时返回的是
		// internal/errors.QueueNotFoundError（internal 包类型，无法 errors.Is(asynq.ErrQueueNotFound) 命中），
		// 直接调用会把「空队列」误判为故障。这里先用 Queues() 判断队列是否存在：
		// 不存在 = 空队列（全新部署 / 清理过 asynq 键），指标全 0 且状态 ok。
		queues, listErr := s.inspector.Queues()
		if listErr == nil && !slices.Contains(queues, event.QueueSpider) {
			queueInfo = &asynq.QueueInfo{Queue: event.QueueSpider}
		} else {
			queueInfo, infoErr = s.inspector.GetQueueInfo(event.QueueSpider)
		}
		servers, serversErr = s.inspector.Servers()
	}

	var failedToday int64
	since := time.Now().Add(-24 * time.Hour)
	if err := s.db.Model(&model.SpiderRefreshJob{}).
		Where("status IN ? AND COALESCE(finished_at, started_at, created_at) >= ?",
			[]string{model.SpiderJobStatusFailed, model.SpiderJobStatusExpired}, since).
		Count(&failedToday).Error; err != nil {
		return nil, InternalError
	}

	return buildSpiderHealthReply(queueInfo, infoErr, servers, serversErr, failedToday, time.Now()), nil
}

// buildSpiderHealthReply 是 Health 的纯映射函数（便于单测，不依赖 Redis/DB）。
func buildSpiderHealthReply(
	info *asynq.QueueInfo,
	infoErr error,
	servers []*asynq.ServerInfo,
	serversErr error,
	failedToday int64,
	now time.Time,
) *HealthReply {
	reply := &HealthReply{
		Code:        0,
		Message:     "Spider 队列可查询",
		Status:      "ok",
		FailedToday: failedToday,
		GeneratedAt: now.Unix(),
		Queue:       event.QueueSpider,
	}
	// 队列从未创建（全新部署 / 刚清理过 asynq 键）时 asynq 返回 NOT_FOUND，
	// 这属于「空队列」而不是故障，否则 0 任务的新环境健康检查会永远 warn。
	if infoErr != nil && stderrors.Is(infoErr, asynq.ErrQueueNotFound) {
		infoErr = nil
		info = &asynq.QueueInfo{Queue: event.QueueSpider}
	}
	if infoErr != nil || info == nil {
		if infoErr != nil {
			log.Errorf("SpiderService.Health: 查询 asynq 队列 %s 失败: %v", event.QueueSpider, infoErr)
		}
		reply.Status = "warn"
		reply.Message = "Spider 队列指标查询失败，请检查 Redis 与 asynq 消费者"
		return reply
	}

	reply.Pending = int64(info.Pending)
	reply.Active = int64(info.Active)
	reply.Scheduled = int64(info.Scheduled)
	reply.Retry = int64(info.Retry)
	reply.Archived = int64(info.Archived)
	// 前端兼容别名：排队中 = pending + scheduled + retry（都还没被 worker 取走）；运行中 = active。
	reply.Queued = reply.Pending + reply.Scheduled + reply.Retry
	reply.Running = reply.Active
	reply.ActiveWorkers = countSpiderActiveWorkers(servers, serversErr)
	if info.Archived > 0 {
		reply.Status = "warn"
		reply.Message = fmt.Sprintf("Spider 队列有 %d 个死信任务（archived），需人工排查后重新入队", info.Archived)
	}
	return reply
}

// countSpiderActiveWorkers 统计正在消费 spider 队列的 asynq server 的活跃 worker 数。
func countSpiderActiveWorkers(servers []*asynq.ServerInfo, err error) int64 {
	if err != nil {
		log.Errorf("SpiderService.Health: 查询 asynq servers 失败: %v", err)
		return 0
	}
	var workers int64
	for _, srv := range servers {
		if srv == nil {
			continue
		}
		if _, ok := srv.Queues[event.QueueSpider]; !ok {
			continue
		}
		workers += int64(len(srv.ActiveWorkers))
	}
	return workers
}

func (s *SpiderService) Retry(ctx context.Context, jobId int64) (*RetryJobReply, error) {
	if jobId <= 0 {
		return nil, errors.BadRequest("参数错误", "jobId不能为空")
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	var job model.SpiderRefreshJob
	if err := s.db.Where("id = ?", jobId).First(&job).Error; err != nil {
		return nil, errors.NotFound("任务不存在", "未找到抓取任务")
	}
	// 对外只有 failed；内部 expired 也允许重试（都是“没跑成功、可重新发起”）。
	if job.Status != model.SpiderJobStatusFailed && job.Status != model.SpiderJobStatusExpired {
		return nil, errors.BadRequest("状态错误", "只能重试失败任务")
	}
	if !sess.CanOperateUser(job.UserID) {
		return nil, errors.Forbidden("权限错误", "无权重试该任务")
	}
	platform := job.Platform
	// 单平台失败任务若属于无服务端凭据平台（洛谷/QOJ），重试只会再失败一次，直接友好返回（B9）。
	if isClientSyncOnlyPlatform(platform) {
		return &RetryJobReply{
			Code:    0,
			Message: fmt.Sprintf("%s 服务端抓取已下线，无法由服务端重试；请安装浏览器同步插件同步数据", platform),
			JobId:   0,
		}, nil
	}
	kind := job.Kind
	if kind == "" || kind == model.SpiderJobKindPlugin {
		kind = model.SpiderJobKindManual
	}
	newJobId, err := s.spider.Do(job.UserID, kind, platform, "retry", sess.UserID)
	if err != nil {
		if stderrors.Is(err, task.ErrActiveRefreshJob) {
			return &RetryJobReply{
				Code:    0,
				Message: "已有抓取任务正在进行，请稍等",
				JobId:   newJobId,
			}, nil
		}
		return nil, InternalError
	}
	recordCoreOperation(ctx, s.db, "spider.retry", "spider_job", jobId, map[string]any{
		"userId":   job.UserID,
		"platform": platform,
		"newJobId": newJobId,
	})
	return &RetryJobReply{
		Code:    0,
		Message: "重试任务已加入队列",
		JobId:   newJobId,
	}, nil
}

func (s *SpiderService) RebuildAll(ctx context.Context) (*RebuildAllReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.IsCoachOrAdmin() {
		return nil, errors.Forbidden("权限错误", "只有管理员和教练可以触发全站重爬")
	}

	var userIds []int64
	if err := s.db.Model(&model.Platform{}).
		Distinct("user_id").
		Order("user_id ASC").
		Pluck("user_id", &userIds).Error; err != nil {
		return nil, InternalError
	}

	reply := &RebuildAllReply{
		Code:       0,
		Message:    "全站全量重爬任务已提交",
		TotalUsers: int64(len(userIds)),
		JobIds:     make([]int64, 0, len(userIds)),
	}
	for _, userId := range userIds {
		jobId, err := s.spider.Do(userId, model.SpiderJobKindRebuild, "", "admin_rebuild", sess.UserID)
		if err != nil {
			if stderrors.Is(err, task.ErrActiveRefreshJob) {
				reply.Skipped++
				if jobId > 0 {
					reply.JobIds = append(reply.JobIds, jobId)
				}
				continue
			}
			return nil, InternalError
		}
		reply.QueuedJobs++
		reply.JobIds = append(reply.JobIds, jobId)
	}
	recordCoreOperation(ctx, s.db, "spider.rebuild_all", "spider_job", 0, map[string]any{
		"totalUsers": reply.TotalUsers,
		"queuedJobs": reply.QueuedJobs,
		"skipped":    reply.Skipped,
	})
	return reply, nil
}

func (s *SpiderService) Status(ctx context.Context, req *spider.StatusReq) (*spider.StatusRes, error) {
	if req.UserId <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanOperateUser(req.UserId) {
		return nil, errors.Forbidden("权限错误", "无权查看该用户抓取状态")
	}

	var platforms []model.Platform
	if err := s.db.Where("user_id = ?", req.UserId).Find(&platforms).Error; err != nil {
		return nil, InternalError
	}
	var statuses []model.SpiderSyncStatus
	if err := s.db.Where("user_id = ?", req.UserId).Find(&statuses).Error; err != nil {
		return nil, InternalError
	}
	statusByPlatform := make(map[string]model.SpiderSyncStatus, len(statuses))
	for _, item := range statuses {
		statusByPlatform[item.Platform] = item
	}

	now := time.Now()
	canViewError := sess.CanOperateUser(req.UserId)
	result := make([]*spider.SyncStatusInfo, 0, len(platforms))
	for _, plat := range platforms {
		item, ok := statusByPlatform[plat.Platform]
		// 内部 idle（以及缺行）对外统一为 never，兼容前端 ChangeProfile 旧轮询口径。
		statusText := "never"
		lastStartedAt := int64(0)
		lastFinishedAt := int64(0)
		lastSuccessAt := int64(0)
		lastFetchedCount := int64(0)
		updatedAt := int64(0)
		lastError := ""
		isStale := true
		if ok {
			statusText = externalSyncStatusText(item.Status)
			lastStartedAt = toUnix(item.LastStartedAt)
			lastFinishedAt = toUnix(item.LastFinishedAt)
			lastSuccessAt = toUnix(item.LastSuccessAt)
			lastFetchedCount = item.LastFetchedCount
			updatedAt = item.UpdatedAt.Unix()
			if canViewError {
				lastError = item.LastError
			}
			isStale = item.LastSuccessAt == nil || now.Sub(*item.LastSuccessAt) > staleAfter
		}
		result = append(result, &spider.SyncStatusInfo{
			Platform:         plat.Platform,
			Username:         plat.Username,
			Status:           statusText,
			LastStartedAt:    lastStartedAt,
			LastFinishedAt:   lastFinishedAt,
			LastSuccessAt:    lastSuccessAt,
			LastError:        lastError,
			LastFetchedCount: lastFetchedCount,
			IsStale:          isStale,
			CanViewError:     canViewError,
			UpdatedAt:        updatedAt,
		})
	}

	return &spider.StatusRes{
		Code:              0,
		Message:           "获取抓取状态成功",
		Data:              result,
		StaleAfterSeconds: int64(staleAfter.Seconds()),
		GeneratedAt:       now.Unix(),
	}, nil
}

func (s *SpiderService) SetSpider(ctx context.Context, req *spider.SetSpiderReq) (*spider.SetSpiderRep, error) {
	// 绑定 OJ 账号属于改资料写操作：本人或管理员（CanEditProfile）。
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if !sess.CanEditProfile(req.UserId) {
		return nil, SetForbidden
	}
	// 教师（role3）没有 OJ：绑定接口直接拒绝（spec §3.2；前端也会隐藏入口，后端兜底）。
	if !sess.CanBindOJ() {
		return nil, errors.Forbidden("权限不足", "教师账号不支持绑定 OJ 账号")
	}
	platform, ok := spiderpkg.CanonicalPlatform(req.Platform)
	if !ok {
		return nil, errors.BadRequest("平台参数错误", "不支持的 OJ 平台")
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return nil, errors.BadRequest("用户名不能为空", "OJ 用户名不能为空")
	}
	// 洛谷支持填数字 UID 或用户名：非纯数字自动归一为数字 UID 落库，便于阶段 2 插件核对本人账号。
	if platform == spiderpkg.LuoGu {
		if _, isNum := resolveNumericLuoguUID(username); !isNum {
			resolved, resolveErr := s.resolveLuoguIdentity(ctx, sess.UserID, username)
			if resolveErr != nil {
				return nil, resolveErr
			}
			username = resolved.UID
		}
	}
	req.Platform = platform
	req.Username = username
	// 限流：绑定/换绑按「用户+平台」分桶（10 §1），同平台仍 30s 冷却，不同平台互不影响。
	limiter := s.getLimiterByKey(bindLimiterKey(req.UserId, platform), bindCooldown)
	if !limiter.Allow() {
		return nil, RateLimitError
	}
	var existing model.Platform
	hasExistingBinding := s.db.Where("user_id = ? AND platform = ?", req.UserId, platform).First(&existing).Error == nil
	isSameBinding := hasExistingBinding && samePlatformUsername(platform, existing.Username, username)
	if isCodeforcesPlatform(platform) && isSameBinding && s.platformRefreshStartedWithin(req.UserId, platform, codeforcesManualRefreshWindow) {
		return &spider.SetSpiderRep{
			Code:    0,
			Message: "Codeforces 官方 API 限流较严格，该账号最近已刷新过，请 30 分钟后再试",
		}, nil
	}
	// 服务端抓取能力收口到 spider.IsServerSyncEnabled 唯一真相源：
	//   - 有服务端抓取能力的平台：pendingFullSync=true，换号不清旧数据（由全量抓取事务内替换，抓取失败不丢历史）；
	//   - 无服务端凭据平台（如洛谷/QOJ，阶段 2 浏览器插件同步）：pendingFullSync=false，
	//     换号时在同一次事务里清理旧账号全部业务数据，避免旧号记录挂在新号名下（B5）。
	pendingFullSync, purgeOldOnChange := platformBindingMode(platform)
	// 单事务原子 Upsert：绝不事务外先 Delete 再 Save（那会在抓取失败时丢绑定/丢历史）。
	// changed 表示绑定用户名是否发生变化（与 SQL 内 LOWER(...) 判定一致），hadExisting 表示事务前是否已有绑定。
	changed, hadExisting, err := s.upsertPlatformBinding(ctx, req.UserId, platform, username, pendingFullSync, purgeOldOnChange)
	if err != nil {
		if isDuplicateBindingError(err) {
			// 事务已回滚：原绑定与历史数据完好，仅提示账号已被他人绑定
			return nil, DuplicateBindingError
		}
		log.Errorf("SetSpider: upsert platform binding failed: %v", err)
		return nil, InternalError
	}
	// 注意：有服务端抓取能力的平台绝不能提前删除 submit_logs（旧数据由全量抓取事务内替换），
	// 否则抓取失败会丢历史数据；无凭据平台的换号清理已在 upsert 事务内完成。
	s.invalidateUserStatisticCache(ctx, req.UserId)
	// 无服务端凭据平台：绑定已落库，不再入队必然失败的服务端抓取任务，直接提示使用浏览器同步插件。
	if purgeOldOnChange {
		recordCoreOperation(ctx, s.db, "spider.set_binding", "user", req.UserId, map[string]any{
			"platform":        req.Platform,
			"usernameChanged": changed,
			"hadExisting":     hadExisting,
			"syncMode":        "client_plugin",
		})
		return &spider.SetSpiderRep{
			Code:    0,
			Message: setSpiderClientSyncMessage(platform, username, changed, hadExisting),
		}, nil
	}
	// 绑定只落库（platforms + spider_sync_statuses），抓取另起独立任务：
	// 每个用户最多 1 个合并 bind 任务（kind=bind, platform=''），绝不按平台扇出；
	// 已有活跃 bind/其它任务时 EnsureBindJob 返回 (0,nil)，待补全量由任务收尾或 cron 兜底。
	jobId, err := s.spider.EnsureBindJob(req.UserId, "bind", sess.UserID)
	if err != nil {
		recordCoreOperation(ctx, s.db, "spider.set_binding", "user", req.UserId, map[string]any{
			"platform":    req.Platform,
			"enqueueFail": err.Error(),
		})
		log.Errorf("SetSpider: ensure bind refresh job failed: %v", err)
		return &spider.SetSpiderRep{
			Code:    0,
			Message: "绑定已保存，但抓取任务排队失败，请稍后点手动更新",
		}, nil
	}
	recordCoreOperation(ctx, s.db, "spider.set_binding", "user", req.UserId, map[string]any{
		"platform":        req.Platform,
		"usernameChanged": changed,
		"jobId":           jobId,
	})
	if jobId == 0 {
		return &spider.SetSpiderRep{
			Code:    0,
			Message: "绑定已保存；已有抓取任务正在进行，待补全量数据将在任务结束后自动补跑",
		}, nil
	}
	return &spider.SetSpiderRep{
		Code:    0,
		Message: "设置成功，请稍等片刻，您的全量OJ数据正在更新",
	}, nil
}

// platformBindingUpsertSQL 单事务原子 Upsert 绑定（v1：platforms 只存绑定本身）。
//
// ON CONFLICT (user_id, platform) 保证同一用户同一平台永远只有一行，并发重复绑定不会出现
// "先删后插"造成的绑定丢失。同名重复保存（大小写不敏感，与唯一索引
// uq_platforms_platform_username 的 LOWER(username) 口径一致）保持 binding_version 与 bound_at；
// 换号则 binding_version + 1（旧插件会话/在途抓取据此失效）并刷新 bound_at。
// 同步进度/断点/待补全量全部在 spider_sync_statuses，不在本表。
const platformBindingUpsertSQL = `
INSERT INTO platforms (user_id, platform, username, binding_version, bound_at, created_at, updated_at)
VALUES (?, ?, ?, 1, NOW(), NOW(), NOW())
ON CONFLICT (user_id, platform) DO UPDATE SET
  username = EXCLUDED.username,
  binding_version = CASE WHEN LOWER(platforms.username) = LOWER(EXCLUDED.username) THEN platforms.binding_version ELSE platforms.binding_version + 1 END,
  bound_at = CASE WHEN LOWER(platforms.username) = LOWER(EXCLUDED.username) THEN platforms.bound_at ELSE NOW() END,
  updated_at = NOW()`

// platformSyncStatusResetSQL 绑定/换绑后把 (user_id, platform) 的同步状态机写为 idle：
//   - 新绑/换号：pending_full_sync=本次值（server=true 待全量补跑；plugin=false），
//     清空 head_submit_id 与全部进度（status/last_*/consecutive_failure）；
//   - 同名重复保存：保持原状态与断点，pending_full_sync 取旧值与新值的 AND（可把历史脏标洗回 false）。
//
// 参数顺序：user, platform, mode, pending, changed×9。
const platformSyncStatusResetSQL = `
INSERT INTO spider_sync_statuses
  (user_id, platform, mode, status, pending_full_sync, head_submit_id, last_fetched_count, consecutive_failure, updated_at)
VALUES (?, ?, ?, 'idle', ?, '', 0, 0, NOW())
ON CONFLICT (user_id, platform) DO UPDATE SET
  mode = EXCLUDED.mode,
  status = CASE WHEN ? THEN 'idle' ELSE spider_sync_statuses.status END,
  pending_full_sync = CASE WHEN ? THEN EXCLUDED.pending_full_sync ELSE (spider_sync_statuses.pending_full_sync AND EXCLUDED.pending_full_sync) END,
  head_submit_id = CASE WHEN ? THEN '' ELSE spider_sync_statuses.head_submit_id END,
  last_started_at = CASE WHEN ? THEN NULL ELSE spider_sync_statuses.last_started_at END,
  last_finished_at = CASE WHEN ? THEN NULL ELSE spider_sync_statuses.last_finished_at END,
  last_success_at = CASE WHEN ? THEN NULL ELSE spider_sync_statuses.last_success_at END,
  last_error = CASE WHEN ? THEN '' ELSE spider_sync_statuses.last_error END,
  last_fetched_count = CASE WHEN ? THEN 0 ELSE spider_sync_statuses.last_fetched_count END,
  consecutive_failure = CASE WHEN ? THEN 0 ELSE spider_sync_statuses.consecutive_failure END,
  updated_at = NOW()`

// platformBindingMode 返回绑定落库时的（待补全量标记, 换号是否清理旧数据）。
//
// 统一由 spider.IsServerSyncEnabled 判定，杜绝 SetSpider/Update/Retry/HasPendingFullSync
// 各自猜测平台是否需要服务端抓取导致 pending_full_sync 口径分裂（B1）。
func platformBindingMode(platform string) (pendingFullSync bool, purgeOldOnChange bool) {
	serverSyncEnabled := spiderpkg.IsServerSyncEnabled(platform)
	return serverSyncEnabled, !serverSyncEnabled
}

// syncModeForPlatform 返回平台同步模式：洛谷/QOJ=plugin，其余 server。
func syncModeForPlatform(platform string) string {
	if spiderpkg.IsServerSyncEnabled(platform) {
		return model.SpiderSyncModeServer
	}
	return model.SpiderSyncModePlugin
}

// isClientSyncOnlyPlatform 判断该平台是否只能通过浏览器插件同步（服务端未配置公用抓取凭据）。
// 空平台表示全平台刷新，不拦截（由 biz 层 filterRunnableServerPlatforms 逐平台跳过）。
func isClientSyncOnlyPlatform(platform string) bool {
	platform = strings.TrimSpace(platform)
	return platform != "" && !spiderpkg.IsServerSyncEnabled(platform)
}

// setSpiderClientSyncMessage 生成无服务端凭据平台（浏览器插件同步）的绑定结果提示。
func setSpiderClientSyncMessage(platform, username string, changed, hadExisting bool) string {
	if hadExisting && changed {
		return fmt.Sprintf("已换绑为新账号（%s），旧账号历史数据已清理；浏览器同步插件已上线，请安装插件同步新账号记录", username)
	}
	return fmt.Sprintf("绑定已保存（账号：%s）。%s 服务端抓取已下线，浏览器同步插件已上线，请安装插件同步", username, platform)
}

// upsertPlatformBinding 在单个事务内完成绑定写入、同步状态机重置与（插件平台）换号旧数据清理。
//
// 返回的 changed 表示"用户名是否发生变化"（首次绑定也算变化），hadExisting 表示事务前是否已有绑定，
// 供调用方决定提示文案与是否需要入队补跑。pendingFullSync 是本次写入的待补全量标记；
// purgeOldOnChange 为 true 且确实换号时，在同一事务内调用 purgeUserPlatformDataTx 清空旧账号的 5 张业务表——
// 任一步失败整笔回滚，旧绑定与旧数据都不会丢（B5）。
func (s *SpiderService) upsertPlatformBinding(ctx context.Context, userId int64, platform, username string, pendingFullSync, purgeOldOnChange bool) (changed bool, hadExisting bool, err error) {
	mode := syncModeForPlatform(platform)
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 行锁住旧绑定，保证并发 SetSpider 时 changed 判定与随后 Upsert 之间没有竞态窗口。
		var previous string
		row := tx.Raw("SELECT username FROM platforms WHERE user_id = ? AND platform = ? FOR UPDATE", userId, platform).Row()
		switch scanErr := row.Scan(&previous); {
		case scanErr == nil:
			hadExisting = true
			changed = bindingUsernameChanged(previous, username)
		case stderrors.Is(scanErr, sql.ErrNoRows):
			changed = true
		default:
			return scanErr
		}
		if result := tx.Exec(platformBindingUpsertSQL, userId, platform, username); result.Error != nil {
			return result.Error
		}
		// 同步状态机：新绑/换号重置为 idle（server 平台挂 pending_full_sync），同名保存保留进度。
		if result := tx.Exec(platformSyncStatusResetSQL,
			userId, platform, mode, pendingFullSync,
			changed, changed, changed, changed, changed, changed, changed, changed, changed,
		); result.Error != nil {
			return result.Error
		}
		if !changed {
			return nil
		}
		if purgeOldOnChange && hadExisting {
			return purgeUserPlatformDataTx(tx, userId, platform)
		}
		return nil
	})
	return changed, hadExisting, err
}

// purgeUserPlatformDataTx 在调用方事务内清空某用户某平台的全部业务数据（5 张表）：
// submit_logs、user_solved_problems、user_platform_stats、user_platform_daily_stats，
// 以及经 contests.platform 关联的 contest_participations。
//
// 换绑（SetSpider）与解绑（Unbind）复用同一函数，避免两处清理口径不一致漏表（B5）。
// 解绑只删该平台一行绑定（spider_sync_statuses 由复合外键级联删除），其它平台的同步进度不受影响。
func purgeUserPlatformDataTx(tx *gorm.DB, userId int64, platform string) error {
	// 1. 提交记录
	if err := tx.Where("user_id = ? AND platform = ?", userId, platform).Delete(&model.SubmitLog{}).Error; err != nil {
		return err
	}
	// 2. 去重过题物化表
	if err := tx.Where("user_id = ? AND platform = ?", userId, platform).Delete(&model.UserSolvedProblem{}).Error; err != nil {
		return err
	}
	// 3. 零假行外部平台双汇总表
	if err := tx.Where("user_id = ? AND platform = ?", userId, platform).Delete(&model.UserPlatformStats{}).Error; err != nil {
		return err
	}
	if err := tx.Where("user_id = ? AND platform = ?", userId, platform).Delete(&model.UserPlatformDailyStats{}).Error; err != nil {
		return err
	}
	// 4. 该平台比赛的参赛记录（contest_participations 无 platform 列，经 contests 关联）
	contestIDs := tx.Model(&model.Contest{}).Select("id").Where("platform = ?", platform)
	if err := tx.Where("user_id = ? AND contest_ref_id IN (?)", userId, contestIDs).Delete(&model.ContestParticipation{}).Error; err != nil {
		return err
	}
	// 5. 阶段 2 插件同步数据：审计 / 分页回执 / 插件授权，与业务数据同一事务清理。
	return bizservice.PurgeClientSyncDataTx(tx, userId, platform)
}

// bindingUsernameChanged 与 platformBindingUpsertSQL 内的 LOWER(a) = LOWER(b) 判定保持一致：
// 大小写不敏感，且忽略首尾空格（username 已在入口 TrimSpace）。
func bindingUsernameChanged(previous, next string) bool {
	return !strings.EqualFold(strings.TrimSpace(previous), strings.TrimSpace(next))
}

// isDuplicateBindingError 识别 PG 唯一索引冲突（SQLSTATE 23505）。
// 优先用 pgx/libpq 提供的 SQLState() 接口（零驱动依赖），再兜底匹配错误文本。
func isDuplicateBindingError(err error) bool {
	if err == nil {
		return false
	}
	var sqlState interface{ SQLState() string }
	if stderrors.As(err, &sqlState) && sqlState.SQLState() == "23505" {
		return true
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "23505") ||
		strings.Contains(text, "uq_platforms_platform_username") ||
		strings.Contains(text, "duplicate key value violates unique constraint")
}

// UnbindRequest 解绑 OJ 账号请求。
// 走手写路由 POST /v1/core/spider/unbind（免重编 proto），字段同时支持 JSON body 与 query。
type UnbindRequest struct {
	UserID   int64  `json:"userId"`
	Platform string `json:"platform"`
}

// UnbindReply 解绑结果，直接作为 POST /v1/core/spider/unbind 的响应体。
type UnbindReply struct {
	Code     int    `json:"code"`
	Message  string `json:"message"`
	UserID   int64  `json:"userId"`
	Platform string `json:"platform"`
	Removed  bool   `json:"removed"`
}

// Unbind 解绑（彻底删除）某用户某平台的 OJ 账号及该平台的全部抓取数据。
//
// 权限：本人或教练/管理员（沿用 0B 现有 auth 上下文方式，1B 才强类型化）。
// 单事务内删除 platforms（复合外键级联 spider_sync_statuses）、submit_logs、
// user_solved_problems 与 contest_participations，提交后再清该用户缓存。
func (s *SpiderService) Unbind(ctx context.Context, req UnbindRequest) (*UnbindReply, error) {
	sess, err := requireSession(ctx)
	if err != nil {
		return nil, err
	}
	if req.UserID <= 0 {
		return nil, errors.BadRequest("参数错误", "userId不能为空")
	}
	if !sess.CanOperateUser(req.UserID) {
		return nil, errors.Forbidden("权限错误", "无权解绑该用户的 OJ 账号")
	}
	platform, ok := spiderpkg.CanonicalPlatform(req.Platform)
	if !ok {
		return nil, errors.BadRequest("平台参数错误", "不支持的 OJ 平台")
	}

	removed := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1. platforms：外键 ON DELETE CASCADE 同时删掉 spider_sync_statuses
		result := tx.Where("user_id = ? AND platform = ?", req.UserID, platform).Delete(&model.Platform{})
		if result.Error != nil {
			return result.Error
		}
		removed = result.RowsAffected > 0
		// 2. 该平台的全部业务数据（与换绑清理复用同一函数 purgeUserPlatformDataTx，避免漏表）
		return purgeUserPlatformDataTx(tx, req.UserID, platform)
	})
	if err != nil {
		log.Errorf("Unbind: delete spider data failed user=%d platform=%s: %v", req.UserID, platform, err)
		return nil, InternalError
	}

	s.invalidateUserStatisticCache(ctx, req.UserID)
	s.purgeClientSyncSessions(ctx, req.UserID, platform)
	recordCoreOperation(ctx, s.db, "spider.unbind", "user", req.UserID, map[string]any{
		"platform": platform,
		"removed":  removed,
	})
	message := "已解绑该 OJ 账号，相关抓取数据已清理；如需继续统计请重新绑定"
	if !removed {
		message = "该 OJ 账号原本未绑定，已清理残留数据"
	}
	return &UnbindReply{
		Code:     0,
		Message:  message,
		UserID:   req.UserID,
		Platform: platform,
		Removed:  removed,
	}, nil
}

func (s *SpiderService) invalidateUserStatisticCache(ctx context.Context, userId int64) {
	if err := s.rdb.Del(
		ctx,
		fmt.Sprintf("core:submit_log:user:%d", userId),
		"core:submit_log:user:-1",
		fmt.Sprintf("user:%d:lastSubmitTime", userId),
		fmt.Sprintf("statistic:period:%d", userId),
		"statistic:period:-1",
		fmt.Sprintf("statistic:platform-period:%d", userId),
		"statistic:platform-period:-1",
		fmt.Sprintf("core:contest_log:user:%d", userId),
	).Err(); err != nil {
		log.Errorf("SetSpider: redis del failed: %v", err)
	}

	for _, pattern := range []string{
		fmt.Sprintf("statistic:heatmap:%d:*:*:*", userId),
		"statistic:heatmap:0:*:*:*",
		fmt.Sprintf("core:contest_log:user:%d:*", userId),
	} {
		iter := s.rdb.Scan(ctx, 0, pattern, 200).Iterator()
		for iter.Next(ctx) {
			if err := s.rdb.Del(ctx, iter.Val()).Err(); err != nil {
				log.Errorf("SetSpider: redis del pattern=%s key=%s failed: %v", pattern, iter.Val(), err)
			}
		}
		if err := iter.Err(); err != nil {
			log.Errorf("SetSpider: redis scan pattern=%s failed: %v", pattern, err)
		}
	}
}

func NewSpiderService(data *data.Data, spider *task.SpiderTask, inspector *asynq.Inspector) *SpiderService {
	return &SpiderService{
		db:        data.DB,
		rdb:       data.RDB,
		spider:    spider,
		inspector: inspector,
	}
}
