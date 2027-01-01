package api_test

// 权限矩阵 HTTP 级 · TASK（真实路由 + 真 PG + 真 session/CSRF）。
//
// 覆盖 TASK 关键格：
//   POST /api/tasks（学生只给自己 / 助教本班 / 教师 / 管理员 / 匿名 401 / 无 CSRF 403）
//   POST /api/tasks/{id}/archive（创建者 200 / 无关学生 403 / 管理员 200 / 重复 409）
//   POST /api/tasks/{id}/checks（学生 403 / 助教本班 200 / 跨班 403 / 教师 200 / 管理员 200 / 非 MANUAL 422）
//   GET  /api/tasks/{id}/statistics（创建者 200 / 无关学生 403 / 助教跨班 403 / 教师 200 / 管理员 200）
//   GET  /api/task-targets/CLASS/{id}/summary（本班学生 200 / 无关学生 403 / 教师 200 / 不存在 404 / 匿名 401）
//
// 契约来源：api/openapi/private.yaml 的 tasks / checks / target summary 描述；
// 《权限与可见性》（权限矩阵）。断言均为真实 HTTP 状态码 + problem code。

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestPermissionMatrixTaskHTTP 是 TASK 域的 4 角色 HTTP 权限矩阵。
func TestPermissionMatrixTaskHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "TASK 权限矩阵 HTTP")
	f := newPermFixture(t)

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
		selfTaskID, selfItems = f.createTask(t, "leader", "权限个人任务",
			[]map[string]any{taskUserTarget(f.users.leader)},
			[]map[string]any{taskProblemItem()})
		if len(selfItems) != 1 || selfItems["PROBLEM"] == "" {
			t.Fatalf("self task items = %v, want PROBLEM", selfItems)
		}
		f.call(t, "leader", http.MethodPost, "/api/tasks",
			taskRequest("权限学生越权班级", []map[string]any{taskClassTarget(f.classA)}, []map[string]any{taskManualItem()}),
			http.StatusForbidden, "PERMISSION_DENIED")

		// 助教布置任务与管理员同权（《权限与可见性》）：本班 E1 与任意班 E2 都能布置。
		_, _ = f.createTask(t, "assistant", "权限助教本班任务",
			[]map[string]any{taskClassTarget(f.elective)}, []map[string]any{taskManualItem()})
		_, crossClassItems := f.createTask(t, "assistant", "权限助教跨班任务",
			[]map[string]any{taskClassTarget(f.elective2)}, []map[string]any{taskManualItem()})
		if crossClassItems["MANUAL"] == "" {
			t.Fatalf("assistant cross-class items = %v, want MANUAL", crossClassItems)
		}

		// 教师/管理员指定班级 → 201。
		classTaskID, classItems = f.createTask(t, "teacher", "权限教师班级任务",
			[]map[string]any{taskClassTarget(f.classA)},
			[]map[string]any{taskManualItem(), taskProblemItem()})
		if len(classItems) != 2 {
			t.Fatalf("class task items = %v, want MANUAL+PROBLEM", classItems)
		}
		_, _ = f.createTask(t, "admin", "权限管理员班级任务",
			[]map[string]any{taskClassTarget(f.classA)}, []map[string]any{taskManualItem()})

		// 匿名 POST → 401（匿名不安全请求由 CSRF 放行到鉴权层）。
		f.call(t, "", http.MethodPost, "/api/tasks",
			taskRequest("权限匿名任务", []map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskManualItem()}),
			http.StatusUnauthorized, "UNAUTHENTICATED")

		// 有会话但缺/错 X-CSRF-Token → 403 CSRF_FAILED（双提交保护两层）。
		body := taskRequest("权限缺 CSRF 任务", []map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskProblemItem()})
		resp, payload := f.doWithoutCSRF(t, "leader", http.MethodPost, "/api/tasks", body)
		requireProblem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
		resp, payload = f.doWithBadCSRF(t, "leader", http.MethodPost, "/api/tasks", body)
		requireProblem(t, resp, payload, http.StatusForbidden, "CSRF_FAILED")
	})

	t.Run("T2 checks permissions", func(t *testing.T) {
		manualItem, problemItem := classItems["MANUAL"], classItems["PROBLEM"]
		if manualItem == "" || problemItem == "" {
			t.Fatalf("class task items incomplete: %v", classItems)
		}
		checkPath := "/api/tasks/" + classTaskID + "/checks"
		checkBody := func(itemID string) map[string]any {
			return map[string]any{"item_id": itemID, "user_id": f.users.leader, "checked": true}
		}
		f.checkCases(t, []permCase{
			{"student denied", "leader", http.MethodPost, checkPath, checkBody(manualItem), http.StatusForbidden, "PERMISSION_DENIED"},
			{"assistant in scope", "assistant", http.MethodPost, checkPath, checkBody(manualItem), http.StatusOK, ""},
			{"teacher", "teacher", http.MethodPost, checkPath, checkBody(manualItem), http.StatusOK, ""},
			{"admin", "admin", http.MethodPost, checkPath, checkBody(manualItem), http.StatusOK, ""},
			{"problem item is not manual", "teacher", http.MethodPost, checkPath, checkBody(problemItem), http.StatusUnprocessableEntity, "UNPROCESSABLE"},
		})

		// 助教跨班判分：任务布置到选班 E2、被确认的 other 属于 E2 → 200（与管理员同权）。
		crossTaskID, crossItems := f.createTask(t, "teacher", "权限跨班任务",
			[]map[string]any{taskClassTarget(f.elective2)}, []map[string]any{taskManualItem()})
		f.call(t, "assistant", http.MethodPost, "/api/tasks/"+crossTaskID+"/checks", map[string]any{
			"item_id": crossItems["MANUAL"], "user_id": f.users.other, "checked": true,
		}, http.StatusOK, "")
	})

	t.Run("T3 statistics permissions", func(t *testing.T) {
		selfStats := "/api/tasks/" + selfTaskID + "/statistics"
		f.checkCases(t, []permCase{
			{"creator", "leader", http.MethodGet, selfStats, nil, http.StatusOK, ""},
			{"unrelated student", "other", http.MethodGet, selfStats, nil, http.StatusForbidden, "PERMISSION_DENIED"},
			{"teacher", "teacher", http.MethodGet, selfStats, nil, http.StatusOK, ""},
			{"admin", "admin", http.MethodGet, selfStats, nil, http.StatusOK, ""},
			{"anonymous", "", http.MethodGet, selfStats, nil, http.StatusUnauthorized, "UNAUTHENTICATED"},
		})

		// 教师创建的行政班任务：教师/管理员/助教 200（助教与管理员同权）；学生 403。
		classStats := "/api/tasks/" + classTaskID + "/statistics"
		f.checkCases(t, []permCase{
			{"class teacher", "teacher", http.MethodGet, classStats, nil, http.StatusOK, ""},
			{"class admin", "admin", http.MethodGet, classStats, nil, http.StatusOK, ""},
			{"class assistant", "assistant", http.MethodGet, classStats, nil, http.StatusOK, ""},
			{"class student", "leader", http.MethodGet, classStats, nil, http.StatusForbidden, "PERMISSION_DENIED"},
		})

		// 教师创建、目标为助教选班 E1 的任务：助教 200。
		electiveTask, electiveItems = f.createTask(t, "teacher", "权限助教选班任务",
			[]map[string]any{taskClassTarget(f.elective)}, []map[string]any{taskManualItem()})
		_ = electiveItems
		f.call(t, "assistant", http.MethodGet, "/api/tasks/"+electiveTask+"/statistics", nil, http.StatusOK, "")
	})

	t.Run("T4 target summary permissions", func(t *testing.T) {
		path := "/api/task-targets/CLASS/" + f.classA + "/summary"
		f.checkCases(t, []permCase{
			{"class member", "leader", http.MethodGet, path, nil, http.StatusOK, ""},
			{"unrelated student", "other", http.MethodGet, path, nil, http.StatusForbidden, "PERMISSION_DENIED"},
			{"teacher", "teacher", http.MethodGet, path, nil, http.StatusOK, ""},
			{"missing class", "leader", http.MethodGet, "/api/task-targets/CLASS/" + uuid.NewString() + "/summary", nil, http.StatusNotFound, "NOT_FOUND"},
			{"anonymous", "", http.MethodGet, path, nil, http.StatusUnauthorized, "UNAUTHENTICATED"},
		})
	})

	t.Run("T5 archive permissions", func(t *testing.T) {
		// 创建者归档 → 200；重复归档 → 409。
		archivePath := "/api/tasks/" + selfTaskID + "/archive"
		f.call(t, "leader", http.MethodPost, archivePath, nil, http.StatusOK, "")
		f.call(t, "leader", http.MethodPost, archivePath, nil, http.StatusConflict, "FAILED_PRECONDITION")

		// 无关学生归档别人的任务 → 403；管理员归档别人的任务 → 200。
		otherTask, _ := f.createTask(t, "leader", "权限别人的任务",
			[]map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskProblemItem()})
		f.call(t, "other", http.MethodPost, "/api/tasks/"+otherTask+"/archive", nil, http.StatusForbidden, "PERMISSION_DENIED")

		adminTask, _ := f.createTask(t, "leader", "权限管理员归档任务",
			[]map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskProblemItem()})
		f.call(t, "admin", http.MethodPost, "/api/tasks/"+adminTask+"/archive", nil, http.StatusOK, "")
	})
}

// taskRequest builds the TaskCreateRequest body.
func taskRequest(title string, targets, items []map[string]any) map[string]any {
	return map[string]any{
		"title": title, "start_at": "2026-03-02T00:00:00Z", "due_at": "2026-03-09T00:00:00Z",
		"targets": targets, "items": items,
	}
}
