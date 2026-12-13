package app

// 抓取失败的脱敏分类（08 §2.7-5）。
//
// 硬约束：**error_code 是稳定的机器码，error_message 是固定中文提示**。fetcher 的
// error 文本只用于分类，绝不原样落库——上游响应体、重定向地址、用户名都可能出现在
// 错误里，写进 oj.sync_jobs.error_message 就等于把外部内容存进了自家数据库。
//
// 唯一例外是 fetch.InvalidHandleError：它的 Hint 是本仓编译期常量（不含上游内容或
// 用户名），已经是一句面向用户的处置指引，直接作为 error_message 使用。

import (
	"context"
	"errors"
	"strings"

	"jufe-algo/internal/oji/internal/fetch"
)

// 作业 error_code 枚举（oj.sync_jobs.error_code，长度<=64）。
const (
	// CodeFetcherUnavailable: 该平台的服务端 fetcher 还没接入（NowCoder/LeetCode 在途）。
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
	// CodeFetchForbidden: 平台 403 / 拒绝访问（含 Cloudflare 拦截）。
	CodeFetchForbidden = "FETCH_FORBIDDEN"
	// CodeFetchRateLimited: 限流（429 / Codeforces "Call limit exceeded"）。
	CodeFetchRateLimited = "FETCH_RATE_LIMITED"
	// CodeFetchHandleMissing: 平台账号不存在（用户名写错/改名）。
	CodeFetchHandleMissing = "FETCH_HANDLE_NOT_FOUND"
	// CodeFetchHandleInvalid: 存量脏绑定，账号格式不符合平台要求（例如牛客昵称
	// 绑定）：重试不会恢复，必须解绑后按平台规范重新绑定。
	CodeFetchHandleInvalid = "FETCH_HANDLE_INVALID"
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

// classifyFetchError maps one fetcher error onto a sanitized code + hint.
func classifyFetchError(err error) (string, string) {
	if err == nil {
		return CodeFetchFailed, "抓取失败，已保留旧数据。"
	}
	// Typed refusal from the fetcher: the stored handle can never be fetched, and
	// the hint already tells the user how to fix the binding.
	var invalidHandle *fetch.InvalidHandleError
	if errors.As(err, &invalidHandle) && invalidHandle.Hint != "" {
		return CodeFetchHandleInvalid, invalidHandle.Hint
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return CodeFetchTimeout, "抓取平台数据超时，已保留旧数据，稍后重试。"
	}
	text := strings.ToLower(err.Error())
	switch {
	case containsAny(text, "http 403", "http 401", "forbidden", "unauthorized", "cloudflare"):
		return CodeFetchForbidden, "平台拒绝服务端访问，已保留旧数据。"
	case containsAny(text, "http 429", "call limit exceeded", "rate limit", "too many requests"):
		return CodeFetchRateLimited, "平台限流，已保留旧数据，稍后重试。"
	case containsAny(text, "http 404", "not found", "handle not found"):
		return CodeFetchHandleMissing, "平台账号不存在或已改名，请检查绑定用户名。"
	case containsAny(text, "decode", "parse", "unmarshal", "unexpected end of json"):
		return CodeFetchParseFailed, "平台响应解析失败，已保留旧数据。"
	default:
		return CodeFetchFailed, "抓取失败，已保留旧数据。"
	}
}

// containsAny reports whether text contains one of the needles.
func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
