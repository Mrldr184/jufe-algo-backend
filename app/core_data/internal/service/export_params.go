package service

// 「历史做题记录导出」参数归一化与错误码（03 §2.3/§6.4/§6.5）。
//
// 设计约定：handler 只做 parseQueryInt64 与调 service，默认值/白名单/时间校验全部在这里，
// 保证同步接口（本 PR）与异步接口（PR2）用同一套口径。

import (
	"fmt"
	"strings"
	"time"

	"jufe-algo/app/core_data/internal/problem"
)

// 导出范围（03 §5.1）：self=本人 / user=staff 指定学生 / class=班级 / team=队伍。
const (
	ExportScopeSelf  = "self"
	ExportScopeUser  = "user"
	ExportScopeClass = "class"
	ExportScopeTeam  = "team"
)

// 导出格式（03 §3.4）：csv=逗号分隔 / txt=Tab 分隔（TSV），两者都带 UTF-8 BOM。
const (
	ExportFormatCSV = "csv"
	ExportFormatTXT = "txt"
)

const (
	// ExportRowsCapDefault 是单个导出包（单人=单文件）的行数上限（05 §2）。
	ExportRowsCapDefault = 200000
	// ExportStudentsCapDefault 是班级/队伍导出包的人数上限（05 §2）。
	ExportStudentsCapDefault = 300
	// ExportSyncPerMinuteDefault 是同步导出每用户每分钟上限（代码常量，05 §1 第 7 轮）。
	ExportSyncPerMinuteDefault = 6
	// ExportSyncInFlightDefault 是同步导出全局同时执行上限。
	ExportSyncInFlightDefault = 2
	// ExportAsyncPerHourDefault 是异步导出创建频率上限（每用户每小时；05 §2）。
	ExportAsyncPerHourDefault = 10
	// ExportJobListLimitDefault 是「我的导出」缺省条数（03 §6.3）。
	ExportJobListLimitDefault = 20
	// ExportJobListLimitMax 是「我的导出」单次最大条数。
	ExportJobListLimitMax = 50
	// exportFutureTolerance 允许 to 比服务器时间最多超前 60 秒（客户端时钟误差；03 §2.3）。
	exportFutureTolerance = 60 * time.Second
)

// 导出错误码（03 §6.5）；JSON body 统一 {code,message}。
const (
	ExportCodeInvalidParam int64 = 40001
	ExportCodeForbidden    int64 = 40301
	ExportCodeNotFound     int64 = 40401
	ExportCodeConflict     int64 = 40901
	ExportCodeTooLarge     int64 = 41301
	ExportCodeRateLimited  int64 = 42901
	ExportCodeInternal     int64 = 50000
)

// ExportError 是导出接口的业务错误。
//
// 用独立类型而不是 kerrors：03 §6.5 的 code 是 40001/40301… 而非 HTTP 状态码，
// HTTP 层按 HTTPStatus 写状态码、按 Code/Message 写 JSON body（429 额外写 Retry-After）。
type ExportError struct {
	HTTPStatus int
	Code       int64
	Message    string
	RetryAfter int // 仅 429 使用，单位秒
}

