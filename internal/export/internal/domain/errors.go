package domain

import (
	"time"

	"jufe-algo/internal/platform/problem"
)

// Boundary errors are constructors, not shared values: *problem.Error is
// mutable (WithStatus/WithMetadata) and a package-level pointer would let one
// call site corrupt every other caller.
const notFoundDetail = "导出任务不存在。"

// ErrNotFound hides both "missing" and "not yours" (no existence leak).
func ErrNotFound() *problem.Error { return problem.ErrNotFound(notFoundDetail) }

// ErrNotReady is the 409 download precondition (job still running or failed).
func ErrNotReady() *problem.Error {
	return problem.New(problem.FailedPrecondition, "导出尚未完成，请稍后重试。")
}

// ErrExpired is the 410 for a file past its 24h window or already cleaned up.
func ErrExpired() *problem.Error {
	return problem.New(problem.Gone, "导出文件已过期或已被清理，请重新创建导出。")
}

// ErrTargetIDRequired is the 422 for a non-USER target without target_id.
func ErrTargetIDRequired() *problem.Error {
	return problem.ErrUnprocessable("该目标类型必须提供 target_id。")
}

// ErrTargetUnavailable is the explicit 422 for TEAM/TASK until W4 readers land.
func ErrTargetUnavailable() *problem.Error {
	return problem.ErrUnprocessable("该导出目标类型暂不可用，请稍后再试。")
}

// ErrEmptyScope is the 422 for a target with no members or an empty platform set.
func ErrEmptyScope() *problem.Error {
	return problem.ErrUnprocessable("导出范围为空，请重新选择。")
}

// ErrRangeInvalid is the 422 for from_at >= to_at.
func ErrRangeInvalid() *problem.Error {
	return problem.ErrUnprocessable("时间范围不合法：from_at 必须早于 to_at。")
}

// ErrTooLarge is the synchronous 422 for over-limit create requests; the worker
// records the same condition as FAILED error_code=TOO_LARGE.
func ErrTooLarge() *problem.Error {
	return problem.New(problem.Unprocessable, "导出范围超出上限（最多 300 人、200000 行）。")
}

// ErrRateLimit is the 429; Retry-After is carried in problem metadata so the
// HTTP boundary can set the header without importing the app layer.
func ErrRateLimit(retryAfter time.Duration) *problem.Error {
	seconds := int(retryAfter.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	return problem.New(problem.RateLimited, "导出过于频繁（每小时最多 10 次），请稍后再试。").
		WithMetadata(map[string]any{"retry_after_seconds": seconds})
}
