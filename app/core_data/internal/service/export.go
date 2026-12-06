package service

// 「历史做题记录导出」服务层（03 §5/§6；PR1 同步单人导出 + PR2 异步 ZIP 与下载）。
//
// 同步路径：参数归一化（export_params.go）→ 鉴权（export_members.go）→ 限流（export_limiter.go）
// → 行数预检 → 查 submit_logs（dal/export.go）→ 生成 CSV/TXT（export_writer.go）→ 写审计。
// 异步路径：CreateJob 双预检后写 Redis 任务并投 asynq（event.QueueExport）→ worker（本文件
// RunExportJob）逐个成员生成 CSV/TXT 打包 Deflate ZIP → 状态/列表/下载接口只对发起人可见。
//
// 红线：
//   - 先鉴权、后查库（403/404 不泄露目标是否存在）；
//   - 拒绝必须发生在写第一字节之前；异步任务失败只改状态，不产生半成品文件（.tmp 清理）；
//   - 只导 submit_logs 真实流水，不补假行；不 JOIN users（走 contracts.OrgBridge）；
//   - 审计 detail 只记行为与汇总（行数/人数/字节/耗时），不记文件内容；
//   - 文件只进 EXPORT_DIR（0600），绝不进 Redis；jobId 32 位小写 hex，下载路径白名单校验；
//   - 对外错误只给中文提示，原始 DB 错误只进日志（SEC-17）。

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/event"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/hibiken/asynq"
	"gorm.io/gorm"
)

// 导出审计 action（03 §5.4）：同步单人 / 异步任务。
const (
	exportActionRecords = "export.records"
	exportActionJob     = "export.job"
)

// 导出对外统一文案（404 不区分「不存在/非本人/已过期」，防泄露）。
const (
	exportFileGoneMessage       = "导出文件不存在或已过期"
	exportJobUnavailableMessage = "导出功能暂不可用，请稍后再试"
)

// ExportLimits 是导出上限与限流参数（可注入：测试用小上限验证 413，05 §1 第 8 轮）。
type ExportLimits struct {
	MaxRows         int // 单个导出包行数上限
	MaxStudents     int // 班级/队伍人数上限
	SyncPerMinute   int // 同步导出每用户每分钟次数
	SyncMaxInFlight int // 同步导出全局并发
	AsyncPerHour    int // 异步导出创建每用户每小时次数
}

// DefaultExportLimits 返回 05 §2 定稿的生产参数。
func DefaultExportLimits() ExportLimits {
	return ExportLimits{
		MaxRows:         ExportRowsCapDefault,
		MaxStudents:     ExportStudentsCapDefault,
		SyncPerMinute:   ExportSyncPerMinuteDefault,
		SyncMaxInFlight: ExportSyncInFlightDefault,
		AsyncPerHour:    ExportAsyncPerHourDefault,
	}
}

// exportSubmitLogReader 抽象导出需要的只读流水查询（生产实现是 dal.ExportDal，单测注入 fake）。
type exportSubmitLogReader interface {
	ListSubmitLogs(ctx context.Context, filter dal.ExportFilter) ([]model.SubmitLog, error)
	CountSubmitLogs(ctx context.Context, filter dal.ExportFilter) (int64, error)
	CountSubmitLogsByUser(ctx context.Context, userIDs []int64, filter dal.ExportFilter) ([]dal.ExportUserRowCount, error)
}

// ExportJobQueue 是异步导出投递的 asynq 最小依赖（*asynq.Client 实现；单测可注入 fake）。
type ExportJobQueue interface {
	Enqueue(task *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error)
}

// ExportService 是做题记录导出服务（HTTP 手写 handler 与 asynq worker 共用）。
type ExportService struct {
	db      *gorm.DB
	reader  exportSubmitLogReader
	org     contracts.OrgBridge
	jobs    ExportJobRepository
	queue   ExportJobQueue
	limits  ExportLimits
	limiter *exportLimiter
	// createLimiter 是异步创建频率（10 次/小时，进程内滑动窗口）。
	createLimiter *exportWindowLimiter
	now           func() time.Time
	// retryCountFn 读取 asynq 当前投递的重试次数；抽成字段便于单测覆盖「running 卡住后重试」分支。
	retryCountFn func(ctx context.Context) int

	asyncMu  sync.RWMutex
	asyncErr error
}

// NewExportService 构造导出服务：org 由 cmd/server 在 user 模块就绪后注入（延迟绑定的
// contracts.UserBridge 内嵌 OrgBridge）；queue/jobs 为异步导出依赖（nil 时异步接口降级 503）。
func NewExportService(d *data.Data, org contracts.OrgBridge, queue ExportJobQueue, jobs ExportJobRepository) *ExportService {
	return newExportService(d, org, queue, jobs, DefaultExportLimits(), time.Now, nil)
}

