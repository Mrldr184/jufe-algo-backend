package api_test

// Task.creator_name（可选追加字段）：创建/列表/详情/修改（归档+新建）/归档响应
// 都应带创建者真实姓名；底层仍保留 creator_id。

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestTaskCreatorNameHTTP(t *testing.T) {
	f := newPermFixture(t)
	items := []map[string]any{taskProblemItem()}
	targets := []map[string]any{taskClassTarget(f.classA)}
	taskID, _ := f.createTask(t, "teacher", "CreatorName-1", targets, items)

	check := func(what string, raw []byte) map[string]any {
		t.Helper()
		var task map[string]any
		if err := json.Unmarshal(raw, &task); err != nil {
			t.Fatalf("%s: decode task: %v (%s)", what, err, raw)
		}
		if task["creator_id"] != f.users.teacher {
			t.Fatalf("%s: creator_id = %v, want %s", what, task["creator_id"], f.users.teacher)
		}
		if task["creator_name"] != "权限教师" {
			t.Fatalf("%s: creator_name = %v, want 权限教师", what, task["creator_name"])
		}
		return task
	}

	// 详情
	resp, payload := f.call(t, "teacher", http.MethodGet, "/api/tasks/"+taskID, nil, http.StatusOK, "")
	check("detail", payload)

	// 列表
	resp, payload = f.call(t, "teacher", http.MethodGet, "/api/tasks?limit=100", nil, http.StatusOK, "")
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &list); err != nil {
		t.Fatalf("decode task list: %v (%s)", err, payload)
	}
	found := false
	for _, item := range list.Items {
		if item["id"] == taskID {
			found = true
			if item["creator_name"] != "权限教师" {
				t.Fatalf("list creator_name = %v, want 权限教师", item["creator_name"])
			}
		}
	}
	if !found {
		t.Fatalf("created task %s missing from list", taskID)
	}

	// 修改（旧任务归档 + 新建）：返回的新任务也带 creator_name。
	resp, payload = f.doAs(t, "teacher", http.MethodPatch, "/api/tasks/"+taskID, map[string]any{
		"title": "CreatorName-2", "start_at": "2026-03-02T00:00:00Z", "due_at": "2026-03-09T00:00:00Z",
		"targets": targets, "items": items,
	})
	requireStatus(t, resp, payload, http.StatusCreated)
	var updated struct {
		Task           map[string]any `json:"task"`
		ArchivedTaskID string         `json:"archived_task_id"`
	}
	if err := json.Unmarshal(payload, &updated); err != nil {
		t.Fatalf("decode updated task: %v (%s)", err, payload)
	}
	if updated.Task["creator_name"] != "权限教师" || updated.ArchivedTaskID != taskID {
		t.Fatalf("updated task = %+v, want creator_name 权限教师 and archived_task_id %s", updated.Task, taskID)
	}
	newTaskID, _ := updated.Task["id"].(string)
	if newTaskID == "" {
		t.Fatal("updated task has no id")
	}

	// 归档响应与归档后的详情仍保留 creator_name（归档详情来自快照，但姓名按 IAM 解析）。
	resp, payload = f.call(t, "teacher", http.MethodPost, "/api/tasks/"+newTaskID+"/archive", nil, http.StatusOK, "")
	check("archive response", payload)
	resp, payload = f.call(t, "teacher", http.MethodGet, "/api/tasks/"+newTaskID, nil, http.StatusOK, "")
	check("archived detail", payload)
}
