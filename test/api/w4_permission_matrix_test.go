package api_test

// W4-12 权限矩阵 HTTP 级 · TASK（真实路由 + 真 PG + 真 session/CSRF）。
//
// 覆盖 Lead 指定的 TASK 1~4 关键格：
//   POST /api/tasks（学生只给自己 / 助教本班 / 教师 / 管理员 / 匿名 401 / 无 CSRF 403）
//   POST /api/tasks/{id}/archive（创建者 200 / 无关学生 403 / 管理员 200 / 重复 409）
//   POST /api/tasks/{id}/checks（学生 403 / 助教本班 200 / 跨班 403 / 教师 200 / 管理员 200 / 非 MANUAL 422）
//   GET  /api/tasks/{id}/statistics（创建者 200 / 无关学生 403 / 助教跨班 403 / 教师 200 / 管理员 200）
//   GET  /api/task-targets/CLASS/{id}/summary（本班学生 200 / 无关学生 403 / 教师 200 / 不存在 404 / 匿名 401）
//
// 契约来源：api/openapi/private.yaml 的 tasks / checks / target summary 描述；
// 08 §0.1（权限矩阵）、§2.11。断言均为真实 HTTP 状态码 + problem code。

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestW4PermissionTaskHTTP 是 TASK 域的 4 角色 HTTP 权限矩阵。
func TestW4PermissionTaskHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "W4 TASK 权限矩阵 HTTP")
	f := newW4PermFixture(t)

	var (
		selfTaskID    string
		selfItems     map[string]string
		classTaskID   string
		classItems    map[string]string
		electiveTask  string
		electiveItems map[string]string
	)

	t.Run("T1 create task permissions", func(t *testing.T) {
		// 学生只能布置给自己：USER 自己 → 201（学生不能创建 MANUAL 项，只用 PROBLEM）。
		selfTaskID, selfItems = f.createTask(t, "leader", "W4 个人任务",
			[]map[string]any{w4UserTarget(f.users.leader)},
			[]map[string]any{w4ProblemItem()})
		if len(selfItems) != 1 || selfItems["PROBLEM"] == "" {
			t.Fatalf("self task items = %v, want PROBLEM", selfItems)
		}
		// 学生指定 CLASS → 403。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/tasks",
			w4TaskRequest("W4 学生越权班级", []map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 助教负责选班 E1：指定 E1 → 201；指定 E2 → 403。
		asstTask, asstItems := f.createTask(t, "assistant", "W4 助教本班任务",
			[]map[string]any{w4ClassTarget(f.elective)}, []map[string]any{w4ManualItem()})
		_ = asstTask
		_ = asstItems
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/tasks",
			w4TaskRequest("W4 助教跨班任务", []map[string]any{w4ClassTarget(f.elective2)}, []map[string]any{w4ManualItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 教师/管理员指定班级 → 201。
		classTaskID, classItems = f.createTask(t, "teacher", "W4 教师班级任务",
			[]map[string]any{w4ClassTarget(f.classA)},
			[]map[string]any{w4ManualItem(), w4ProblemItem()})
		if len(classItems) != 2 {
			t.Fatalf("class task items = %v, want MANUAL+PROBLEM", classItems)
		}
		adminTask, _ := f.createTask(t, "admin", "W4 管理员班级任务",
			[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()})
		_ = adminTask

		// 匿名 POST → 401（匿名不安全请求由 CSRF 放行到鉴权层）。
		resp, payload = f.doAnonymous(t, http.MethodPost, "/api/tasks",
			w4TaskRequest("W4 匿名任务", []map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ManualItem()}))
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

		// 有会话但缺 X-CSRF-Token → 403 CSRF_FAILED（双提交保护第一层）。
		resp, payload = f.doWithoutCSRF(t, "leader", http.MethodPost, "/api/tasks",
			w4TaskRequest("W4 缺 CSRF 任务", []map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
		// 带错误 token → 403 CSRF_FAILED（第二层双提交保护）。
		resp, payload = f.doWithBadCSRF(t, "leader", http.MethodPost, "/api/tasks",
			w4TaskRequest("W4 错误 CSRF 任务", []map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
	})

	t.Run("T2 checks permissions", func(t *testing.T) {
		manualItem := classItems["MANUAL"]
		problemItem := classItems["PROBLEM"]
		if manualItem == "" || problemItem == "" {
			t.Fatalf("class task items incomplete: %v", classItems)
		}
		checkBody := func(itemID string) map[string]any {
			return map[string]any{"item_id": itemID, "user_id": f.users.leader, "checked": true}
		}

		// 学生 → 403。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/tasks/"+classTaskID+"/checks", checkBody(manualItem))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 助教本班（leader 属选班 E1）→ 200。
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/tasks/"+classTaskID+"/checks", checkBody(manualItem))
		requireW4Status(t, resp, payload, http.StatusOK)

		// 教师、管理员 → 200。
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/tasks/"+classTaskID+"/checks", checkBody(manualItem))
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		// 非 MANUAL 题项 → 422（教师也无法人工确认 PROBLEM 项）。
		resp, payload = f.doAs(t, "teacher", http.MethodPost, "/api/tasks/"+classTaskID+"/checks", checkBody(problemItem))
		requireW4Problem(t, resp, payload, http.StatusUnprocessableEntity, "UNPROCESSABLE")

		// 助教跨班：任务布置到选班 E2，被确认的 other 属于 E2 → 403。
		crossTaskID, crossItems := f.createTask(t, "teacher", "W4 跨班任务",
			[]map[string]any{w4ClassTarget(f.elective2)}, []map[string]any{w4ManualItem()})
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/tasks/"+crossTaskID+"/checks", map[string]any{
			"item_id": crossItems["MANUAL"], "user_id": f.users.other, "checked": true,
		})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	})

	t.Run("T3 statistics permissions", func(t *testing.T) {
		// 创建者 → 200；无关学生 → 403；教师/管理员 → 200；匿名 → 401。
		resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/tasks/"+selfTaskID+"/statistics", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/tasks/"+selfTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/tasks/"+selfTaskID+"/statistics", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAnonymous(t, http.MethodGet, "/api/tasks/"+selfTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")

		// 教师创建的行政班任务：教师/管理员 200；助教（任务班不是 E1）403；学生 403。
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAs(t, "assistant", http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 教师创建、目标为助教选班 E1 的任务：助教 200。
		electiveTask, electiveItems = f.createTask(t, "teacher", "W4 助教选班任务",
			[]map[string]any{w4ClassTarget(f.elective)}, []map[string]any{w4ManualItem()})
		_ = electiveItems
		resp, payload = f.doAs(t, "assistant", http.MethodGet, "/api/tasks/"+electiveTask+"/statistics", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	})

	t.Run("T4 target summary permissions", func(t *testing.T) {
		path := "/api/task-targets/CLASS/" + f.classA + "/summary"
		// 本班学生 → 200；无关学生 → 403；教师 → 200。
		resp, payload := f.doAs(t, "leader", http.MethodGet, path, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "other", http.MethodGet, path, nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "teacher", http.MethodGet, path, nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		// 不存在的班级 → 404；匿名 → 401。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/task-targets/CLASS/"+uuid.NewString()+"/summary", nil)
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")
		resp, payload = f.doAnonymous(t, http.MethodGet, path, nil)
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	})

	t.Run("T5 archive permissions", func(t *testing.T) {
		// 创建者归档 → 200；重复归档 → 409。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/tasks/"+selfTaskID+"/archive", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/tasks/"+selfTaskID+"/archive", nil)
		requireW4Problem(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION")

		// 无关学生归档别人的任务 → 403。
		otherTask, _ := f.createTask(t, "leader", "W4 别人的任务",
			[]map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()})
		resp, payload = f.doAs(t, "other", http.MethodPost, "/api/tasks/"+otherTask+"/archive", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// 管理员归档别人的任务 → 200。
		adminTask, _ := f.createTask(t, "leader", "W4 管理员归档任务",
			[]map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()})
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/tasks/"+adminTask+"/archive", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	})
}

// w4TaskRequest builds the TaskCreateRequest body.
func w4TaskRequest(title string, targets, items []map[string]any) map[string]any {
	return map[string]any{
		"title": title, "start_at": "2026-03-02T00:00:00Z", "due_at": "2026-03-09T00:00:00Z",
		"targets": targets, "items": items,
	}
}
