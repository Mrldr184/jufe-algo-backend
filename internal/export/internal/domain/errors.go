package domain

import (
	"errors"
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

// ErrForbiddenTarget is the contract's 403 for a class the caller may not see
// (missing target and out-of-scope target must be indistinguishable).
func ErrForbiddenTarget() *problem.Error {
	return problem.ErrForbidden("导出目标不存在或无权访问。")
}

// ErrInFlight is the 409 FAILED_PRECONDITION for a second concurrent export.
func ErrInFlight() *problem.Error {
	return problem.New(problem.FailedPrecondition, "已有进行中的导出任务，请等待其完成。")
}

// FailureKind is the stable worker error_code vocabulary (max 64 chars).
type FailureKind string

// Worker failure codes written to export_jobs.error_code.
const (
	FailureTooLarge FailureKind = "TOO_LARGE"
	// FailureTargetUnavailable is the historical fallback: a queued job whose
	// target type this build cannot resolve (pre-TEAM/TASK jobs, unknown kinds).
	FailureTargetUnavailable FailureKind = "UNSUPPORTED_TARGET"
	// FailureTargetGone is a TEAM/TASK target that disappeared or changed state
	// between create and execution (team dissolved, task gone; 08 §2.15-2).
	FailureTargetGone FailureKind = "TARGET_UNAVAILABLE"
	FailureEmptyScope FailureKind = "EMPTY_SCOPE"
	FailureInternal   FailureKind = "INTERNAL"
	// FailureTimeout is the timeout-reclaim code (W5-R10c): a QUEUED/RUNNING job
	// that outlived the 2h execution guard (worker crash / kill) is reclaimed by
	// the hourly sweep. The worker never writes it; the sweep always does.
	FailureTimeout FailureKind = "TIMEOUT"
)

// RuleError wraps a boundary error with the worker's stable classification.
// It unwraps to *problem.Error so the HTTP boundary still maps it once.
type RuleError struct {
	Kind FailureKind
	Err  *problem.Error
}

// Error implements the error interface.
func (e *RuleError) Error() string {
	if e == nil || e.Err == nil {
		return "export: rule error"
	}
	return e.Err.Error()
}

// Unwrap exposes the boundary problem (errors.As reaches it).
func (e *RuleError) Unwrap() error { return e.Err }

func ruleError(kind FailureKind, err *problem.Error) *RuleError {
	return &RuleError{Kind: kind, Err: err}
}

// FailureKindOf maps any worker failure to the stable error_code vocabulary.
func FailureKindOf(err error) FailureKind {
	var rule *RuleError
	if errors.As(err, &rule) && rule.Kind != "" {
		return rule.Kind
	}
	return FailureInternal
}

// ErrTargetUnavailable is the historical fallback for a target kind this build
// cannot resolve (it maps to FAILED error_code=UNSUPPORTED_TARGET).
func ErrTargetUnavailable() error {
	return ruleError(FailureTargetUnavailable, problem.ErrUnprocessable("该导出目标类型暂不可用，请稍后再试。"))
}

// ErrTargetGone is the worker failure for a TEAM/TASK target that no longer
// allows an export at execution time. It is never shown to a client (creation
// hides existence behind 403), so only the stable error_code matters.
func ErrTargetGone() error {
	return ruleError(FailureTargetGone, problem.ErrUnprocessable("导出目标在排队后已不可用。"))
}

// ErrEmptyScope is the 422 for a target with no members or an empty platform set.
func ErrEmptyScope() error {
	return ruleError(FailureEmptyScope, problem.ErrUnprocessable("导出范围为空，请重新选择。"))
}

// ErrRangeInvalid is the 422 for from_at >= to_at.
func ErrRangeInvalid() *problem.Error {
	return problem.ErrUnprocessable("时间范围不合法：from_at 必须早于 to_at。")
}

// ErrTooLarge is the synchronous 422 for over-limit create requests; the worker
// records the same condition as FAILED error_code=TOO_LARGE.
func ErrTooLarge() error {
	return ruleError(FailureTooLarge,
		problem.New(problem.Unprocessable, "导出范围超出上限（最多 300 人、200000 行）。"))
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
