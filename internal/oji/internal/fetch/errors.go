package fetch

// 抓取失败的**结构化**分类（08 §2.7-5）。
//
// 为什么不用错误文本：上游文案会变（"not found" 既可能是「用户不存在」也可能是
// 「资料未公开/风控半响应」），按子串分类会把不可用的平台判定成「绑定错了」。因此
// 每个 fetcher 在失败点返回带 FailureKind 的 *FetchError，worker 只按 kind 映射
// error_code；文本只进日志，绝不参与分类，也绝不落库。
//
// 硬约束：Error() 只拼本仓常量与 kind/平台/HTTP 状态码，不拼上游响应体、URL、
// 用户名——错误文本可能进日志，落库的只有 app 层的固定中文提示。

import (
	"errors"
	"fmt"
	"net/http"
)

// FailureKind 是一个抓取失败的结构化类别。
type FailureKind string

const (
	// FailureHandleMissing: 该绑定在平台侧不存在（用户名写错/改名）。重试不会自愈，
	// 必须由用户换绑，周期扫描应停掉定时重试。
	FailureHandleMissing FailureKind = "HANDLE_MISSING"
	// FailureDataUnavailable: 平台返回了「暂时给不了数据」的响应——风控半响应
	// （200 + 空 profile + 无 GraphQL 错误）、降级页、5xx、超限响应体等。
	FailureDataUnavailable FailureKind = "DATA_UNAVAILABLE"
	// FailureForbidden: 401/403、Cloudflare 拦截、登录/权限页（需登录或重新授权）。
	FailureForbidden FailureKind = "FORBIDDEN"
	// FailureRateLimited: 429 / "Call limit exceeded" 等限流。
	FailureRateLimited FailureKind = "RATE_LIMITED"
	// FailureTransport: DNS/连接/读写失败等网络层错误（临时）。
	FailureTransport FailureKind = "TRANSPORT"
	// FailureParse: 响应可读但解析不了（页面改版、字段缺失、格式不合法）。
	FailureParse FailureKind = "PARSE"
)

// FetchError 是一次已分类的抓取失败。
//
// kind 决定 error_code；platform/status 只用于日志定位；cause 只在日志里展开，
// 永远不会被 app 层写进 oj.sync_jobs.error_message。
type FetchError struct {
	kind     FailureKind
	platform string
	status   int
	cause    error
}

// NewFailure 构造一个已分类的抓取失败。cause 可为 nil（例如 403/login 页）。
func NewFailure(kind FailureKind, platform string, cause error) *FetchError {
	return &FetchError{kind: kind, platform: platform, cause: cause}
}

// NewStatusFailure 按 HTTP 状态码分类：401/403 → FORBIDDEN，429 → RATE_LIMITED，
// 其余（404/5xx/其它 4xx）→ DATA_UNAVAILABLE。404 不映射成「账号不存在」：
// 只有平台自己的契约信号（例如 CodeForces 400 + "User with handle ... not found"）
// 才能判定 handle 不存在。
func NewStatusFailure(platform string, status int, cause error) *FetchError {
	kind := FailureDataUnavailable
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = FailureForbidden
	case http.StatusTooManyRequests:
		kind = FailureRateLimited
	}
	return &FetchError{kind: kind, platform: platform, status: status, cause: cause}
}

// Kind 返回失败类别。
func (e *FetchError) Kind() FailureKind { return e.kind }

// Platform 返回出错平台的规范名。
func (e *FetchError) Platform() string { return e.platform }

// StatusCode 返回触发失败的 HTTP 状态码（0 表示不是 HTTP 状态失败）。
func (e *FetchError) StatusCode() int { return e.status }

// Error 把 kind/平台/状态码拼成一句诊断文本（不含上游内容）。
func (e *FetchError) Error() string {
	message := "fetch: " + e.platform + ": " + string(e.kind)
	if e.status > 0 {
		message += fmt.Sprintf(" (http %d)", e.status)
	}
	if e.cause != nil {
		message += ": " + e.cause.Error()
	}
	return message
}

// Unwrap 暴露底层错误，便于 errors.Is 判断超时/取消。
func (e *FetchError) Unwrap() error { return e.cause }

// FailureKindOf 取出一次失败的结构化类别；false 表示不是已分类的抓取失败。
func FailureKindOf(err error) (FailureKind, bool) {
	var failure *FetchError
	if !errors.As(err, &failure) {
		return "", false
	}
	return failure.kind, true
}