// Error 实现 error 接口。
func (e *ExportError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newExportError(status int, code int64, message string) *ExportError {
	return &ExportError{HTTPStatus: status, Code: code, Message: message}
}

// exportInvalidParam 400：参数非法（导出参数不合法：…）。
func exportInvalidParam(message string) *ExportError {
	return newExportError(400, ExportCodeInvalidParam, "导出参数不合法："+message)
}

// exportForbidden 403。
func exportForbidden(message string) *ExportError {
	return newExportError(403, ExportCodeForbidden, message)
}

// exportNotFound 404。
func exportNotFound(message string) *ExportError {
	return newExportError(404, ExportCodeNotFound, message)
}

// NewExportParamError 供 HTTP 层在请求体解析失败时构造 40001 参数错误（保持业务码契约）。
func NewExportParamError(detail string) *ExportError {
	return exportInvalidParam(detail)
}

// exportConflict 409：已有进行中任务 / 任务未完成就下载。
func exportConflict(message string) *ExportError {
	return newExportError(409, ExportCodeConflict, message)
}

// exportUnavailable 503：EXPORT_ENABLED=false 或导出消费者启动失败，异步接口降级
// （设计错误码表没有 503 专属码，body 沿用 50000，前端按 message 展示）。
func exportUnavailable() *ExportError {
	return newExportError(503, ExportCodeInternal, "导出功能暂不可用，请稍后再试")
}

// exportTooLarge 413：整包行数/人数超上限。
func exportTooLarge(message string) *ExportError {
	return newExportError(413, ExportCodeTooLarge, message)
}

// exportRateLimited 429：频率/并发超限。
func exportRateLimited(message string, retryAfter int) *ExportError {
	err := newExportError(429, ExportCodeRateLimited, message)
	err.RetryAfter = retryAfter
	return err
}

// exportInternal 500：内部错误（原始错误只进日志，不外泄）。
func exportInternal(message string) *ExportError {
	return newExportError(500, ExportCodeInternal, message)
}

// ExportRecordsRequest 是 GET /v1/core/export/records 的原始 query 参数
// （整型由 handler 解析，字符串/布尔原样传入后统一归一化）。
type ExportRecordsRequest struct {
	Scope        string // self / user / class / team；空=self
	UserID       int64
	From         int64  // unix 秒；0=全部历史
	To           int64  // unix 秒；<=0=now
	PlatformsCSV string // 6 平台 CSV；空=全部
	OnlyAc       bool
	Format       string // csv / txt；空=csv
}

// ExportQuery 是归一化后的导出查询条件（同步/异步共用）。
// UserID 仅同步 scope=self/user 使用；TargetID 仅异步 scope=class/team 使用。
type ExportQuery struct {
	Scope     string
	UserID    int64
	TargetID  int64
	From      int64
	To        int64
	Platforms []string
	OnlyAc    bool
	Format    string
}

// exportPlatformWhitelist 是导出允许的平台枚举（与 DB CHECK、后端 problem 包一致；顺序固定）。
var exportPlatformWhitelist = []problem.Platform{
	problem.CodeForces,
	problem.AtCoder,
	problem.NowCoder,
	problem.LuoGu,
	problem.QOJ,
	problem.LeetCode,
}

// normalizeExportQuery 归一化同步导出参数并做全部校验（03 §2.3/§6.2）：
//   - scope 缺省 self，白名单 self/user/class/team（class/team 在同步接口由鉴权阶段拒绝）；
//   - format 缺省 csv，白名单 csv/txt；
//   - from 缺省 0（全部历史）；to 缺省 now；要求 from>=0、to>from、to<=now+60s；
//   - platforms 空=全部；逐个 trim 后必须精确命中 6 平台枚举（大小写/别名一律 400，不静默忽略）。
func normalizeExportQuery(req *ExportRecordsRequest, now time.Time) (*ExportQuery, error) {
	if req == nil {
		return nil, exportInvalidParam("请求不能为空")
	}
	query := &ExportQuery{
		Scope:  strings.ToLower(strings.TrimSpace(req.Scope)),
		UserID: req.UserID,
		From:   req.From,
		To:     req.To,
		OnlyAc: req.OnlyAc,
		Format: strings.ToLower(strings.TrimSpace(req.Format)),
	}
	if query.Scope == "" {
		query.Scope = ExportScopeSelf
	}
	switch query.Scope {
	case ExportScopeSelf, ExportScopeUser, ExportScopeClass, ExportScopeTeam:
	default:
		return nil, exportInvalidParam("scope 只能是 self / user / class / team")
	}
	if query.Format == "" {
		query.Format = ExportFormatCSV
	}
	switch query.Format {
	case ExportFormatCSV, ExportFormatTXT:
	default:
		return nil, exportInvalidParam("format 只能是 csv / txt")
	}
	if query.From < 0 {
		return nil, exportInvalidParam("from 不能为负数")
	}
	if query.To < 0 {
		return nil, exportInvalidParam("to 不能为负数")
	}
	if query.To == 0 {
		query.To = now.Unix()
	}
	if query.To <= query.From {
		return nil, exportInvalidParam("to 必须大于 from")
	}
	if query.To > now.Add(exportFutureTolerance).Unix() {
		return nil, exportInvalidParam("to 不能晚于当前时间 60 秒以上")
	}
	if query.Scope == ExportScopeUser && query.UserID <= 0 {
		return nil, exportInvalidParam("scope=user 时必须指定 userId")
	}
	platforms, err := normalizeExportPlatforms(req.PlatformsCSV)
	if err != nil {
		return nil, err
	}
	query.Platforms = platforms
	return query, nil
}

// normalizeExportPlatforms 解析平台 CSV 白名单：空=全部（nil），去重保序，非法值 400。
func normalizeExportPlatforms(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	seen := make(map[problem.Platform]bool, len(exportPlatformWhitelist))
	result := make([]string, 0, len(exportPlatformWhitelist))
	for _, token := range strings.Split(raw, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		platform, ok := exactExportPlatform(token)
		if !ok {
			return nil, exportInvalidParam(fmt.Sprintf(
				"不支持的平台 %q（可选 CodeForces / AtCoder / NowCoder / LuoGu / QOJ / LeetCode）", token))
		}
		if seen[platform] {
			continue
		}
		seen[platform] = true
		result = append(result, string(platform))
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// exactExportPlatform 精确匹配平台枚举（导出接口不做大小写/别名归一，避免与 DB 取值漂移）。
func exactExportPlatform(token string) (problem.Platform, bool) {
	for _, platform := range exportPlatformWhitelist {
		if token == string(platform) {
			return platform, true
		}
	}
	return "", false
}
