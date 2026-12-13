package app

// 抓取失败的脱敏分类（08 §2.7-5）。
//
// 硬约束：**error_code 是稳定的机器码，error_message 是固定中文提示**。fetcher 的
// error 文本只用于日志，绝不原样落库——上游响应体、重定向地址、用户名都可能出现在
// 错误里，写进 oj.sync_jobs.error_message 就等于把外部内容存进了自家数据库。
//
// 分类依据是 fetch.FailureKind（结构化信号），不是错误文案：力扣「用户不存在」
// （GraphQL errors[0]=user does not exist）与「风控半响应」（200 + profile null +
// errors 空）都会出现 "not found" 之类的词，按子串分类必然误判。
//
// 唯一例外是 fetch.InvalidHandleError：它的 Hint 是本仓编译期常量（不含上游内容或
// 用户名），已经是一句面向用户的处置指引，直接作为 error_message 使用。

import (
	"context"
	"errors"

	"jufe-algo/internal/oji/internal/fetch"
)

// 作业 error_code 枚举（oj.sync_jobs.error_code，长度<=64）。
const (
	// CodeFetcherUnavailable: 该平台的服务端 fetcher 还没接入。
	CodeFetcherUnavailable = "FETCHER_UNAVAILABLE"
	// CodeSyncModePlugin: 插件平台（洛谷/QOJ）不能走服务端抓取（08 §2.6-4）。
	CodeSyncModePlugin = "SYNC_MODE_PLUGIN"
	// CodeAccountUnbound: 抓取期间绑定被解绑（sync_states 随绑定级联删除）。
	CodeAccountUnbound = "ACCOUNT_UNBOUND"
	// CodeBindingChanged: 抓取期间换绑（binding_version 变化），按断点守卫中止。
	CodeBindingChanged = "BINDING_CHANGED"
	// CodeJobStateChanged: 作业已被过期清理或另一个消费者推进，本轮结果作废。
	CodeJobStateChanged = "SYNC_JOB_STATE_CHANGED"
	// CodeFetchTimeout: 平台请求超时/被取消。
	CodeFetchTimeout = "FETCH_TIMEOUT"
	// CodeFetchForbidden: 平台 401/403、登录/权限页（含 Cloudflare 拦截）。
	CodeFetchForbidden = "FETCH_FORBIDDEN"
	// CodeFetchRateLimited: 限流（429 / Codeforces "Call limit exceeded"）。
	CodeFetchRateLimited = "FETCH_RATE_LIMITED"
	// CodeFetchHandleMissing: 平台账号不存在（用户名写错/改名）。重试不会自愈。
	CodeFetchHandleMissing = "FETCH_HANDLE_NOT_FOUND"
	// CodeFetchHandleInvalid: 存量脏绑定，账号格式不符合平台要求（例如牛客昵称
	// 绑定）：重试不会恢复，必须解绑后按平台规范重新绑定。
	CodeFetchHandleInvalid = "FETCH_HANDLE_INVALID"
	// CodeFetchDataUnavailable: 平台能连上但暂时给不了数据——力扣风控半响应
	// （200 + profile null + errors 空）、降级页、5xx。平台侧问题，退避重试即可。
	CodeFetchDataUnavailable = "FETCH_DATA_UNAVAILABLE"
	// CodeFetchNetwork: 网络层失败（DNS/连接/读写），属于临时故障。
	CodeFetchNetwork = "FETCH_NETWORK"
	// CodeFetchParseFailed: 响应解析失败（页面改版/返回异常页）。
	CodeFetchParseFailed = "FETCH_PARSE_FAILED"
	// CodeFetchFailed: 其余外部失败。
	CodeFetchFailed = "FETCH_FAILED"
	// CodeSourceStale: 上游数据源停更（08 §2.7-8）。本轮不抓取、不写成功时间：
	// 镜像停更时抓取照样 200 + 空页，不拦就会把「抓到 0 条」记成一次成功同步。
	CodeSourceStale = "SOURCE_STALE"
)

// sourceStaleMessage 是停更时的固定中文提示（用户绑定页与作业详情直接展示）。
const sourceStaleMessage = "上游数据源已停更，本轮不同步（旧数据已保留）。"

// 抓取失败的固定中文提示（用户绑定页与作业详情直接展示）。
const (
	fetchTimeoutMessage       = "抓取平台数据超时，已保留旧数据，稍后重试。"
	fetchForbiddenMessage     = "平台拒绝服务端访问（可能需要重新绑定或先在平台登录），已保留旧数据。"
	fetchRateLimitedMessage   = "平台限流，已保留旧数据，稍后重试。"
	fetchHandleMissingMessage = "平台账号不存在或已改名，请检查绑定用户名。"
	fetchHandleInvalidMessage = "绑定的账号格式不符合平台要求，请解绑后按平台规范重新绑定。"
	fetchUnavailableMessage   = "平台暂时给不了数据（风控/降级响应），已保留旧数据，稍后重试。"
	fetchNetworkMessage       = "网络异常，暂时连不上平台，已保留旧数据，稍后重试。"
	fetchParseMessage         = "平台响应解析失败，已保留旧数据。"
	fetchGenericMessage       = "抓取失败，已保留旧数据。"
)

// classifyFetchError maps one fetcher error onto a sanitized code + hint.
func classifyFetchError(err error) (string, string) {
	if err == nil {
		return CodeFetchFailed, fetchGenericMessage
	}
	// Typed refusal from the fetcher: the stored handle can never be fetched, and
	// the hint already tells the user how to fix the binding.
	var invalidHandle *fetch.InvalidHandleError
	if errors.As(err, &invalidHandle) {
		if invalidHandle.Hint != "" {
			return CodeFetchHandleInvalid, invalidHandle.Hint
		}
		return CodeFetchHandleInvalid, fetchHandleInvalidMessage
	}
	// Timeouts must win over a wrapping TRANSPORT/DATA_UNAVAILABLE kind: a deadline
	// is the actionable fact for the user.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return CodeFetchTimeout, fetchTimeoutMessage
	}
	var failure *fetch.FetchError
	if !errors.As(err, &failure) {
		return CodeFetchFailed, fetchGenericMessage
	}
	switch failure.Kind() {
	case fetch.FailureHandleMissing:
		return CodeFetchHandleMissing, fetchHandleMissingMessage
	case fetch.FailureForbidden:
		return CodeFetchForbidden, fetchForbiddenMessage
	case fetch.FailureRateLimited:
		return CodeFetchRateLimited, fetchRateLimitedMessage
	case fetch.FailureDataUnavailable:
		return CodeFetchDataUnavailable, fetchUnavailableMessage
	case fetch.FailureTransport:
		return CodeFetchNetwork, fetchNetworkMessage
	case fetch.FailureParse:
		return CodeFetchParseFailed, fetchParseMessage
	default:
		return CodeFetchFailed, fetchGenericMessage
	}
}

// permanentFetchCode reports whether the failure can never heal on its own, so the
// scheduled scan must stop retrying it until the user rebinds.
func permanentFetchCode(code string) bool {
	return code == CodeFetchHandleMissing || code == CodeFetchHandleInvalid
}
