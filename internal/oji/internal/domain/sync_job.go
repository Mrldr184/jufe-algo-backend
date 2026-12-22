package domain

// 同步作业状态机（oj.sync_jobs；《数据从哪里来》、《数据长什么样》）。
//
// 纯规则：不做 IO、不 import river/pgx，便于用例与架构测试（《测试怎么做》）。
// 状态流转只允许：
//   QUEUED  -> RUNNING -> SUCCEEDED / FAILED
//   QUEUED|RUNNING -> EXPIRED（过期清理）
// 其余一律不允许（不回退、不重复推进；CAS 由 SQL 侧再兜一层）。

import (
	"strings"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

// 作业状态（对齐 《数据长什么样》 ck_sync_jobs_status）。
const (
	JobQueued    = "QUEUED"
	JobRunning   = "RUNNING"
	JobSucceeded = "SUCCEEDED"
	JobFailed    = "FAILED"
	JobExpired   = "EXPIRED"
)

// 作业类型（对齐 ck_sync_jobs_kind）。
const (
	KindCron    = "CRON"
	KindManual  = "MANUAL"
	KindBind    = "BIND"
	KindRebuild = "REBUILD"
)

// ExpireJobErrorCode is written when the cleanup marks a job EXPIRED.
const ExpireJobErrorCode = "SYNC_JOB_EXPIRED"

var jobKinds = map[string]struct{}{
	KindCron: {}, KindManual: {}, KindBind: {}, KindRebuild: {},
}

var jobStatuses = map[string]struct{}{
	JobQueued: {}, JobRunning: {}, JobSucceeded: {}, JobFailed: {}, JobExpired: {},
}

// transitions is the only allowed move set.
var transitions = map[string]map[string]struct{}{
	JobQueued:  {JobRunning: {}, JobExpired: {}},
	JobRunning: {JobSucceeded: {}, JobFailed: {}, JobExpired: {}},
}

// ValidateJobKind rejects unknown kinds before the DB CHECK.
func ValidateJobKind(kind string) error {
	if _, ok := jobKinds[strings.ToUpper(strings.TrimSpace(kind))]; !ok {
		return problem.ErrInvalid("作业类型必须是 CRON/MANUAL/BIND/REBUILD 之一。")
	}
	return nil
}

// NormalizeJobKind upper-cases the kind.
func NormalizeJobKind(kind string) string { return strings.ToUpper(strings.TrimSpace(kind)) }

// ValidateJobStatus reports whether value is a known status.
func ValidateJobStatus(status string) error {
	if _, ok := jobStatuses[status]; !ok {
		return problem.ErrInvalid("status 必须是 QUEUED/RUNNING/SUCCEEDED/FAILED/EXPIRED 之一。")
	}
	return nil
}

// MaxSyncJobUserQueryLength bounds the name/username filter. It matches the
// longest identity column (iam.users.name is 1..64 characters).
const MaxSyncJobUserQueryLength = iamapp.MaxUserQueryRunes

// NormalizeSyncJobUserQuery trims the name/username filter and rejects
// overlong or control-character input. Empty means "no keyword filter".
// The rules live in IAM so sync jobs and operation logs cannot drift apart.
func NormalizeSyncJobUserQuery(raw string) (string, error) {
	return iamapp.NormalizeUserQuery(raw)
}

// ValidateJobPlatform accepts nil (= all platforms) or a known platform code.
func ValidateJobPlatform(platform *string) error {
	if platform == nil {
		return nil
	}
	return ValidatePlatform(strings.ToUpper(strings.TrimSpace(*platform)))
}

// NormalizePlatformPtr upper-cases a non-nil platform.
func NormalizePlatformPtr(platform *string) *string {
	if platform == nil {
		return nil
	}
	normalized := strings.ToUpper(strings.TrimSpace(*platform))
	return &normalized
}

// IsActive reports whether a job still holds the partial unique key.
func IsActive(status string) bool { return status == JobQueued || status == JobRunning }

// CanTransition reports whether from -> to is allowed by the state machine.
func CanTransition(from, to string) bool {
	allowed, ok := transitions[from]
	if !ok {
		return false
	}
	_, ok = allowed[to]
	return ok
}