// newExportService 是内部构造函数：允许测试注入上限、时钟、流水读取器与异步依赖。
func newExportService(d *data.Data, org contracts.OrgBridge, queue ExportJobQueue, jobs ExportJobRepository, limits ExportLimits, clock func() time.Time, reader exportSubmitLogReader) *ExportService {
	if clock == nil {
		clock = time.Now
	}
	defaults := DefaultExportLimits()
	if limits.MaxRows <= 0 {
		limits.MaxRows = defaults.MaxRows
	}
	if limits.MaxStudents <= 0 {
		limits.MaxStudents = defaults.MaxStudents
	}
	if limits.SyncPerMinute < 0 {
		limits.SyncPerMinute = defaults.SyncPerMinute
	}
	if limits.SyncMaxInFlight < 0 {
		limits.SyncMaxInFlight = defaults.SyncMaxInFlight
	}
	if limits.AsyncPerHour <= 0 {
		limits.AsyncPerHour = defaults.AsyncPerHour
	}
	limiter := newExportLimiter(limits.SyncPerMinute, limits.SyncMaxInFlight)
	limiter.now = clock
	createLimiter := newExportWindowLimiter(limits.AsyncPerHour, time.Hour)
	createLimiter.now = clock
	service := &ExportService{
		org:           org,
		jobs:          jobs,
		queue:         queue,
		limits:        limits,
		limiter:       limiter,
		createLimiter: createLimiter,
		now:           clock,
		retryCountFn:  exportRetryCount,
	}
	if d != nil {
		service.db = d.DB
	}
	if reader != nil {
		service.reader = reader
	} else if d != nil {
		service.reader = dal.NewExportDal(d)
	}
	return service
}

// Limits 返回当前上限（自检/测试用）。
func (s *ExportService) Limits() ExportLimits {
	if s == nil {
		return ExportLimits{}
	}
	return s.limits
}

// AsyncAvailable 返回异步导出是否可用：EXPORT_ENABLED=false / EXPORT_DIR 不可写 /
// 消费者启动失败时返回 503 错误，否则 nil。
func (s *ExportService) AsyncAvailable() error {
	if s == nil || s.jobs == nil || s.queue == nil {
		return exportUnavailable()
	}
	if err := s.jobs.Enabled(); err != nil {
		return exportUnavailable()
	}
	s.asyncMu.RLock()
	err := s.asyncErr
	s.asyncMu.RUnlock()
	if err != nil {
		return exportUnavailable()
	}
	return nil
}

// MarkAsyncUnavailable 由 module 在导出消费者启动失败时调用：异步接口降级 503（不 fatal）。
func (s *ExportService) MarkAsyncUnavailable(reason error) {
	if s == nil {
		return
	}
	s.asyncMu.Lock()
	s.asyncErr = reason
	s.asyncMu.Unlock()
	log.Errorf("export job: 异步导出已降级为 503（reason=%v）", reason)
}

// ContentDisposition 生成异步 ZIP 的 RFC 5987 响应头（UTF-8 名 + ASCII 兜底）。
func (d *ExportDownload) ContentDisposition() string {
	if d == nil {
		return ""
	}
	return exportContentDisposition(d.Filename, d.ASCIIFilename)
}

// CleanupExportFiles 清理 EXPORT_DIR 中超过 24h 的 *.zip/*.tmp（cron 每 10 分钟 + 启动各调一次）。
func (s *ExportService) CleanupExportFiles() (int, error) {
	if s == nil || s.jobs == nil {
		return 0, nil
	}
	return s.jobs.CleanupFiles()
}

// ---------------------------------------------------------------- 同步单人导出

