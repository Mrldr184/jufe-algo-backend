//go:build integration

package e2e_test

// W5-07 审计覆盖（TASK / TEAM / IAM）：真组合根 + 真 scs 会话 + 真 PostgreSQL。
//
// 每个管理写都断言 ops.operation_logs **恰好新增 1 行**（action + target_id 精确
// 匹配），actor_id / actor_name / actor_role 来自真实 session→IAM 解析，request_id
// 与请求头 X-Request-ID 精确一致；detail 用严格允许键集合校验。
//
// 团队治理按 Lead 裁决保留两套 action 名：组长路径 team.*，既有管理员路径
// admin.team.*（前端 action 过滤兼容），两条路径都必须在测试里覆盖。

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// TASK：建任务 / 修改 / 归档 / 人工确认（matrix C6~C9）
// ---------------------------------------------------------------------------

func TestW5AuditTask(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	teacher := stack.newClient("teacher")
	teacherCSRF := teacher.login("w4_teacher", w4Password)

	now := time.Now().UTC().Truncate(time.Second)
	createBody := w4CreateTaskRequest{
		Title:       "W5-07 审计任务",
		Description: "审计覆盖：create/update/archive/manual_check",
		StartAt:     now.Add(-1 * time.Hour).Format(time.RFC3339),
		DueAt:       now.Add(24 * time.Hour).Format(time.RFC3339),
		Targets:     []w4CreateTarget{{Type: "CLASS", TargetID: fx.classAdmin}},
		Items:       []w4CreateItem{{Type: "MANUAL", ManualTitle: "审计人工项"}},
	}
	traceCreate := "w5audit-task-create"
	status, headers, payload := teacher.requestWithTrace(t, http.MethodPost, "/api/tasks", createBody, teacherCSRF, traceCreate)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/tasks")
	assertW4Schema(t, "postTask", status, headers, payload)
	task := decodeW4JSON[taskJSON](t, payload)
	w5RequireAudit(t, conn, "task.create", task.ID, fx.teacher, "W4 教师", "TEACHER", traceCreate, "items", "targets")
	if len(task.Items) != 1 {
		t.Fatalf("task items = %d, want 1", len(task.Items))
	}

	// 人工确认（MANUAL 项）：教师确认学生甲。
	traceCheck := "w5audit-task-check"
	checkBody := map[string]any{"item_id": task.Items[0].ID, "user_id": fx.studentOne, "checked": true}
	status, headers, payload = teacher.requestWithTrace(t, http.MethodPost, "/api/tasks/"+task.ID+"/checks", checkBody, teacherCSRF, traceCheck)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/tasks/{id}/checks")
	assertW4Schema(t, "postTaskCheck", status, headers, payload)
	checkDetail := w5RequireAudit(t, conn, "task.manual_check", task.ID, fx.teacher, "W4 教师", "TEACHER", traceCheck, "itemId", "userId", "checked")
	var checkParsed map[string]any
	if err := json.Unmarshal([]byte(checkDetail), &checkParsed); err != nil {
		t.Fatalf("decode manual_check detail: %v", err)
	}
	if checkParsed["userId"] != fx.studentOne || checkParsed["checked"] != true {
		t.Fatalf("manual_check detail = %v, want userId=%s checked=true", checkParsed, fx.studentOne)
	}

	// 修改 = 旧任务归档 + 新建（task.update 指向新任务，detail 记旧任务 id）。
	traceUpdate := "w5audit-task-update"
	updateBody := createBody
	updateBody.Title = "W5-07 审计任务（改）"
	status, headers, payload = teacher.requestWithTrace(t, http.MethodPatch, "/api/tasks/"+task.ID, updateBody, teacherCSRF, traceUpdate)
	requireW4Status(t, status, payload, http.StatusCreated, "PATCH /api/tasks/{id}")
	assertW4Schema(t, "patchTask", status, headers, payload)
	var updated struct {
		Task           taskJSON `json:"task"`
		ArchivedTaskID string   `json:"archived_task_id"`
	}
	if err := json.Unmarshal(payload, &updated); err != nil {
		t.Fatalf("decode task update: %v", err)
	}
	if updated.ArchivedTaskID != task.ID {
		t.Fatalf("archived_task_id = %q, want %q", updated.ArchivedTaskID, task.ID)
	}
	updateDetail := w5RequireAudit(t, conn, "task.update", updated.Task.ID, fx.teacher, "W4 教师", "TEACHER", traceUpdate, "archivedTaskId")
	if !json.Valid([]byte(updateDetail)) || updateDetail == "" {
		t.Fatalf("task.update detail is invalid: %s", updateDetail)
	}

	// 归档新任务 → task.archive（detail 为空对象）。
	traceArchive := "w5audit-task-archive"
	status, headers, payload = teacher.requestWithTrace(t, http.MethodPost, "/api/tasks/"+updated.Task.ID+"/archive", nil, teacherCSRF, traceArchive)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/tasks/{id}/archive")
	assertW4Schema(t, "postTaskArchive", status, headers, payload)
	w5RequireAudit(t, conn, "task.archive", updated.Task.ID, fx.teacher, "W4 教师", "TEACHER", traceArchive)
}

