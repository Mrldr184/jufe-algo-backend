package task

import "strings"

// ActiveRefreshConflictCondition 返回「与本次刷新范围冲突的活跃任务」SQL 条件。
//
// 任务表的唯一索引是 (user_id, platform, kind) WHERE status IN ('queued','running')，
// 只能拦住完全相同的三元组；刷新范围的重叠语义由应用层统一在此收口（建单事务内持
// pg_advisory_xact_lock(user_id) 后查询，避免 TOCTOU）：
//   - platform=”（全平台任务）与任何活跃任务冲突；
//   - platform=X 与全平台任务或同平台任务冲突。
func ActiveRefreshConflictCondition(platform string) (string, []interface{}) {
	platform = strings.TrimSpace(platform)
	if platform == "" {
		return "TRUE", nil
	}
	return "(platform = ? OR platform = '')", []interface{}{platform}
}