// ExportRecords 是 GET /v1/core/export/records 的完整同步导出流程：
// 归一化 → 鉴权 → 限流 → 解析目标学生 → 行数预检 → 查询 → 生成文件 → 成功/失败审计。
func (s *ExportService) ExportRecords(ctx context.Context, req *ExportRecordsRequest) (*ExportFile, error) {
	started := time.Now()
	if s == nil || s.reader == nil || s.org == nil {
		return nil, exportInternal("导出服务未初始化")
	}
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, exportUnauthorized()
	}
	query, err := normalizeExportQuery(req, s.now())
	if err != nil {
		return nil, err
	}
	if err := authorizeSyncScope(sess, query); err != nil {
		return nil, err
	}
	// 限流在鉴权之后、查库之前：未授权请求不消耗配额。
	if err := s.limiter.acquire(sess.UserID); err != nil {
		return nil, err
	}
	defer s.limiter.release()
	target, err := s.resolveSyncTarget(ctx, sess, query)
	if err != nil {
		return nil, err
	}
	filter := dal.ExportFilter{
		UserID:    target.UserID,
		From:      time.Unix(query.From, 0),
		To:        time.Unix(query.To, 0),
		Platforms: query.Platforms,
		OnlyAc:    query.OnlyAc,
	}
	// 行数预检：超上限在生成/写响应头之前拒绝（不返回残缺文件）。
	count, err := s.reader.CountSubmitLogs(ctx, filter)
	if err != nil {
		s.recordExportFailure(ctx, query, target, "count_failed", "统计导出行数失败", started)
		return nil, s.exportMappedError("统计导出行数失败", "ExportService.ExportRecords.Count", err)
	}
	if s.limits.MaxRows > 0 && count > int64(s.limits.MaxRows) {
		log.Warnf("export records rejected: userId=%d scope=%s rows=%d limit=%d reason=too_large",
			target.UserID, query.Scope, count, s.limits.MaxRows)
		s.recordExportFailure(ctx, query, target, "too_large", fmt.Sprintf("导出行数 %d 超过上限 %d", count, s.limits.MaxRows), started)
		return nil, exportTooLarge(fmt.Sprintf(
			"本次导出 %d 行，超过单次上限 %d 行；请缩小时间范围或分平台导出",
			count, s.limits.MaxRows))
	}
	rows, err := s.reader.ListSubmitLogs(ctx, filter)
	if err != nil {
		s.recordExportFailure(ctx, query, target, "query_failed", "查询提交流水失败", started)
		return nil, s.exportMappedError("查询提交流水失败", "ExportService.ExportRecords.List", err)
	}
	// 预检与查询之间可能有新提交：再兜底一次，绝不生成超上限文件。
	if s.limits.MaxRows > 0 && len(rows) > s.limits.MaxRows {
		s.recordExportFailure(ctx, query, target, "too_large", fmt.Sprintf("导出行数 %d 超过上限 %d", len(rows), s.limits.MaxRows), started)
		return nil, exportTooLarge(fmt.Sprintf(
			"本次导出 %d 行，超过单次上限 %d 行；请缩小时间范围或分平台导出",
			len(rows), s.limits.MaxRows))
	}
	file, err := buildSyncExportFile(*target, query.Format, rows)
	if err != nil {
		s.recordExportFailure(ctx, query, target, "write_failed", "生成导出文件失败", started)
		return nil, s.exportMappedError("生成导出文件失败", "ExportService.ExportRecords.Write", err)
	}
	s.recordExportSuccess(ctx, query, target, file, started)
	// 结构化日志（05 §2）：journalctl 可按 userId/scope/rows/bytes 追溯，不打印文件内容。
	log.Infof("export records success: userId=%d scope=%s format=%s rows=%d students=%d bytes=%d durationMs=%d",
		target.UserID, query.Scope, query.Format, file.Rows, file.Students, len(file.Content),
		time.Since(started).Milliseconds())
	return file, nil
}

// exportUnauthorized 401（全局中间件已强制登录，这里兜底单测直调）。
func exportUnauthorized() error {
	return kerrors.Unauthorized("未登录", "请先登录")
}

// exportMappedError 把内部错误映射为对外安全错误：业务错误原样返回，其余只记日志并返回 500。
func (s *ExportService) exportMappedError(reason, operation string, err error) error {
	if err == nil {
		log.Errorf("%s failed: nil error passed to exportMappedError", operation)
		return exportInternal("导出失败，请稍后重试")
	}
	if exportErr, ok := err.(*ExportError); ok && exportErr != nil {
		return exportErr
	}
	log.Errorf("%s failed: %v", operation, err)
	return exportInternal("导出失败，请稍后重试")
}

// exportSyncAuditDetail 构造同步导出审计 detail（03 §5.4）：
// 成功 = {scope,targetId,format,rows,students,bytes,durationMs}；
// 失败在此基础上把计数归零并追加 errorCode/errorMessage。只记汇总，绝不记文件内容。
func exportSyncAuditDetail(query *ExportQuery, targetID int64, rows, students, bytes int, durationMs int64, errorCode, errorMessage string) map[string]any {
	detail := map[string]any{
		"scope":      query.Scope,
		"targetId":   targetID,
		"format":     query.Format,
		"rows":       rows,
		"students":   students,
		"bytes":      bytes,
		"durationMs": durationMs,
	}
	if errorCode != "" || errorMessage != "" {
		detail["errorCode"] = errorCode
		detail["errorMessage"] = errorMessage
	}
	return detail
}

// recordExportSuccess 写成功审计（export.records）：rows/students/bytes 与导出文件同一结构体。
func (s *ExportService) recordExportSuccess(ctx context.Context, query *ExportQuery, target *ExportMember, file *ExportFile, started time.Time) {
	if s == nil || s.db == nil || query == nil || target == nil || file == nil {
		return
	}
	detail := exportSyncAuditDetail(query, target.UserID, file.Rows, file.Students, len(file.Content),
		time.Since(started).Milliseconds(), "", "")
	recordCoreOperation(ctx, s.db, exportActionRecords, "user", target.UserID, detail)
}

// recordExportFailure 写失败审计（export.records）：只记错误码/文案与汇总，不记文件内容。
func (s *ExportService) recordExportFailure(ctx context.Context, query *ExportQuery, target *ExportMember, errorCode, errorMessage string, started time.Time) {
	if s == nil || s.db == nil || query == nil || target == nil {
		return
	}
	detail := exportSyncAuditDetail(query, target.UserID, 0, 0, 0, time.Since(started).Milliseconds(), errorCode, errorMessage)
	recordCoreOperation(ctx, s.db, exportActionRecords, "user", target.UserID, detail)
}

// ---------------------------------------------------------------- 异步导出：创建 / 状态 / 列表 / 下载

