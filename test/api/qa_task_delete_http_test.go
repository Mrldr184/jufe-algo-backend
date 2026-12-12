package api_test

// 独立验证（t5）· 任务硬删除的 HTTP 契约、权限矩阵、级联与审计。
//
// 真实二进制（cmd/server serve）+ 真 PostgreSQL + 真会话/CSRF。期望来源：
//   - private.yaml#deleteTask（confirm_title 必填、204、404、422、**无 409**）；
//   - 01b §6（权限：创建者本人或 ADMIN；助教/教师仅本人创建；ARCHIVED 可删）、§7.3（错误码）；
//   - 08 §2.11 / §2.15-2（导出引用与 TARGET_UNAVAILABLE 兜底）。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"jufe-algo/test/contractkit"
)

// qaTaskChildRows counts the rows of one task-owned child table.
func (f *w4PermFixture) qaTaskChildRows(t *testing.T, table, taskID string) int {
	t.Helper()
	queries := map[string]string{
		"task.task_items":    "SELECT count(*) FROM task.task_items WHERE task_id=$1::uuid",
		"task.task_targets":  "SELECT count(*) FROM task.task_targets WHERE task_id=$1::uuid",
		"task.task_checks":   "SELECT count(*) FROM task.task_checks WHERE task_id=$1::uuid",
		"task.task_archives": "SELECT count(*) FROM task.task_archives WHERE task_id=$1::uuid",
	}
	query, ok := queries[table]
	if !ok {
		t.Fatalf("qaTaskChildRows: unexpected table %q", table)
	}
	var count int
	if err := f.conn.QueryRow(context.Background(), query, taskID).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

// qaTaskDeleteAudits loads the task.delete audit rows for one task.
func qaTaskDeleteAudits(t *testing.T, conn *pgx.Conn, taskID string) []apiAuditRow {
	t.Helper()
	rows, err := conn.Query(context.Background(), `
SELECT actor_id::text, actor_name, actor_role, request_id, coalesce(detail::text,'')
FROM ops.operation_logs WHERE action = 'task.delete' AND target_id = $1
ORDER BY created_at, id`, taskID)
	if err != nil {
		t.Fatalf("query task.delete audit: %v", err)
	}
	defer rows.Close()
	var out []apiAuditRow
	for rows.Next() {
		var row apiAuditRow
		if err := rows.Scan(&row.ActorID, &row.ActorName, &row.ActorRole, &row.RequestID, &row.Detail); err != nil {
			t.Fatalf("scan task.delete audit: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate task.delete audit: %v", err)
	}
	return out
}

// qaDeleteTask sends DELETE /api/tasks/{id} with confirm_title as the session role.
func (f *w4PermFixture) qaDeleteTask(t *testing.T, key, taskID, confirmTitle string) (*http.Response, []byte) {
	t.Helper()
	return f.doAs(t, key, http.MethodDelete, "/api/tasks/"+taskID+"?confirm_title="+urlQueryEscape(confirmTitle), nil)
}

// urlQueryEscape keeps the fixture readable: titles are ASCII in these tests.
func urlQueryEscape(value string) string {
	replacer := strings.NewReplacer(" ", "%20", "+", "%2B", "&", "%26", "#", "%23")
	return replacer.Replace(value)
}

// TestQADeleteTaskHTTPContract covers the contract, permission matrix, cascade and
// the audit summary of the hard delete.
func TestQADeleteTaskHTTPContract(t *testing.T) {
	f := newW4PermFixture(t)
	doc := qaE2ESpec(t)

	taskID, items := f.createTask(t, "teacher", "QA-DELETE-1",
		[]map[string]any{w4ClassTarget(f.classA)},
		[]map[string]any{w4ManualItem(), w4ProblemItem()})
	manualItemID := items["MANUAL"]
	if manualItemID == "" {
		t.Fatal("created task has no MANUAL item")
	}
	// 一条人工确认（task_checks 是任务侧唯一的人为数据，删除必须一并消失）。
	resp, payload := f.doAs(t, "teacher", http.MethodPost, "/api/tasks/"+taskID+"/checks", map[string]any{
		"item_id": manualItemID, "user_id": f.users.leader, "checked": true,
	})
	requireW4Status(t, resp, payload, http.StatusOK)
	if got := f.qaTaskChildRows(t, "task.task_items", taskID); got != 2 {
		t.Fatalf("items before delete = %d, want 2", got)
	}
	for _, table := range []string{"task.task_targets", "task.task_checks"} {
		if got := f.qaTaskChildRows(t, table, taskID); got != 1 {
			t.Fatalf("%s before delete = %d, want 1", table, got)
		}
	}

	// 缺 confirm_title → 400 INVALID_ARGUMENT（生成路由的绑定错误 → problem+json）。
	resp, payload = f.doAs(t, "teacher", http.MethodDelete, "/api/tasks/"+taskID, nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	if err := contractkit.CheckProblem(doc, "deleteTask", http.StatusBadRequest, resp.Header, payload, "INVALID_ARGUMENT"); err != nil {
		t.Fatalf("400 body violates the contract: %v", err)
	}
	// 标题不符 → 422，任务不动。
	resp, payload = f.qaDeleteTask(t, "teacher", taskID, "QA-DELETE-1-wrong")
	requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	if err := contractkit.CheckProblem(doc, "deleteTask", http.StatusUnprocessableEntity, resp.Header, payload, "UNPROCESSABLE"); err != nil {
		t.Fatalf("422 body violates the contract: %v", err)
	}
	resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/tasks/"+taskID, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	// 匿名 → 401；缺 CSRF → 403 CSRF_FAILED。
	resp, payload = f.doAnonymous(t, http.MethodDelete, "/api/tasks/"+taskID+"?confirm_title=QA-DELETE-1", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	resp, payload = f.doWithoutCSRF(t, "teacher", http.MethodDelete, "/api/tasks/"+taskID+"?confirm_title=QA-DELETE-1", nil)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
	// 非创建者（同班学生）→ 403，且错误体不得泄露任务标题（先鉴权再比标题）。
	resp, payload = f.qaDeleteTask(t, "member", taskID, "QA-DELETE-1")
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	if strings.Contains(string(payload), "QA-DELETE-1") {
		t.Fatalf("403 body leaks the task title: %s", payload)
	}
	if err := contractkit.CheckProblem(doc, "deleteTask", http.StatusForbidden, resp.Header, payload, "PERMISSION_DENIED"); err != nil {
		t.Fatalf("403 body violates the contract: %v", err)
	}

	// 成功：204 无响应体。
	resp, payload = f.qaDeleteTask(t, "teacher", taskID, "QA-DELETE-1")
	requireW4Status(t, resp, payload, http.StatusNoContent)
	if len(payload) != 0 {
		t.Fatalf("204 must have an empty body, got %q", payload)
	}
	if err := contractkit.CheckResponse(doc, "deleteTask", http.StatusNoContent, resp.Header, payload); err != nil {
		t.Fatalf("204 response violates the contract: %v", err)
	}
	// 级联：items / targets / checks / archives 全 0。
	for _, table := range []string{"task.task_items", "task.task_targets", "task.task_checks", "task.task_archives"} {
		if got := f.qaTaskChildRows(t, table, taskID); got != 0 {
			t.Fatalf("%s after delete = %d, want 0", table, got)
		}
	}
	// 删后 404；重复删除 404（硬删除不做 204 幂等）。
	resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/tasks/"+taskID, nil)
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	resp, payload = f.qaDeleteTask(t, "teacher", taskID, "QA-DELETE-1")
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
	if err := contractkit.CheckProblem(doc, "deleteTask", http.StatusNotFound, resp.Header, payload, "NOT_FOUND"); err != nil {
		t.Fatalf("404 body violates the contract: %v", err)
	}

	// 审计：一条 task.delete，detail 带删除前摘要（标题/状态/items+targets+checks 计数）。
	audits := qaTaskDeleteAudits(t, f.conn, taskID)
	if len(audits) != 1 {
		t.Fatalf("task.delete rows = %d, want 1", len(audits))
	}
	row := audits[0]
	if row.ActorName != "W4 教师" || row.ActorRole == nil || *row.ActorRole != "TEACHER" {
		t.Fatalf("audit attribution = %+v", row)
	}
	var detail struct {
		Title  string `json:"title"`
		Status string `json:"status"`
		Counts struct {
			Items   int `json:"items"`
			Targets int `json:"targets"`
			Checks  int `json:"checks"`
		} `json:"counts"`
	}
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("audit detail is not JSON: %v (%s)", err, row.Detail)
	}
	if detail.Title != "QA-DELETE-1" || detail.Status != "ACTIVE" {
		t.Fatalf("audit detail = %s, want the deleted title and status", row.Detail)
	}
	if detail.Counts.Items != 2 || detail.Counts.Targets != 1 || detail.Counts.Checks != 1 {
		t.Fatalf("audit counts = %+v, want items=2 targets=1 checks=1", detail.Counts)
	}
	if strings.Contains(row.Detail, "w4_perm_leader") || strings.Contains(row.Detail, "@") {
		t.Fatalf("audit detail leaks member identity: %s", row.Detail)
	}
}

// TestQADeleteTaskPermissionsAndArchived covers 01b §6：四角色 × 归档任务。
func TestQADeleteTaskPermissionsAndArchived(t *testing.T) {
	f := newW4PermFixture(t)

	// 教师建的任务：助教/其他学生 403；ADMIN 任意 204。
	teacherTask, _ := f.createTask(t, "teacher", "QA-PERM-TEACHER",
		[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()})
	resp, payload := f.qaDeleteTask(t, "assistant", teacherTask, "QA-PERM-TEACHER")
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.qaDeleteTask(t, "other", teacherTask, "QA-PERM-TEACHER")
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.qaDeleteTask(t, "admin", teacherTask, "QA-PERM-TEACHER")
	requireW4Status(t, resp, payload, http.StatusNoContent)

	// 助教建的任务：教师（非创建者）403；助教本人 204（助教只有 Self，没有班级范围谓词）。
	assistantTask, _ := f.createTask(t, "assistant", "QA-PERM-ASSISTANT",
		[]map[string]any{w4ClassTarget(f.elective)}, []map[string]any{w4ManualItem()})
	resp, payload = f.qaDeleteTask(t, "teacher", assistantTask, "QA-PERM-ASSISTANT")
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.qaDeleteTask(t, "assistant", assistantTask, "QA-PERM-ASSISTANT")
	requireW4Status(t, resp, payload, http.StatusNoContent)

	// 学生建的个人任务：同班同学 403；创建者本人 204。
	// 题项必须是学生能创建的类型：MANUAL 是 staff-only（08 §2.11），
	// 而题项类型与「创建者可删」的权限断言无关，故这里用 PROBLEM。
	studentTask, _ := f.createTask(t, "leader", "QA-PERM-STUDENT",
		[]map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()})
	resp, payload = f.qaDeleteTask(t, "member", studentTask, "QA-PERM-STUDENT")
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	resp, payload = f.qaDeleteTask(t, "leader", studentTask, "QA-PERM-STUDENT")
	requireW4Status(t, resp, payload, http.StatusNoContent)

	// ARCHIVED 任务可删：归档只写快照，删除连快照一起删（01b §6）。
	archivedTask, _ := f.createTask(t, "teacher", "QA-PERM-ARCHIVED",
		[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()})
	resp, payload = f.doAs(t, "teacher", http.MethodPost, "/api/tasks/"+archivedTask+"/archive", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if got := f.qaTaskChildRows(t, "task.task_archives", archivedTask); got != 1 {
		t.Fatalf("archive rows = %d, want 1", got)
	}
	resp, payload = f.qaDeleteTask(t, "teacher", archivedTask, "QA-PERM-ARCHIVED")
	requireW4Status(t, resp, payload, http.StatusNoContent)
	if got := f.qaTaskChildRows(t, "task.task_archives", archivedTask); got != 0 {
		t.Fatalf("archive rows after delete = %d, want 0 (no orphan snapshot)", got)
	}

	// 不存在的任务：404（不是 403，不泄露存在性之外的信息）。
	resp, payload = f.qaDeleteTask(t, "teacher", "0192f0c4-7a3b-7c4d-8e9f-00000000dead", "x")
	requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
}

// TestQADeleteTaskExportReference covers 01b §4.2：导出只存 id，删任务后重新发起被拒。
func TestQADeleteTaskExportReference(t *testing.T) {
	f := newW4PermFixture(t)

	taskID, _ := f.createTask(t, "teacher", "QA-EXPORT-TASK",
		[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()})

	resp, payload := f.qaDoWithHeaders(t, "teacher", http.MethodPost, "/api/export-jobs", map[string]any{
		"target_type": "TASK", "target_id": taskID, "format": "CSV",
	}, map[string]string{"Idempotency-Key": "qa-task-delete-export-1"})
	requireW4Status(t, resp, payload, http.StatusAccepted)
	location := resp.Header.Get("Location")
	if location == "" {
		t.Fatalf("export create must return Location; headers=%v", resp.Header)
	}
	var created struct {
		ID         string `json:"id"`
		TargetType string `json:"target_type"`
		TargetID   string `json:"target_id"`
	}
	if err := json.Unmarshal(payload, &created); err != nil {
		t.Fatalf("decode export job: %v (%s)", err, payload)
	}
	if created.TargetType != "TASK" || created.TargetID != taskID {
		t.Fatalf("export job target = %s/%s", created.TargetType, created.TargetID)
	}

	// 删任务：已有导出作业行保留（只存 target_id，不 join 标题）。
	resp, payload = f.qaDeleteTask(t, "teacher", taskID, "QA-EXPORT-TASK")
	requireW4Status(t, resp, payload, http.StatusNoContent)

	// 重新发起导出：目标不存在 → 403 PERMISSION_DENIED（不泄露存在性）。
	resp, payload = f.qaDoWithHeaders(t, "teacher", http.MethodPost, "/api/export-jobs", map[string]any{
		"target_type": "TASK", "target_id": taskID, "format": "CSV",
	}, map[string]string{"Idempotency-Key": "qa-task-delete-export-2"})
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

	// 台账仍能读出该作业，target_id 指向已删任务（前端因此不会出现空白任务名）。
	resp, payload = f.doAs(t, "teacher", http.MethodGet, "/api/export-jobs?limit=100", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page struct {
		Items []struct {
			ID         string  `json:"id"`
			TargetType string  `json:"target_type"`
			TargetID   *string `json:"target_id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode export page: %v (%s)", err, payload)
	}
	found := false
	for _, item := range page.Items {
		if item.ID != created.ID {
			continue
		}
		found = true
		if item.TargetType != "TASK" || item.TargetID == nil || *item.TargetID != taskID {
			t.Fatalf("ledger row = %+v, want TASK/%s", item, taskID)
		}
	}
	if !found {
		t.Fatalf("export job %s missing from the ledger after the task was deleted", created.ID)
	}
}
