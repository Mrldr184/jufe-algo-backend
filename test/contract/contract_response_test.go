package contract_test

// L4 schema regression gates for privacy/projection contracts, adjacent readable
// fields, statistics/overview/ranking/contest filters and plugin/session payloads.
// Real response validation against these schemas lives in test/api and test/w5.

import "testing"

// TestUserPrivacyAndProjectionSchemas keeps email/old fields out of user and
// projection payloads and pins required/nullable/enum/closed constraints.
func TestUserPrivacyAndProjectionSchemas(t *testing.T) {
	doc := privateSpec(t)
	for _, name := range []string{"User", "UserDetail", "UserPatchRequest"} {
		requireAbsentProperties(t, schemaOf(t, doc, name), name, "email")
	}
	patch := schemaOf(t, doc, "UserPatchRequest")
	requireAbsentProperties(t, patch, "UserPatchRequest", "name")
	requireProperties(t, patch, "UserPatchRequest", "username")

	detail := schemaOf(t, doc, "UserDetail")
	for _, field := range []string{"admin_class", "elective_class"} {
		prop := detail.Properties[field]
		if prop == nil || prop.Value == nil || len(prop.Value.OneOf) != 2 {
			t.Fatalf("UserDetail.%s must be oneOf [ClassRef, null]", field)
		}
		requireRequired(t, detail, "UserDetail", field)
	}
	requireProperties(t, schemaOf(t, doc, "ClassRef"), "ClassRef", "id", "name")
	requireRequired(t, detail, "UserDetail", "oj_accounts")
	accounts := detail.Properties["oj_accounts"]
	if accounts == nil || accounts.Value == nil || accounts.Value.Type == nil || !accounts.Value.Type.Is("array") ||
		accounts.Value.Items == nil || accounts.Value.Items.Value == nil {
		t.Fatal("UserDetail.oj_accounts must be an array with item schema")
	}
	item := schemaOf(t, doc, "UserOJAccount")
	if accounts.Value.Items.Value != item {
		t.Fatal("UserDetail.oj_accounts items must be UserOJAccount")
	}
	requireClosed(t, item, "UserOJAccount")
	requireRequiredExact(t, item, "UserOJAccount", "platform", "username")
	if len(item.Properties) != 2 {
		t.Fatalf("UserOJAccount must expose exactly platform+username, got %d properties", len(item.Properties))
	}
	if platform := item.Properties["platform"].Value; platform == nil || len(platform.Enum) != 6 {
		t.Errorf("UserOJAccount.platform must be the six-platform enum, got %v", platform)
	}

	member := schemaOf(t, doc, "TaskProgressMember")
	requireClosed(t, member, "TaskProgressMember")
	prop, ok := member.Properties["student_id"]
	if !ok || prop == nil || prop.Value == nil {
		t.Fatal("TaskProgressMember.student_id missing")
	}
	requireType(t, "TaskProgressMember.student_id", prop.Value, "string", "null")
	if prop.Value.Pattern != `^[0-9]{10}$` {
		t.Fatalf("TaskProgressMember.student_id pattern = %q, want 10-digit student id", prop.Value.Pattern)
	}
	requireOptional(t, member, "TaskProgressMember", "student_id")
	requireRequiredExact(t, member, "TaskProgressMember",
		"user_id", "username", "name", "done", "total", "percent", "completed", "items")
	requireProperties(t, schemaOf(t, doc, "TaskProgress"), "TaskProgress",
		"task_id", "status", "totals", "members", "from_snapshot", "generated_at")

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

	for _, name := range []string{"SystemConfigKey", "SystemConfig"} {
		schema := schemaOf(t, doc, name)
		requireClosed(t, schema, name)
		requireProperties(t, schema, name, "updated_by", "updated_by_name", "updated_by_username")
		for _, field := range []string{"updated_by_name", "updated_by_username"} {
			requireType(t, name+"."+field, schema.Properties[field].Value, "string", "null")
			requireOptional(t, schema, name, field)
		}
	}
	if doc.Paths.Find("/api/system-configs") == nil || doc.Paths.Find("/api/system-configs/{key}") == nil {
		t.Fatal("system config paths missing")
	}

	team := schemaOf(t, doc, "UserTeam")
	requireClosed(t, team, "UserTeam")
	requireRequiredExact(t, team, "UserTeam", "id", "name", "role", "joined_at")
	if role := team.Properties["role"]; role == nil || role.Value == nil || len(role.Value.Enum) == 0 {
		t.Fatal("UserTeam.role must reference the TeamRole enum")
	}
	response := schemaOf(t, doc, "UserTeamResponse")
	if len(response.Required) != 1 || response.Required[0] != "team" ||
		response.Properties["team"] == nil || response.Properties["team"].Value == nil || len(response.Properties["team"].Value.OneOf) != 2 {
		t.Fatalf("UserTeamResponse must require oneOf [UserTeam, null] team, got required=%v", response.Required)
	}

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
	requireRequired(t, job, "SyncJob", "id", "user_id", "username", "name", "kind", "status", "created_at")
	requireStringLimitsSchema(t, "SyncJob.username", job.Properties["username"].Value, 0, 32)
	requireStringLimitsSchema(t, "SyncJob.name", job.Properties["name"].Value, 0, 64)
	requireClosed(t, schemaOf(t, doc, "SyncJobsPage"), "SyncJobsPage")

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

	userStats := schemaOf(t, doc, "UserStatistics")
	requireClosed(t, userStats, "UserStatistics")
	requireRequired(t, userStats, "UserStatistics",
		"user_id", "period", "solved_problems", "ac_submits", "submits", "active_days", "last_submit_at", "availability")
	requireProperties(t, userStats, "UserStatistics", "solved_problems", "ac_submits", "submits")
	requireAbsentProperties(t, userStats, "UserStatistics", "career_ac", "period_ac", "period_submits", "period_ac_rate")
	for _, field := range []string{"solved_problems", "ac_submits", "submits"} {
		requireIntegerSchema(t, "UserStatistics."+field, userStats.Properties[field].Value)
	}

	platformStats := schemaOf(t, doc, "PlatformStatistics")
	requireClosed(t, platformStats, "PlatformStatistics")
	requireRequired(t, platformStats, "PlatformStatistics", "platform", "bound")
	requireProperties(t, platformStats, "PlatformStatistics",
		"solved", "ac_submits", "submits", "observed_at", "previous_observed_at", "previous_solved", "delta_24h")
	requireAbsentProperties(t, platformStats, "PlatformStatistics", "total_ac", "total_submits", "updated_at")

	overview := schemaOf(t, doc, "UserStatisticsOverview")
	requireClosed(t, overview, "UserStatisticsOverview")
	requireRequiredExact(t, overview, "UserStatisticsOverview",
		"user_id", "career_ac_submits", "career_solved_problems", "today_ac_submits",
		"year", "month", "week", "submits", "availability")
	periodComparison := schemaOf(t, doc, "StatisticsPeriodComparison")
	requireClosed(t, periodComparison, "StatisticsPeriodComparison")
	requireRequiredExact(t, periodComparison, "StatisticsPeriodComparison",
		"ac_submits", "previous_ac_submits", "delta", "delta_percent", "direction")
	submits := schemaOf(t, doc, "StatisticsOverviewSubmits")
	requireClosed(t, submits, "StatisticsOverviewSubmits")
	requireRequiredExact(t, submits, "StatisticsOverviewSubmits", "career", "today", "year", "month", "week")
	for _, member := range []string{"career", "today"} {
		requireIntegerSchema(t, "StatisticsOverviewSubmits."+member, submits.Properties[member].Value)
	}
	submitComparison := schemaOf(t, doc, "StatisticsSubmitPeriodComparison")
	requireClosed(t, submitComparison, "StatisticsSubmitPeriodComparison")
	requireRequiredExact(t, submitComparison, "StatisticsSubmitPeriodComparison",
		"submits", "previous_submits", "delta", "delta_percent", "direction")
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
	myRank := page.Properties["my_rank"]
	if myRank == nil || myRank.Value == nil || len(myRank.Value.OneOf) != 2 {
		t.Fatal("RankingsPage.my_rank must be oneOf [RankingRow, null]")
	}
	row := schemaOf(t, doc, "RankingRow")
	requireClosed(t, row, "RankingRow")
	requireRequired(t, row, "RankingRow", "rank", "user_id", "username", "name", "role", "score")
	requireAbsentProperties(t, row, "RankingRow", "email")
}