// ExportCreateJobRequest 是 POST /v1/core/export/job 请求体（03 §6.3）。
type ExportCreateJobRequest struct {
	Scope     string   `json:"scope"`
	TargetID  int64    `json:"targetId"`
	From      int64    `json:"from"`
	To        int64    `json:"to"`
	Platforms []string `json:"platforms"`
	OnlyAc    bool     `json:"onlyAc"`
	Format    string   `json:"format"`
}

// ExportCreateJobReply 是 POST /v1/core/export/job 的 202 响应体。
type ExportCreateJobReply struct {
	JobID  string `json:"jobId"`
	Status string `json:"status"`
}

// ExportJobView 是任务状态/「我的导出」列表的单项（字段见 03 §6.3；时间统一 unix 秒）。
type ExportJobView struct {
	JobID        string `json:"jobId"`
	Scope        string `json:"scope"`
	TargetID     int64  `json:"targetId"`
	TargetName   string `json:"targetName"`
	Format       string `json:"format"`
	Status       string `json:"status"`
	Rows         int64  `json:"rows"`
	Students     int    `json:"students"`
	Bytes        int64  `json:"bytes"`
	CreatedAt    int64  `json:"createdAt"`
	FinishedAt   int64  `json:"finishedAt,omitempty"`
	ExpiresAt    int64  `json:"expiresAt"`
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// ExportJobList 是 GET /v1/core/export/jobs 响应体（与 task/culture/ranking 的 list 约定一致）。
type ExportJobList struct {
	List  []ExportJobView `json:"list"`
	Total int             `json:"total"`
}

// ExportDownload 是 GET /v1/core/export/job/file 的成功结果（handler 用 http.ServeContent 流式返回）。
type ExportDownload struct {
	File          *os.File
	Filename      string
	ASCIIFilename string
	Size          int64
	ModTime       time.Time
}

// CreateJob 是 POST /v1/core/export/job 的完整创建流程（03 §7.7）：
// 鉴权 → 参数归一化 → 可用性/频率 → 成员解析（404/400/413）→ 行数 count 预检（413）
// → 写 Redis 任务（queued + active 闸门，409）→ 投 asynq（失败清 Redis 并 500）→ 202。
func (s *ExportService) CreateJob(ctx context.Context, req *ExportCreateJobRequest) (*ExportCreateJobReply, error) {
	started := time.Now()
	if s == nil || s.reader == nil || s.org == nil || s.jobs == nil || s.queue == nil {
		return nil, exportUnavailable()
	}
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, exportUnauthorized()
	}
	query, err := normalizeCreateJobQuery(req, s.now())
	if err != nil {
		return nil, err
	}
	if !sess.CanExportClassData() {
		return nil, exportForbidden("只有教师/助教/管理员可以导出班级记录")
	}
	if err := s.AsyncAvailable(); err != nil {
		return nil, err
	}
	if s.createLimiter != nil {
		if allowed, retryAfter := s.createLimiter.allow(sess.UserID); !allowed {
			// P2-4：Retry-After 返回该用户滑动窗口剩余秒数，而不是固定 3600。
			return nil, exportRateLimited("导出过于频繁，请稍后再试", retryAfter)
		}
	}
	targetName, members, err := s.resolveScopeMembers(ctx, query.Scope, query.TargetID)
	if err != nil {
		return nil, err
	}
	filter := dal.ExportFilter{
		From:      time.Unix(query.From, 0),
		To:        time.Unix(query.To, 0),
		Platforms: query.Platforms,
		OnlyAc:    query.OnlyAc,
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		memberIDs = append(memberIDs, member.UserID)
	}
	counts, err := s.reader.CountSubmitLogsByUser(ctx, memberIDs, filter)
	if err != nil {
		return nil, s.exportMappedError("统计导出行数失败", "ExportService.CreateJob.Count", err)
	}
	var totalRows int64
	for _, row := range counts {
		totalRows += row.Count
	}
	if s.limits.MaxRows > 0 && totalRows > int64(s.limits.MaxRows) {
		log.Warnf("export job rejected: operatorId=%d scope=%s targetId=%d rows=%d students=%d limit=%d reason=too_large",
			sess.UserID, query.Scope, query.TargetID, totalRows, len(members), s.limits.MaxRows)
		return nil, exportTooLarge(fmt.Sprintf(
			"本次导出 %d 行 / %d 人，超过单次上限 %d 行；请缩小时间范围或分平台导出",
			totalRows, len(members), s.limits.MaxRows))
	}
	jobID, err := NewExportJobID()
	if err != nil {
		return nil, exportInternal("导出失败，请稍后重试")
	}
	now := s.now()
	fileName, _ := buildAsyncZipFilename(query.Scope, targetName, query.TargetID, now)
	job := &ExportJob{
		JobID:        jobID,
		OperatorID:   sess.UserID,
		OperatorRole: sess.RoleID,
		Scope:        query.Scope,
		TargetID:     query.TargetID,
		TargetName:   targetName,
		Format:       query.Format,
		Status:       ExportJobStatusQueued,
		CreatedAt:    now.Unix(),
		ExpiresAt:    now.Add(ExportJobTTL).Unix(),
		FileName:     fileName,
	}
	if err := s.jobs.Create(ctx, job); err != nil {
		if errors.Is(err, ErrExportJobActive) {
			return nil, exportConflict("已有导出任务正在生成，请稍后在『我的导出』查看")
		}
		if errors.Is(err, ErrExportDisabled) {
			return nil, exportUnavailable()
		}
		return nil, s.exportMappedError("创建导出任务失败", "ExportService.CreateJob.Store", err)
	}
	payload := event.ExportJobPayload{
		JobID:      jobID,
		OperatorID: sess.UserID,
		Scope:      query.Scope,
		TargetID:   query.TargetID,
		From:       query.From,
		To:         query.To,
		Platforms:  query.Platforms,
		OnlyAc:     query.OnlyAc,
		Format:     query.Format,
	}
	task, err := event.NewExportJobTask(payload)
	if err != nil {
		_ = s.jobs.DeleteOnCreateFailure(ctx, job)
		log.Errorf("export job: 编码任务失败 jobId=%s: %v", jobID, err)
		return nil, exportInternal("导出失败，请稍后重试")
	}
	if _, err := s.queue.Enqueue(task); err != nil {
		_ = s.jobs.DeleteOnCreateFailure(ctx, job)
		log.Errorf("export job: 投递 asynq 失败 jobId=%s: %v", jobID, err)
		return nil, exportInternal("导出任务提交失败，请稍后重试")
	}
	log.Infof("export job created: jobId=%s operatorId=%d scope=%s targetId=%d students=%d rows=%d durationMs=%d",
		jobID, sess.UserID, query.Scope, query.TargetID, len(members), totalRows, time.Since(started).Milliseconds())
	return &ExportCreateJobReply{JobID: jobID, Status: ExportJobStatusQueued}, nil
}

