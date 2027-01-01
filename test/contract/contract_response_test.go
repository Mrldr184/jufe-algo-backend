package contract_test

// L4 schema regression gates for privacy/projection contracts, adjacent readable
// fields, statistics/overview/ranking/contest filters and plugin/session payloads.
// Real response validation against these schemas lives in test/api and test/w5.

import (
	"net/http"
	"testing"
)

// TestUserPrivacyAndProjectionSchemas keeps email/old fields out of user and
// projection payloads and pins required/nullable/enum/closed constraints.
func TestUserPrivacyAndProjectionSchemas(t *testing.T) {
	doc := privateSpec(t)
	for _, name := range []string{"User", "UserDetail", "UserPatchRequest"} {
		requireAbsentProperties(t, schemaOf(t, doc, name), name, "email")
	}
	patch := schemaOf(t, doc, "UserPatchRequest")
	requireClosed(t, patch, "UserPatchRequest")
	requireAbsentProperties(t, patch, "UserPatchRequest", "name")
	requireProperties(t, patch, "UserPatchRequest", "username", "role", "status", "student_id")
	if got := patch.Properties["username"].Value.Pattern; got != `^[A-Za-z0-9_]{3,32}$` {
		t.Errorf("UserPatchRequest.username.pattern = %q", got)
	}

	detail := schemaOf(t, doc, "UserDetail")
	requireClosed(t, detail, "UserDetail")
	for _, field := range []string{"admin_class", "elective_class"} {
		prop := detail.Properties[field]
		if prop == nil {
			t.Fatalf("UserDetail.%s missing", field)
		}
		requireOneOfRefAndNull(t, doc, "UserDetail."+field, prop.Value, "ClassRef")
		requireRequired(t, detail, "UserDetail", field)
	}
	requireResponseRef(t, doc, "getUser", http.StatusOK, "UserDetail")
	requireResponseRef(t, doc, "patchUser", http.StatusOK, "UserDetail")
	classRef := schemaOf(t, doc, "ClassRef")
	requireClosed(t, classRef, "ClassRef")
	requireRequiredExact(t, classRef, "ClassRef", "id", "name")
	requireType(t, "ClassRef.id", classRef.Properties["id"].Value, "string")
	requireFormat(t, "ClassRef.id", classRef.Properties["id"].Value, "uuid")
	requireRequired(t, detail, "UserDetail", "oj_accounts")
	accounts := detail.Properties["oj_accounts"]
	if accounts == nil || accounts.Value == nil {
		t.Fatal("UserDetail.oj_accounts missing")
	}
	requireArrayItemsRef(t, doc, "UserDetail.oj_accounts", accounts.Value, "UserOJAccount")
	item := schemaOf(t, doc, "UserOJAccount")
	requireClosed(t, item, "UserOJAccount")
	requireRequiredExact(t, item, "UserOJAccount", "platform", "username")
	if len(item.Properties) != 2 {
		t.Fatalf("UserOJAccount must expose exactly platform+username, got %d properties", len(item.Properties))
	}
	platform := item.Properties["platform"].Value
	requireType(t, "UserOJAccount.platform", platform, "string")
	requireEnumExact(t, "UserOJAccount.platform", platform, "CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE")
	requireType(t, "UserOJAccount.username", item.Properties["username"].Value, "string")
	requireStringLimitsSchema(t, "UserOJAccount.username", item.Properties["username"].Value, 1, 64)

	member := schemaOf(t, doc, "TaskProgressMember")
	requireClosed(t, member, "TaskProgressMember")
	prop, ok := member.Properties["student_id"]
	if !ok || prop == nil || prop.Value == nil {
		t.Fatal("TaskProgressMember.student_id missing")
	}
	requireNullableType(t, "TaskProgressMember.student_id", prop.Value, "string")
	if prop.Value.Pattern != `^[0-9]{10}$` {
		t.Fatalf("TaskProgressMember.student_id pattern = %q, want 10-digit student id", prop.Value.Pattern)
	}
	requireOptional(t, member, "TaskProgressMember", "student_id")
	requireRequiredExact(t, member, "TaskProgressMember",
		"user_id", "username", "name", "done", "total", "percent", "completed", "items")
	progress := schemaOf(t, doc, "TaskProgress")
	requireClosed(t, progress, "TaskProgress")
	requireRequiredExact(t, progress, "TaskProgress",
		"task_id", "status", "totals", "members", "from_snapshot", "generated_at")
	requireProperties(t, progress, "TaskProgress",
		"task_id", "status", "totals", "members", "from_snapshot", "generated_at")
	requireArrayItemsRef(t, doc, "TaskProgress.members", progress.Properties["members"].Value, "TaskProgressMember")
	requireResponseRef(t, doc, "getTaskProgress", http.StatusOK, "TaskProgress")

	task := schemaOf(t, doc, "Task")
	requireClosed(t, task, "Task")
	requireProperties(t, task, "Task", "creator_id", "creator_name")
	requireOptional(t, task, "Task", "creator_name")
	requireStringLimitsSchema(t, "Task.creator_name", task.Properties["creator_name"].Value, 0, 64)

	oplog := schemaOf(t, doc, "OperationLog")
	requireClosed(t, oplog, "OperationLog")
	requireRequired(t, oplog, "OperationLog", "actor_id", "actor_name", "target_type", "target_id")
	requireProperties(t, oplog, "OperationLog", "actor_name", "target_id", "target_name")
	targetName := oplog.Properties["target_name"].Value
	requireNullableStringLimits(t, "OperationLog.target_name", targetName, 0, 64)
	logPath := doc.Paths.Find("/api/operation-logs")
	if logPath == nil || logPath.Get == nil {
		t.Fatal("GET /api/operation-logs missing")
	}
	if param := parameterOf(t, doc, "getOperationLogs", "query", "actor_id"); param == nil {
		t.Fatal("getOperationLogs missing actor_id")
	}
	requireStringLimits(t, "getOperationLogs", "actor", parameterOf(t, doc, "getOperationLogs", "query", "actor"), 0, 64)
	requireResponseRef(t, doc, "getOperationLogs", http.StatusOK, "OperationLogsPage")
	requirePageItemsRef(t, doc, "OperationLogsPage", "OperationLog")

	for _, name := range []string{"SystemConfigKey", "SystemConfig"} {
		schema := schemaOf(t, doc, name)
		requireClosed(t, schema, name)
		requireProperties(t, schema, name, "updated_by", "updated_by_name", "updated_by_username")
		updatedBy := schema.Properties["updated_by"].Value
		requireNullableType(t, name+".updated_by", updatedBy, "string")
		requireFormat(t, name+".updated_by", updatedBy, "uuid")
		for _, field := range []string{"updated_by_name", "updated_by_username"} {
			requireType(t, name+"."+field, schema.Properties[field].Value, "string", "null")
			requireOptional(t, schema, name, field)
		}
		requireNullableStringLimits(t, name+".updated_by_name", schema.Properties["updated_by_name"].Value, 0, 64)
		requireNullableStringLimits(t, name+".updated_by_username", schema.Properties["updated_by_username"].Value, 0, 32)
	}
	if doc.Paths.Find("/api/system-configs") == nil || doc.Paths.Find("/api/system-configs/{key}") == nil {
		t.Fatal("system config paths missing")
	}
	requireResponseRef(t, doc, "getSystemConfigs", http.StatusOK, "SystemConfigKeysResponse")
	requireResponseRef(t, doc, "getSystemConfig", http.StatusOK, "SystemConfig")

	team := schemaOf(t, doc, "UserTeam")
	requireClosed(t, team, "UserTeam")
	requireRequiredExact(t, team, "UserTeam", "id", "name", "role", "joined_at")
	requireType(t, "UserTeam.id", team.Properties["id"].Value, "string")
	requireFormat(t, "UserTeam.id", team.Properties["id"].Value, "uuid")
	requireStringLimitsSchema(t, "UserTeam.name", team.Properties["name"].Value, 1, 32)
	role := team.Properties["role"].Value
	requireType(t, "UserTeam.role", role, "string")
	requireEnumExact(t, "UserTeam.role", role, "LEADER", "MEMBER")
	requireFormat(t, "UserTeam.joined_at", team.Properties["joined_at"].Value, "date-time")
	response := schemaOf(t, doc, "UserTeamResponse")
	if len(response.Required) != 1 || response.Required[0] != "team" ||
		response.Properties["team"] == nil || response.Properties["team"].Value == nil {
		t.Fatalf("UserTeamResponse must require team, got required=%v", response.Required)
	}
	requireOneOfRefAndNull(t, doc, "UserTeamResponse.team", response.Properties["team"].Value, "UserTeam")
	requireResponseRef(t, doc, "getUserTeam", http.StatusOK, "UserTeamResponse")

	syncPath := doc.Paths.Find("/api/sync-jobs")
	if syncPath == nil || syncPath.Get == nil {
		t.Fatal("GET /api/sync-jobs missing")
	}
	for _, name := range []string{"limit", "cursor", "user_id", "user", "status"} {
		parameterOf(t, doc, "getSyncJobs", "query", name)
	}
	requireStringLimits(t, "getSyncJobs", "user", parameterOf(t, doc, "getSyncJobs", "query", "user"), 0, 64)
	job := schemaOf(t, doc, "SyncJob")
	requireClosed(t, job, "SyncJob")
	requireRequiredExact(t, job, "SyncJob", "id", "user_id", "username", "name", "kind", "status", "created_at")
	requireType(t, "SyncJob.id", job.Properties["id"].Value, "string")
	requireFormat(t, "SyncJob.id", job.Properties["id"].Value, "uuid")
	requireType(t, "SyncJob.user_id", job.Properties["user_id"].Value, "string")
	requireFormat(t, "SyncJob.user_id", job.Properties["user_id"].Value, "uuid")
	requireStringLimitsSchema(t, "SyncJob.username", job.Properties["username"].Value, 0, 32)
	requireStringLimitsSchema(t, "SyncJob.name", job.Properties["name"].Value, 0, 64)
	requireNullableEnumExact(t, "SyncJob.platform", job.Properties["platform"].Value,
		"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE")
	requireType(t, "SyncJob.kind", job.Properties["kind"].Value, "string")
	requireEnumExact(t, "SyncJob.kind", job.Properties["kind"].Value, "CRON", "MANUAL", "BIND", "REBUILD")
	requireType(t, "SyncJob.status", job.Properties["status"].Value, "string")
	requireEnumExact(t, "SyncJob.status", job.Properties["status"].Value, "QUEUED", "RUNNING", "SUCCEEDED", "FAILED", "EXPIRED")
	requireNullableStringLimits(t, "SyncJob.error_code", job.Properties["error_code"].Value, 0, 64)
	requireNullableStringLimits(t, "SyncJob.error_message", job.Properties["error_message"].Value, 0, 500)
	requireType(t, "SyncJob.created_at", job.Properties["created_at"].Value, "string")
	requireFormat(t, "SyncJob.created_at", job.Properties["created_at"].Value, "date-time")
	for _, field := range []string{"started_at", "finished_at"} {
		requireNullableType(t, "SyncJob."+field, job.Properties[field].Value, "string")
		requireFormat(t, "SyncJob."+field, job.Properties[field].Value, "date-time")
	}
	pageSchema := schemaOf(t, doc, "SyncJobsPage")
	requireClosed(t, pageSchema, "SyncJobsPage")
	requireRequiredExact(t, pageSchema, "SyncJobsPage", "items", "self", "first", "last")
	requireArrayItemsRef(t, doc, "SyncJobsPage.items", pageSchema.Properties["items"].Value, "SyncJob")
	requireResponseRef(t, doc, "getSyncJobs", http.StatusOK, "SyncJobsPage")
	requireResponseRef(t, doc, "getSyncJob", http.StatusOK, "SyncJob")

	public := publicSpec(t)
	session := schemaOf(t, public, "Session")
	requireClosed(t, session, "Session")
	requireRequiredExact(t, session, "Session", "user", "csrf_token", "must_change_password")
	requireType(t, "Session.must_change_password", session.Properties["must_change_password"].Value, "boolean")
	pluginReq := schemaOf(t, public, "PluginSyncSessionCreateRequest")
	requireClosed(t, pluginReq, "PluginSyncSessionCreateRequest")
	requireRequired(t, pluginReq, "PluginSyncSessionCreateRequest", "platform", "request_id", "per_page", "remote_count")
	requireOptional(t, pluginReq, "PluginSyncSessionCreateRequest", "account")
	requireStringLimitsSchema(t, "PluginSyncSessionCreateRequest.account", pluginReq.Properties["account"].Value, 0, 64)
}

