package service

// 「历史做题记录导出」服务层（03 §5/§6.2；PR1 只实现同步单人导出）。
//
// 职责：参数归一化（export_params.go）→ 鉴权（export_members.go）→ 限流（export_limiter.go）
// → 行数预检 → 查 submit_logs（dal/export.go）→ 生成 CSV/TXT（export_writer.go）→ 写审计。
//
// 红线：
//   - 先鉴权、后查库（403/404 不泄露目标是否存在）；
//   - 拒绝必须发生在写第一字节之前（同步接口先 count 预检再生成）；
//   - 只导 submit_logs 真实流水，不补假行；不 JOIN users（走 contracts.OrgBridge）；
//   - 审计 detail 只记行为与汇总（行数/人数/字节/耗时），不记文件内容；
//   - 对外错误只给中文提示，原始 DB 错误只进日志（SEC-17）。

import (
	"context"
	"fmt"
	"time"

	"jufe-algo/app/common/contracts"
	"jufe-algo/app/common/utils/auth"
	"jufe-algo/app/core_data/internal/data"
	"jufe-algo/app/core_data/internal/data/dal"
	"jufe-algo/app/core_data/internal/data/model"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
)

// 导出审计 action（03 §5.4）；PR2 的异步任务用 export.job。
const (
	exportActionRecords = "export.records"
)

// ExportLimits 是导出上限与限流参数（可注入：测试用 3 行上限验证 413，05 §1 第 8 轮）。
type ExportLimits struct {
	MaxRows         int // 单个导出包行数上限
	MaxStudents     int // 班级/队伍人数上限
	SyncPerMinute   int // 同步导出每用户每分钟次数
	SyncMaxInFlight int // 同步导出全局并发
}

// DefaultExportLimits 返回 05 §2 定稿的生产参数。
func DefaultExportLimits() ExportLimits {
	return ExportLimits{
		MaxRows:         ExportRowsCapDefault,
		MaxStudents:     ExportStudentsCapDefault,
		SyncPerMinute:   ExportSyncPerMinuteDefault,
		SyncMaxInFlight: ExportSyncInFlightDefault,
	}
}

// exportSubmitLogReader 抽象同步导出需要的只读流水查询（生产实现是 dal.ExportDal，单测注入 fake）。
type exportSubmitLogReader interface {
	ListSubmitLogs(ctx context.Context, filter dal.ExportFilter) ([]model.SubmitLog, error)
	CountSubmitLogs(ctx context.Context, filter dal.ExportFilter) (int64, error)
}

// ExportService 是做题记录导出服务（HTTP 手写 handler 直接调用）。
type ExportService struct {
	db      *gorm.DB
	reader  exportSubmitLogReader
	org     contracts.OrgBridge
	limits  ExportLimits
	limiter *exportLimiter
	now     func() time.Time
}

// NewExportService 构造导出服务；org 由 cmd/server 在 user 模块就绪后注入（延迟绑定的 contracts.UserBridge）。
func NewExportService(d *data.Data, org contracts.OrgBridge) *ExportService {
	return newExportService(d, org, DefaultExportLimits(), time.Now, nil)
}

// newExportService 是内部构造函数：允许测试注入上限、时钟与流水读取器。
func newExportService(d *data.Data, org contracts.OrgBridge, limits ExportLimits, clock func() time.Time, reader exportSubmitLogReader) *ExportService {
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
	service := &ExportService{
		org:     org,
		limits:  limits,
		limiter: newExportLimiter(limits.SyncPerMinute, limits.SyncMaxInFlight),
		now:     clock,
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

// exportMappedError 把内部错误映射为对外安全错误：4xx 原样返回，其余只记日志并返回 500。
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