// GetJob 是 GET /v1/core/export/job?id= 的查询：仅发起人可见，不存在/非本人/已过期统一 404。
func (s *ExportService) GetJob(ctx context.Context, jobID string) (*ExportJobView, error) {
	sess, err := s.exportSession(ctx)
	if err != nil {
		return nil, err
	}
	job, err := s.getOwnedJob(ctx, sess.UserID, jobID)
	if err != nil {
		return nil, err
	}
	view := exportJobView(job)
	return &view, nil
}

// ListJobs 是 GET /v1/core/export/jobs?limit=20 的「我的导出」列表（24h 内，倒序）。
func (s *ExportService) ListJobs(ctx context.Context, limit int64) (*ExportJobList, error) {
	sess, err := s.exportSession(ctx)
	if err != nil {
		return nil, err
	}
	if s.jobs == nil {
		return nil, exportUnavailable()
	}
	if limit < 0 || limit > ExportJobListLimitMax {
		return nil, exportInvalidParam(fmt.Sprintf("limit 只能是 1~%d", ExportJobListLimitMax))
	}
	if limit == 0 {
		limit = ExportJobListLimitDefault
	}
	jobs, err := s.jobs.ListByUser(ctx, sess.UserID, int(limit))
	if err != nil {
		return nil, s.exportMappedError("查询导出任务失败", "ExportService.ListJobs", err)
	}
	list := make([]ExportJobView, 0, len(jobs))
	for _, job := range jobs {
		if job == nil {
			continue
		}
		list = append(list, exportJobView(job))
	}
	return &ExportJobList{List: list, Total: len(list)}, nil
}

// OpenJobFile 是 GET /v1/core/export/job/file?id= 的下载：仅发起人，任务未完成 409，
// 文件缺失/已过期/非本人统一 404（不泄露「任务存在但不属于你」）。
func (s *ExportService) OpenJobFile(ctx context.Context, jobID string) (*ExportDownload, error) {
	sess, err := s.exportSession(ctx)
	if err != nil {
		return nil, err
	}
	job, err := s.getOwnedJob(ctx, sess.UserID, jobID)
	if err != nil {
		return nil, err
	}
	if job.Status != ExportJobStatusSuccess {
		return nil, exportConflict("文件还没生成好，请稍后再试")
	}
	handle, err := s.jobs.OpenFile(jobID)
	if err != nil {
		if errors.Is(err, ErrExportFileNotFound) {
			return nil, exportNotFound(exportFileGoneMessage)
		}
		return nil, s.exportMappedError("打开导出文件失败", "ExportService.OpenJobFile", err)
	}
	createdAt := time.Unix(job.CreatedAt, 0)
	fileName := job.FileName
	if strings.TrimSpace(fileName) == "" {
		fileName, _ = buildAsyncZipFilename(job.Scope, job.TargetName, job.TargetID, createdAt)
	}
	return &ExportDownload{
		File:          handle.File,
		Filename:      fileName,
		ASCIIFilename: buildAsyncZipASCIIFilename(job.Scope, job.TargetID, createdAt),
		Size:          handle.Size,
		ModTime:       handle.ModTime,
	}, nil
}

// exportSession 读取登录会话（401 兜底单测直调）。
func (s *ExportService) exportSession(ctx context.Context) (*auth.Session, error) {
	sess, err := auth.FromContext(ctx)
	if err != nil || sess == nil {
		return nil, exportUnauthorized()
	}
	return sess, nil
}