// TestStatisticsOverviewAndRankingContracts keeps the three-metric statistics
// contract (retired keys gone), overview/submits closed shapes, contest filters and
// the rankings my_rank shape.
func TestStatisticsOverviewAndRankingContracts(t *testing.T) {
	doc := privateSpec(t)
	requireResponseRef(t, doc, "getUserStatistics", http.StatusOK, "UserStatistics")
	requireResponseRef(t, doc, "getUserStatisticsPlatforms", http.StatusOK, "PlatformStatisticsList")
	requireResponseRef(t, doc, "getUserStatisticsOverview", http.StatusOK, "UserStatisticsOverview")
	requireResponseRef(t, doc, "getRankings", http.StatusOK, "RankingsPage")

	userStats := schemaOf(t, doc, "UserStatistics")
	requireClosed(t, userStats, "UserStatistics")
	requireRequiredExact(t, userStats, "UserStatistics",
		"user_id", "period", "solved_problems", "ac_submits", "submits", "active_days", "last_submit_at", "availability")
	requireProperties(t, userStats, "UserStatistics", "solved_problems", "ac_submits", "submits")
	requireAbsentProperties(t, userStats, "UserStatistics", "career_ac", "period_ac", "period_submits", "period_ac_rate")
	for _, field := range []string{"solved_problems", "ac_submits", "submits", "active_days"} {
		requireIntegerSchema(t, "UserStatistics."+field, userStats.Properties[field].Value)
	}
	requireEnumExact(t, "UserStatistics.period", userStats.Properties["period"].Value, "TODAY", "WEEK", "MONTH", "YEAR", "CAREER")
	requireNullableType(t, "UserStatistics.last_submit_at", userStats.Properties["last_submit_at"].Value, "string")
	requireFormat(t, "UserStatistics.last_submit_at", userStats.Properties["last_submit_at"].Value, "date-time")

	platformStats := schemaOf(t, doc, "PlatformStatistics")
	requireClosed(t, platformStats, "PlatformStatistics")
	requireRequiredExact(t, platformStats, "PlatformStatistics", "platform", "bound")
	requireProperties(t, platformStats, "PlatformStatistics",
		"solved", "ac_submits", "submits", "submit_history_available", "daily_ac_available", "observed_at",
		"previous_observed_at", "previous_solved", "delta_24h")
	requireAbsentProperties(t, platformStats, "PlatformStatistics", "total_ac", "total_submits", "updated_at")
	platformEnum := platformStats.Properties["platform"].Value
	requireType(t, "PlatformStatistics.platform", platformEnum, "string")
	requireEnumExact(t, "PlatformStatistics.platform", platformEnum,
		"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE")
	requireType(t, "PlatformStatistics.bound", platformStats.Properties["bound"].Value, "boolean")
	for _, field := range []string{"submit_history_available", "daily_ac_available"} {
		requireType(t, "PlatformStatistics."+field, platformStats.Properties[field].Value, "boolean")
	}
	for _, field := range []string{"solved", "ac_submits", "submits", "previous_solved", "delta_24h"} {
		requireNullableType(t, "PlatformStatistics."+field, platformStats.Properties[field].Value, "integer")
	}
	for _, field := range []string{"observed_at", "previous_observed_at"} {
		requireNullableType(t, "PlatformStatistics."+field, platformStats.Properties[field].Value, "string")
		requireFormat(t, "PlatformStatistics."+field, platformStats.Properties[field].Value, "date-time")
	}
	platformList := schemaOf(t, doc, "PlatformStatisticsList")
	requireClosed(t, platformList, "PlatformStatisticsList")
	requireRequiredExact(t, platformList, "PlatformStatisticsList", "items")
	requireArrayItemsRef(t, doc, "PlatformStatisticsList.items", platformList.Properties["items"].Value, "PlatformStatistics")

	overview := schemaOf(t, doc, "UserStatisticsOverview")
	requireClosed(t, overview, "UserStatisticsOverview")
	requireRequiredExact(t, overview, "UserStatisticsOverview",
		"user_id", "career_ac_submits", "career_solved_problems", "today_ac_submits",
		"year", "month", "week", "submits", "availability")
	for _, field := range []string{"year", "month", "week"} {
		requirePropertyRef(t, doc, "UserStatisticsOverview", overview, field, "StatisticsPeriodComparison")
	}
	requirePropertyRef(t, doc, "UserStatisticsOverview", overview, "submits", "StatisticsOverviewSubmits")
	periodComparison := schemaOf(t, doc, "StatisticsPeriodComparison")
	requireClosed(t, periodComparison, "StatisticsPeriodComparison")
	requireRequiredExact(t, periodComparison, "StatisticsPeriodComparison",
		"ac_submits", "previous_ac_submits", "delta", "delta_percent", "direction")
	for _, field := range []string{"ac_submits", "previous_ac_submits", "delta"} {
		requireIntegerSchema(t, "StatisticsPeriodComparison."+field, periodComparison.Properties[field].Value)
	}
	requireNullableType(t, "StatisticsPeriodComparison.delta_percent", periodComparison.Properties["delta_percent"].Value, "number")
	requireEnumExact(t, "StatisticsPeriodComparison.direction", periodComparison.Properties["direction"].Value, "UP", "DOWN", "FLAT")
	submits := schemaOf(t, doc, "StatisticsOverviewSubmits")
	requireClosed(t, submits, "StatisticsOverviewSubmits")
	requireRequiredExact(t, submits, "StatisticsOverviewSubmits", "career", "today", "year", "month", "week")
	for _, member := range []string{"career", "today"} {
		requireIntegerSchema(t, "StatisticsOverviewSubmits."+member, submits.Properties[member].Value)
	}
	for _, field := range []string{"year", "month", "week"} {
		requirePropertyRef(t, doc, "StatisticsOverviewSubmits", submits, field, "StatisticsSubmitPeriodComparison")
	}
	submitComparison := schemaOf(t, doc, "StatisticsSubmitPeriodComparison")
	requireClosed(t, submitComparison, "StatisticsSubmitPeriodComparison")
	requireRequiredExact(t, submitComparison, "StatisticsSubmitPeriodComparison",
		"submits", "previous_submits", "delta", "delta_percent", "direction")
	for _, field := range []string{"submits", "previous_submits", "delta"} {
		requireIntegerSchema(t, "StatisticsSubmitPeriodComparison."+field, submitComparison.Properties[field].Value)
	}
	requireNullableType(t, "StatisticsSubmitPeriodComparison.delta_percent", submitComparison.Properties["delta_percent"].Value, "number")
	requireEnumExact(t, "StatisticsSubmitPeriodComparison.direction", submitComparison.Properties["direction"].Value, "UP", "DOWN", "FLAT")
	if doc.Paths.Find("/api/users/{id}/statistics/overview") == nil {
		t.Fatal("overview path missing from private contract")
	}

	contests := doc.Paths.Find("/api/contests")
	if contests == nil || contests.Get == nil {
		t.Fatal("GET /api/contests missing")
	}
	scope := parameterOf(t, doc, "getContests", "query", "scope")
	requireEnumExact(t, "getContests.scope", scope.Schema.Value, "MINE", "ALL")
	q := parameterOf(t, doc, "getContests", "query", "q")
	if q.Schema == nil || q.Schema.Value == nil || q.Schema.Value.MaxLength == nil || *q.Schema.Value.MaxLength != 100 {
		t.Fatal("q must declare maxLength 100")
	}
	for _, name := range []string{"from", "to"} {
		if p := parameterOf(t, doc, "getContests", "query", name); p.Schema == nil || p.Schema.Value == nil || p.Schema.Value.Format != "date-time" {
			t.Fatalf("%s must be a date-time string", name)
		}
	}
	if joined := parameterOf(t, doc, "getContests", "query", "joined"); joined.Schema == nil || joined.Schema.Value == nil || joined.Schema.Value.Type == nil || !joined.Schema.Value.Type.Is("boolean") {
		t.Fatal("joined must be a boolean")
	}

	page := schemaOf(t, doc, "RankingsPage")
	requireClosed(t, page, "RankingsPage")
	requireRequiredExact(t, page, "RankingsPage",
		"items", "scope", "period", "generated_at", "expires_at", "self", "first", "last", "my_rank")
	requireProperties(t, page, "RankingsPage", "prev", "next", "my_rank")
	requireArrayItemsRef(t, doc, "RankingsPage.items", page.Properties["items"].Value, "RankingRow")
	requireEnumExact(t, "RankingsPage.scope", page.Properties["scope"].Value, "GLOBAL", "CLASS", "TEAM")
	requireEnumExact(t, "RankingsPage.period", page.Properties["period"].Value, "CAREER", "WEEK")
	myRank := page.Properties["my_rank"]
	if myRank == nil || myRank.Value == nil {
		t.Fatal("RankingsPage.my_rank missing")
	}
	requireOneOfRefAndNull(t, doc, "RankingsPage.my_rank", myRank.Value, "RankingRow")
	row := schemaOf(t, doc, "RankingRow")
	requireClosed(t, row, "RankingRow")
	requireRequiredExact(t, row, "RankingRow", "rank", "user_id", "username", "name", "role", "score")
	requireAbsentProperties(t, row, "RankingRow", "email")
	for _, field := range []string{"rank", "score", "week_score"} {
		requireIntegerSchema(t, "RankingRow."+field, row.Properties[field].Value)
	}
	requireType(t, "RankingRow.user_id", row.Properties["user_id"].Value, "string")
	requireFormat(t, "RankingRow.user_id", row.Properties["user_id"].Value, "uuid")
	requireStringLimitsSchema(t, "RankingRow.username", row.Properties["username"].Value, 0, 32)
	requireStringLimitsSchema(t, "RankingRow.name", row.Properties["name"].Value, 0, 64)
	role := row.Properties["role"].Value
	requireType(t, "RankingRow.role", role, "string")
	requireEnumExact(t, "RankingRow.role", role, "STUDENT", "ASSISTANT", "ADMIN", "TEACHER")
	for _, field := range []string{"class_id", "team_id"} {
		requireNullableType(t, "RankingRow."+field, row.Properties[field].Value, "string")
		requireFormat(t, "RankingRow."+field, row.Properties[field].Value, "uuid")
	}
	for _, field := range []string{"class_name", "team_name"} {
		requireNullableType(t, "RankingRow."+field, row.Properties[field].Value, "string")
	}
	requireNullableType(t, "RankingRow.last_submit_at", row.Properties["last_submit_at"].Value, "string")
	requireFormat(t, "RankingRow.last_submit_at", row.Properties["last_submit_at"].Value, "date-time")
}
