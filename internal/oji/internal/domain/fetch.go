package domain

// 服务端抓取的纯规则（W3c-08/09）：同步模式常量与「本次是否全量」。

import "strings"

// SyncModeServer / SyncModePlugin are the oj.sync_states.mode values (07 §3.5).
// They mirror SyncModeFor in binding.go; the pipeline compares stored values, so
// the constants live here rather than being re-typed as string literals.
const (
	SyncModeServer = "SERVER"
	SyncModePlugin = "PLUGIN"
)

// NeedsFullFetch reports whether one job must rebuild the whole history:
//   - pending_full_sync is set by rebind (08 §2.6-2);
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