// getOwnedJob 读取任务并校验归属/过期；任何不满足都返回统一 404 文案。
func (s *ExportService) getOwnedJob(ctx context.Context, operatorID int64, jobID string) (*ExportJob, error) {
	if s == nil || s.jobs == nil {
		return nil, exportUnavailable()
	}
	if !event.IsExportJobID(jobID) {
		return nil, exportNotFound(exportFileGoneMessage)
	}
	job, err := s.jobs.Get(ctx, jobID)
	if err != nil {
		return nil, s.exportMappedError("读取导出任务失败", "ExportService.getOwnedJob", err)
	}
	if job == nil || job.OperatorID != operatorID {
		return nil, exportNotFound(exportFileGoneMessage)
	}
	if job.ExpiresAt > 0 && s.now().Unix() > job.ExpiresAt {
		return nil, exportNotFound(exportFileGoneMessage)
	}
	return job, nil
}

// normalizeCreateJobQuery 归一化异步创建参数（复用同步接口的白名单/时间/格式校验），
// 并强制 scope ∈ {class, team}、targetId 为正整数。
func normalizeCreateJobQuery(req *ExportCreateJobRequest, now time.Time) (*ExportQuery, error) {
	if req == nil {
		return nil, exportInvalidParam("请求不能为空")
	}
	// 先判断 scope，再复用同步参数校验：避免 scope=user 时先报「缺 userId」这种不贴切的错误。
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope != ExportScopeClass && scope != ExportScopeTeam {
		return nil, exportInvalidParam("异步导出 scope 只能是 class / team；本人/指定学生请使用同步接口")
	}
	query, err := normalizeExportQuery(&ExportRecordsRequest{
		Scope:        req.Scope,
		From:         req.From,
		To:           req.To,
		PlatformsCSV: strings.Join(req.Platforms, ","),
		OnlyAc:       req.OnlyAc,
		Format:       req.Format,
	}, now)
	if err != nil {
		return nil, err
	}
	if req.TargetID <= 0 {
		return nil, exportInvalidParam("targetId 必须为正整数")
	}
	query.TargetID = req.TargetID
	return query, nil
}

// exportJobView 把任务快照映射为对外 JSON（时间统一 unix 秒，03 §6.3）。
func exportJobView(job *ExportJob) ExportJobView {
	return ExportJobView{
		JobID:        job.JobID,
		Scope:        job.Scope,
		TargetID:     job.TargetID,
		TargetName:   job.TargetName,
		Format:       job.Format,
		Status:       job.Status,
		Rows:         job.Rows,
		Students:     job.Students,
		Bytes:        job.Bytes,
		CreatedAt:    job.CreatedAt,
		FinishedAt:   job.FinishedAt,
		ExpiresAt:    job.ExpiresAt,
		ErrorCode:    job.ErrorCode,
		ErrorMessage: job.ErrorMessage,
	}
}

// ---------------------------------------------------------------- 异步导出：worker

