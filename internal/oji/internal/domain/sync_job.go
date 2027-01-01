package domain

import (
	"strings"
	"time"

	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/platform/problem"
)

// 同步作业状态机（oj.sync_jobs；《数据从哪里来》、《数据长什么样》）。
//
// 纯规则：不做 IO、不 import river/pgx，便于用例与架构测试（《测试怎么做》）。
// 状态流转只允许：
//   QUEUED  -> RUNNING -> SUCCEEDED / FAILED
//   QUEUED|RUNNING -> EXPIRED（过期清理）
// 其余一律不允许（不回退、不重复推进；CAS 由 SQL 侧再兜一层）。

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

// 服务端抓取的纯规则：同步模式常量与「本次是否全量」。

// SyncModeServer / SyncModePlugin are the oj.sync_states.mode values (《数据长什么样》).
// They mirror SyncModeFor in binding.go; the pipeline compares stored values, so
// the constants live here rather than being re-typed as string literals.
const (
	SyncModeServer = "SERVER"
	SyncModePlugin = "PLUGIN"
)

// NeedsFullFetch reports whether one job must rebuild the whole history:
//   - pending_full_sync is set by rebind (《用户与登录》);
//   - BIND / REBUILD jobs are full by definition (a fresh binding has no checkpoint,
//     and a rebuild is only meaningful as a full re-read).
//
// CRON / MANUAL jobs with a clean pending flag resume from the stored checkpoint.
func NeedsFullFetch(kind string, pendingFullSync bool) bool {
	if pendingFullSync {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(kind)) {
	case KindBind, KindRebuild:
		return true
	default:
		return false
	}
}

// 定时同步的失败退避（《数据从哪里来》）。
//
// 背景：从未成功过的绑定（last_success_at IS NULL）会被每小时扫描反复重新建单
// （≈24 条/天/人），作业页刷屏且没有意义。失败后按「连续失败次数」指数退避，成功
// 即清零（MarkSyncStateSucceeded 同时把 next_retry_at 置空）。
//
// 序列：1h → 2h → 4h → 8h → 16h → 24h（上限，不再增长）。第 0 次（还没失败过）
// 与第 1 次共用 1h。退避只作用于周期扫描；BIND/MANUAL/REBUILD 作业由调用方直接入队，
// 不受退避影响（《用户与登录》 的首次全量抓取语义不变）。

const (
	// RetryBaseDelay 是第一次失败后的等待时间。
	RetryBaseDelay = time.Hour
	// RetryMaxDelay 是退避上限：再多的连续失败也不会超过这个间隔。
	RetryMaxDelay = 24 * time.Hour
)

// RetryDelay 返回「连续失败 consecutiveFail 次后」到下一次定时重试的等待时间。
func RetryDelay(consecutiveFail int) time.Duration {
	if consecutiveFail <= 1 || RetryBaseDelay <= 0 {
		return RetryBaseDelay
	}
	delay := RetryBaseDelay
	for step := 2; step <= consecutiveFail; step++ {
		if delay >= RetryMaxDelay {
			break
		}
		delay *= 2
	}
	if delay > RetryMaxDelay {
		return RetryMaxDelay
	}
	return delay
}