// ---------------------------------------------------------------------------
// TEAM：建队 / 审批 / 改名 / 转让 / 踢人 / 解散（matrix C10~C14 + team.create）
// ---------------------------------------------------------------------------

func TestW5AuditTeam(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	leader := stack.newClient("leader")
	leaderCSRF := leader.login("w4_leader", w4Password)
	applicant := stack.newClient("applicant")
	applicantCSRF := applicant.login("w4_applicant", w4Password)
	admin := stack.newClient("admin")
	adminCSRF := admin.login("w4_admin", w4Password)

	// ---- C10 前置 + 补充点：建队 → team.create
	teamName := "W5-07-审计战队"
	traceCreate := "w5audit-team-create"
	status, headers, payload := leader.requestWithTrace(t, http.MethodPost, "/api/teams",
		map[string]any{"name": teamName, "intro": "审计链路"}, leaderCSRF, traceCreate)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/teams")
	assertW4Schema(t, "postTeam", status, headers, payload)
	team := decodeW4JSON[teamJSON](t, payload)
	w5RequireAudit(t, conn, "team.create", team.ID, fx.leader, "W4 组长", "STUDENT", traceCreate, "teamId")

	// 申请 → 组长审批（C10）：team.application.review。
	status, headers, payload = applicant.request(http.MethodPost, "/api/team-applications",
		map[string]any{"team_id": team.ID, "reason": "想参加训练"}, applicantCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/team-applications")
	application := decodeW4JSON[applicationJSON](t, payload)
	traceReview := "w5audit-team-review"
	status, headers, payload = leader.requestWithTrace(t, http.MethodPatch,
		"/api/team-applications/"+application.ID, map[string]any{"decision": "APPROVE"}, leaderCSRF, traceReview)
	requireW4Status(t, status, payload, http.StatusOK, "PATCH /api/team-applications/{id}")
	assertW4Schema(t, "patchTeamApplication", status, headers, payload)
	reviewDetail := w5RequireAudit(t, conn, "team.application.review", application.ID,
		fx.leader, "W4 组长", "STUDENT", traceReview, "applicationId", "decision")
	if !containsJSONString(t, reviewDetail, "decision", "APPROVED") {
		t.Fatalf("team.application.review detail = %s, want decision=APPROVED", reviewDetail)
	}

	// C14 改名：组长 team.update；管理员 admin.team.update（既有 action 名保留）。
	traceLeaderUpdate := "w5audit-team-update-leader"
	status, headers, payload = leader.requestWithTrace(t, http.MethodPatch, "/api/teams/"+team.ID,
		map[string]any{"intro": "组长改的简介"}, leaderCSRF, traceLeaderUpdate)
	requireW4Status(t, status, payload, http.StatusOK, "PATCH /api/teams/{id} (leader)")
	assertW4Schema(t, "patchTeam", status, headers, payload)
	leaderUpdateDetail := w5RequireAudit(t, conn, "team.update", team.ID,
		fx.leader, "W4 组长", "STUDENT", traceLeaderUpdate, "teamId", "fields")
	if !containsJSONString(t, leaderUpdateDetail, "fields", "intro") {
		t.Fatalf("team.update fields = %s, want intro", leaderUpdateDetail)
	}
	traceAdminUpdate := "w5audit-team-update-admin"
	status, headers, payload = admin.requestWithTrace(t, http.MethodPatch, "/api/teams/"+team.ID,
		map[string]any{"announcement": "管理员改的公告"}, adminCSRF, traceAdminUpdate)
	requireW4Status(t, status, payload, http.StatusOK, "PATCH /api/teams/{id} (admin)")
	assertW4Schema(t, "patchTeam", status, headers, payload)
	w5RequireAudit(t, conn, "admin.team.update", team.ID,
		fx.admin, "W4 管理员", "ADMIN", traceAdminUpdate, "teamId", "fields")

	// C12 转让：组长 → 申请人（team.owner.transfer），管理员再转回（admin.team.owner.transfer）。
	traceLeaderTransfer := "w5audit-team-transfer-leader"
	status, headers, payload = leader.requestWithTrace(t, http.MethodPost, "/api/team-ownership-transfers",
		map[string]any{"team_id": team.ID, "to_user_id": fx.applicant}, leaderCSRF, traceLeaderTransfer)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/team-ownership-transfers (leader)")
	assertW4Schema(t, "postTeamOwnershipTransfer", status, headers, payload)
	w5RequireAudit(t, conn, "team.owner.transfer", team.ID,
		fx.leader, "W4 组长", "STUDENT", traceLeaderTransfer, "teamId", "leaderId")
	traceAdminTransfer := "w5audit-team-transfer-admin"
	status, headers, payload = admin.requestWithTrace(t, http.MethodPost, "/api/team-ownership-transfers",
		map[string]any{"team_id": team.ID, "to_user_id": fx.leader}, adminCSRF, traceAdminTransfer)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/team-ownership-transfers (admin)")
	assertW4Schema(t, "postTeamOwnershipTransfer", status, headers, payload)
	w5RequireAudit(t, conn, "admin.team.owner.transfer", team.ID,
		fx.admin, "W4 管理员", "ADMIN", traceAdminTransfer, "teamId", "leaderId")

	// C11 踢人：组长踢申请人（team.member.remove）。
	traceLeaderKick := "w5audit-team-kick-leader"
	status, headers, payload = leader.requestWithTrace(t, http.MethodDelete,
		"/api/teams/"+team.ID+"/members/"+fx.applicant, nil, leaderCSRF, traceLeaderKick)
	requireW4Status(t, status, payload, http.StatusNoContent, "DELETE /api/teams/{id}/members/{userId} (leader)")
	w5RequireAudit(t, conn, "team.member.remove", team.ID,
		fx.leader, "W4 组长", "STUDENT", traceLeaderKick, "teamId", "userId")

	// 重新申请/审批后，管理员踢人（admin.team.member.remove）。
	status, _, payload = applicant.request(http.MethodPost, "/api/team-applications",
		map[string]any{"team_id": team.ID}, applicantCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/team-applications (re-apply)")
	reapplication := decodeW4JSON[applicationJSON](t, payload)
	status, _, payload = leader.request(http.MethodPatch, "/api/team-applications/"+reapplication.ID,
		map[string]any{"decision": "APPROVE"}, leaderCSRF)
	requireW4Status(t, status, payload, http.StatusOK, "PATCH /api/team-applications/{id} (re-approve)")
	traceAdminKick := "w5audit-team-kick-admin"
	status, _, payload = admin.requestWithTrace(t, http.MethodDelete,
		"/api/teams/"+team.ID+"/members/"+fx.applicant, nil, adminCSRF, traceAdminKick)
	requireW4Status(t, status, payload, http.StatusNoContent, "DELETE /api/teams/{id}/members/{userId} (admin)")
	w5RequireAudit(t, conn, "admin.team.member.remove", team.ID,
		fx.admin, "W4 管理员", "ADMIN", traceAdminKick, "teamId", "userId")

	// C13 解散：管理员解散（admin.team.disband），组长另建一队后自行解散（team.disband）。
	traceAdminDisband := "w5audit-team-disband-admin"
	status, headers, payload = admin.requestWithTrace(t, http.MethodPost, "/api/teams/"+team.ID+"/disband",
		map[string]any{"confirm_name": teamName}, adminCSRF, traceAdminDisband)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/teams/{id}/disband (admin)")
	assertW4Schema(t, "postTeamDisband", status, headers, payload)
	w5RequireAudit(t, conn, "admin.team.disband", team.ID,
		fx.admin, "W4 管理员", "ADMIN", traceAdminDisband, "teamId", "memberCount")

	secondName := "W5-07-审计二队"
	status, _, payload = leader.request(http.MethodPost, "/api/teams", map[string]any{"name": secondName}, leaderCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/teams (second)")
	secondTeam := decodeW4JSON[teamJSON](t, payload)
	traceLeaderDisband := "w5audit-team-disband-leader"
	status, headers, payload = leader.requestWithTrace(t, http.MethodPost, "/api/teams/"+secondTeam.ID+"/disband",
		map[string]any{"confirm_name": secondName}, leaderCSRF, traceLeaderDisband)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/teams/{id}/disband (leader)")
	assertW4Schema(t, "postTeamDisband", status, headers, payload)
	w5RequireAudit(t, conn, "team.disband", secondTeam.ID,
		fx.leader, "W4 组长", "STUDENT", traceLeaderDisband, "teamId", "memberCount")
}

// ---------------------------------------------------------------------------
// IAM：管理员改角色/状态 + 重置密码（matrix A1/A2）
// ---------------------------------------------------------------------------

func TestW5AuditIAMAdminUsers(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	admin := stack.newClient("admin")
	adminCSRF := admin.login("w4_admin", w4Password)

	// A1 · PATCH /api/users/{id}（状态）→ iam.user.update_role_status
	traceStatus := "w5audit-iam-status"
	status, headers, payload := admin.requestWithTrace(t, http.MethodPatch, "/api/users/"+fx.studentTwo,
		map[string]any{"status": "DISABLED"}, adminCSRF, traceStatus)
	requireW4Status(t, status, payload, http.StatusOK, "PATCH /api/users/{id}")
	assertW4Schema(t, "patchUser", status, headers, payload)
	statusDetail := w5RequireAudit(t, conn, "iam.user.update_role_status", fx.studentTwo,
		fx.admin, "W4 管理员", "ADMIN", traceStatus, "fromRole", "toRole", "fromStatus", "toStatus")
	if !containsJSONString(t, statusDetail, "fromStatus", "ACTIVE") ||
		!containsJSONString(t, statusDetail, "toStatus", "DISABLED") {
		t.Fatalf("iam.user.update_role_status detail = %s, want ACTIVE->DISABLED", statusDetail)
	}

	// A2 · POST /api/users/{id}/password-resets → iam.password.reset（detail 为空）
	traceReset := "w5audit-iam-reset"
	status, headers, payload = admin.requestWithTrace(t, http.MethodPost,
		"/api/users/"+fx.studentTwo+"/password-resets", nil, adminCSRF, traceReset)
	requireW4Status(t, status, payload, http.StatusOK, "POST /api/users/{id}/password-resets")
	assertW4Schema(t, "postUserPasswordReset", status, headers, payload)
	w5RequireAudit(t, conn, "iam.password.reset", fx.studentTwo,
		fx.admin, "W4 管理员", "ADMIN", traceReset)
}