// RunExportJob 是 asynq export:job 的 worker 入口（03 §7.8）：
// 幂等（success+文件存在直接返回）→ running → 重新解析成员/重算行数（排队期变化）→
// Deflate ZIP 逐成员写入 → success + 审计。
// 失败语义（P2-1/2）：非终态保持 running、不写失败审计、不清 active；终态才 Fail+失败审计+ClearActive。
func (s *ExportService) RunExportJob(ctx context.Context, payload event.ExportJobPayload) error {
	if s == nil || s.jobs == nil || s.reader == nil || s.org == nil {
		log.Errorf("export job: 服务依赖缺失，丢弃任务 jobId=%s", payload.JobID)
		return nil
	}
	started := time.Now()
	// retryCount 是 asynq 当前投递已重试次数；MaxRetry=1 时 0=首次投递、1=最后一次重试。
	retryCount := s.retryCount(ctx)
	terminalAttempt := retryCount >= event.ExportJobMaxRetry
	job, err := s.jobs.Get(ctx, payload.JobID)
	if err != nil {
		return fmt.Errorf("export job %s: 读取任务失败: %w", payload.JobID, err)
	}
	if job == nil {
		log.Infof("export job %s: 任务已过期/不存在，跳过本次投递", payload.JobID)
		return nil
	}
	// 幂等：asynq 至少一次投递，已成功且文件仍在时直接返回。
	if job.Status == ExportJobStatusSuccess && s.jobs.FileExists(job.JobID) {
		log.Infof("export job %s: 已成功且文件存在，跳过重复投递", payload.JobID)
		return nil
	}
	now := s.now()
	if job.Status == ExportJobStatusRunning && job.StartedAt > 0 &&
		now.Unix()-job.StartedAt < int64(exportJobRunningStale/time.Second) {
		// P1-B：asynq ShutdownTimeout 超时后 requeue 不递增 Retried（processor.go 只 LREM/RPUSH），
		// 重启/重投后首次投递 retryCount 仍为 0；此时直接 return nil 会让任务永久卡 running。
		// 返回可重试 error，让 asynq 计一次重试后再投递；下一次 retryCount>0 才继续执行。
		if retryCount == 0 {
			log.Warnf("export job %s: 上一次执行被中断（requeued），返回错误让 asynq 计一次重试", payload.JobID)
			return fmt.Errorf("export job %s: 上一次执行被中断，等待 asynq 重试", payload.JobID)
		}
		log.Infof("export job %s: 继续执行被中断的任务（retryCount=%d）", payload.JobID, retryCount)
	}
	if err := s.jobs.UpdateRunning(ctx, job, now.Unix()); err != nil {
		return fmt.Errorf("export job %s: 更新 running 状态失败: %w", payload.JobID, err)
	}
	// 重新解析成员 + 重新 count：成员可能在排队期间变化（03 §7.8 第 3 步）。
	targetName, members, err := s.resolveScopeMembers(ctx, payload.Scope, payload.TargetID)
	if err != nil {
		if exportErr, ok := err.(*ExportError); ok && exportErr.HTTPStatus < 500 {
			s.failExportJob(ctx, job, exportJobErrorCode(exportErr), exportErr.Message, started, retryCount)
			return nil
		}
		return s.handleTransientJobFailure(ctx, job, "internal", "获取导出成员失败", err, started, retryCount, terminalAttempt)
	}
	if strings.TrimSpace(job.TargetName) == "" {
		job.TargetName = targetName
	}
	filter := dal.ExportFilter{
		From:      time.Unix(payload.From, 0),
		To:        time.Unix(payload.To, 0),
		Platforms: payload.Platforms,
		OnlyAc:    payload.OnlyAc,
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		memberIDs = append(memberIDs, member.UserID)
	}
	counts, err := s.reader.CountSubmitLogsByUser(ctx, memberIDs, filter)
	if err != nil {
		return s.handleTransientJobFailure(ctx, job, "internal", "统计导出行数失败", err, started, retryCount, terminalAttempt)
	}
	var totalRows int64
	for _, row := range counts {
		totalRows += row.Count
	}
	if s.limits.MaxRows > 0 && totalRows > int64(s.limits.MaxRows) {
		log.Warnf("export job rejected at worker: jobId=%s rows=%d students=%d limit=%d reason=too_large",
			job.JobID, totalRows, len(members), s.limits.MaxRows)
		s.failExportJob(ctx, job, "too_large", fmt.Sprintf(
			"本次导出 %d 行 / %d 人，超过单次上限 %d 行", totalRows, len(members), s.limits.MaxRows), started, retryCount)
		return nil
	}
	rows, students, bytes, err := s.writeAsyncZip(ctx, job, payload.Format, members, filter)
	if err != nil {
		errorCode := "internal"
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			errorCode = "timeout"
		}
		return s.handleTransientJobFailure(ctx, job, errorCode, "生成导出文件失败", err, started, retryCount, terminalAttempt)
	}
	job.Rows = rows
	job.Students = students
	job.Bytes = bytes
	job.FinishedAt = s.now().Unix()
	job.ExpiresAt = s.now().Add(ExportJobTTL).Unix()
	if err := s.jobs.Finish(ctx, job); err != nil {
		// Finish 写失败属于瞬态：保持 running 并把错误交给 asynq 重试（下一次 retryCount>0 会继续执行）。
		return fmt.Errorf("export job %s: 更新 success 状态失败: %w", payload.JobID, err)
	}
	s.recordExportJobAudit(ctx, job, rows, students, bytes, started, retryCount, true)
	_ = s.jobs.ClearActive(ctx, job.OperatorID, job.JobID)
	log.Infof("export job success: jobId=%s scope=%s targetId=%d format=%s rows=%d students=%d bytes=%d retryCount=%d durationMs=%d",
		job.JobID, job.Scope, job.TargetID, job.Format, rows, students, bytes, retryCount, time.Since(started).Milliseconds())
	return nil
}

// handleTransientJobFailure 处理可重试失败（P2-1/2）：
//   - 非终态 attempt：保持 running、不写失败审计、不清 active，返回 error 交给 asynq 重试；
//   - 终态 attempt（retryCount >= ExportJobMaxRetry）：落 failed + 写失败审计 + 释放 active，返回 nil。
func (s *ExportService) handleTransientJobFailure(ctx context.Context, job *ExportJob, errorCode, errorMessage string, cause error, started time.Time, retryCount int, terminalAttempt bool) error {
	if terminalAttempt {
		s.failExportJob(ctx, job, errorCode, errorMessage, started, retryCount)
		return nil
	}
	log.Warnf("export job transient failure: jobId=%s attempt=%d retryCount=%d errorCode=%s error=%v",
		job.JobID, retryCount+1, retryCount, errorCode, cause)
	return fmt.Errorf("export job %s: %s（等待 asynq 重试）: %w", job.JobID, errorMessage, cause)
}

// writeAsyncZip 逐成员查询流水并写入 Deflate ZIP（03 §7.8 第 4 步）：
// 零记录学生也写 BOM+表头文件；每 500 行检查一次 ctx 是否取消/超时。
func (s *ExportService) writeAsyncZip(ctx context.Context, job *ExportJob, format string, members []ExportMember, filter dal.ExportFilter) (rows int64, students int, bytes int64, err error) {
	usedNames := make(map[string]struct{}, len(members))
	bytes, err = s.jobs.WriteZip(job.JobID, func(w io.Writer) error {
		zipWriter := zip.NewWriter(w)
		for i := range members {
			member := members[i]
			entryName := uniqueExportEntryName(buildExportFilename(member, format), usedNames, member.UserID, format)
			entry, createErr := zipWriter.Create(entryName)
			if createErr != nil {
				return createErr
			}
			tableWriter, writerErr := newExportTableWriter(entry, format)
			if writerErr != nil {
				return writerErr
			}
			memberFilter := filter
			memberFilter.UserID = member.UserID
			logRows, queryErr := s.reader.ListSubmitLogs(ctx, memberFilter)
			if queryErr != nil {
				return queryErr
			}
			for j := range logRows {
				if writeErr := tableWriter.writeSubmitLog(logRows[j]); writeErr != nil {
					return writeErr
				}
				rows++
				if rows%500 == 0 {
					if ctxErr := ctx.Err(); ctxErr != nil {
						return ctxErr
					}
				}
			}
			if closeErr := tableWriter.close(); closeErr != nil {
				return closeErr
			}
			students++
		}
		return zipWriter.Close()
	})
	return rows, students, bytes, err
}

// failExportJob 把任务落 failed 终态并写失败审计 + 释放 active 闸门。
// P2-1/2：只在终态调用（业务不可重试错误，或 retryCount >= ExportJobMaxRetry）；
// 非终态失败由 handleTransientJobFailure 保持 running、不写失败审计、不清闸门。
func (s *ExportService) failExportJob(ctx context.Context, job *ExportJob, errorCode, errorMessage string, started time.Time, retryCount int) {
	job.ErrorCode = errorCode
	job.ErrorMessage = errorMessage
	job.FinishedAt = s.now().Unix()
	if err := s.jobs.Fail(ctx, job); err != nil {
		log.Errorf("export job %s: 更新 failed 状态失败: %v", job.JobID, err)
	}
	s.recordExportJobAudit(ctx, job, 0, 0, 0, started, retryCount, false)
	_ = s.jobs.ClearActive(ctx, job.OperatorID, job.JobID)
	log.Warnf("export job failed(final): jobId=%s scope=%s targetId=%d errorCode=%s errorMessage=%s retryCount=%d durationMs=%d",
		job.JobID, job.Scope, job.TargetID, errorCode, errorMessage, retryCount, time.Since(started).Milliseconds())
}

// recordExportJobAudit 写异步任务审计（export.job）：成功/失败各一条，
// detail 在同步字段基础上追加 jobId/mode/retryCount（03 §5.4）。
func (s *ExportService) recordExportJobAudit(ctx context.Context, job *ExportJob, rows int64, students int, bytes int64, started time.Time, retryCount int, success bool) {
	if s == nil || s.db == nil || job == nil {
		return
	}
	// worker 上下文没有登录态：按任务快照重建操作者身份，保证审计 operator_id/role 正确。
	auditCtx := auth.WithSession(ctx, &auth.Session{UserID: job.OperatorID, RoleID: job.OperatorRole})
	detail := map[string]any{
		"scope":      job.Scope,
		"targetId":   job.TargetID,
		"format":     job.Format,
		"rows":       rows,
		"students":   students,
		"bytes":      bytes,
		"durationMs": time.Since(started).Milliseconds(),
		"jobId":      job.JobID,
		"mode":       "async",
		"retryCount": retryCount,
		"attempt":    retryCount + 1,
	}
	if !success {
		detail["rows"] = 0
		detail["students"] = 0
		detail["bytes"] = 0
		detail["errorCode"] = job.ErrorCode
		detail["errorMessage"] = job.ErrorMessage
	}
	recordCoreOperation(auditCtx, s.db, exportActionJob, job.Scope, job.TargetID, detail)
}

// retryCount 返回当前投递已被 asynq 重试的次数（测试可替换 retryCountFn）。
func (s *ExportService) retryCount(ctx context.Context) int {
	if s == nil || s.retryCountFn == nil {
		return exportRetryCount(ctx)
	}
	return s.retryCountFn(ctx)
}

// exportRetryCount 返回当前投递已被 asynq 重试的次数；非 asynq 上下文（单测直调）视为 0。
func exportRetryCount(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	n, ok := asynq.GetRetryCount(ctx)
	if !ok {
		return 0
	}
	return n
}

// exportJobErrorCode 把业务 4xx 映射为任务 errorCode（设计示例：too_large / not_found / internal）。
func exportJobErrorCode(err error) string {
	var exportErr *ExportError
	if !errors.As(err, &exportErr) || exportErr == nil {
		return "internal"
	}
	switch exportErr.HTTPStatus {
	case 404:
		return "not_found"
	case 413:
		return "too_large"
	case 400:
		return "invalid_request"
	default:
		return "internal"
	}
}
