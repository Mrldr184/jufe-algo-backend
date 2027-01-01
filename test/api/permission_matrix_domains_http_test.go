package api_test

// TASK 其余行 + CUL/CNT/EXP/ADM 的 HTTP 权限格。
//
// 《权限与可见性》 行：task.create_personal/class/team、task.update_archive、task.manual_check、
// task.stats_export、task.progress_read（app 层成员谓词，不在 authz 词汇表）、
// culture.*、bulletin.write、conversation.read_write、broadcast.send、
// export.create_self/create_class_team_task/download、admin.operation_logs/config。

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestPermissionMatrixDomainsHTTP covers the remaining matrix rows at HTTP level.
func TestPermissionMatrixDomainsHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "权限矩阵 HTTP 续")
	f := newPermFixture(t)

	t.Run("task create/archive/progress/manual-check/stats", func(t *testing.T) {
		// task.create_personal：4 角色都可布置给自己。
		for _, role := range []string{"leader", "assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodPost, "/api/tasks",
				taskRequest("个人任务-"+role, []map[string]any{taskUserTarget(f.userID(role))}, []map[string]any{taskProblemItem()}),
				http.StatusCreated, "")
		}

		// task.create_class：学生 403；助教本班与跨班都 201（与管理员同权）；教师/管理员 201。
		f.call(t, "leader", http.MethodPost, "/api/tasks",
			taskRequest("学生班任务", []map[string]any{taskClassTarget(f.classA)}, []map[string]any{taskManualItem()}),
			http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "assistant", http.MethodPost, "/api/tasks",
			taskRequest("助教本班", []map[string]any{taskClassTarget(f.elective)}, []map[string]any{taskManualItem()}),
			http.StatusCreated, "")
		f.call(t, "assistant", http.MethodPost, "/api/tasks",
			taskRequest("助教跨班", []map[string]any{taskClassTarget(f.elective2)}, []map[string]any{taskManualItem()}),
			http.StatusCreated, "")
		classTaskID, classItems := f.createTask(t, "teacher", "教师班任务",
			[]map[string]any{taskClassTarget(f.classA)}, []map[string]any{taskManualItem(), taskProblemItem()})
		_, _ = f.createTask(t, "admin", "管理员班任务",
			[]map[string]any{taskClassTarget(f.classB)}, []map[string]any{taskManualItem()})

		// task.create_team：组长 201 / 非组长 403；教师/管理员 201。
		// 学生/助教可建 TEAM 任务，但 MANUAL 项只允许 staff（domain 规则），用 PROBLEM 项。
		f.call(t, "leader", http.MethodPost, "/api/tasks",
			taskRequest("组长队任务", []map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{taskProblemItem()}),
			http.StatusCreated, "")
		f.call(t, "member", http.MethodPost, "/api/tasks",
			taskRequest("非组长队任务", []map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{taskProblemItem()}),
			http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			f.call(t, role, http.MethodPost, "/api/tasks",
				taskRequest(role+"队任务", []map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{taskManualItem()}),
				http.StatusCreated, "")
		}

		// task.update_archive：创建者 200 / 无关学生 403 / 管理员 200。
		myTask, _ := f.createTask(t, "leader", "归档任务",
			[]map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskProblemItem()})
		f.call(t, "other", http.MethodPost, "/api/tasks/"+myTask+"/archive", nil, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "leader", http.MethodPost, "/api/tasks/"+myTask+"/archive", nil, http.StatusOK, "")
		otherTask, _ := f.createTask(t, "leader", "管理员归档任务",
			[]map[string]any{taskUserTarget(f.users.leader)}, []map[string]any{taskProblemItem()})
		f.call(t, "admin", http.MethodPost, "/api/tasks/"+otherTask+"/archive", nil, http.StatusOK, "")

		// task.manual_check：学生 403；助教本班/教师/管理员 200（classA 的 leader 属 E1）。
		check := map[string]any{"item_id": classItems["MANUAL"], "user_id": f.users.leader, "checked": true}
		checkPath := "/api/tasks/" + classTaskID + "/checks"
		f.call(t, "leader", http.MethodPost, checkPath, check, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodPost, checkPath, check, http.StatusOK, "")
		}

		// task.stats_export：学生 403；教师/管理员/助教 200（助教与管理员同权，跨班也可读）。
		statsPath := "/api/tasks/" + classTaskID + "/statistics"
		f.call(t, "leader", http.MethodGet, statsPath, nil, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin", "assistant"} {
			f.call(t, role, http.MethodGet, statsPath, nil, http.StatusOK, "")
		}

		// task.progress_read：任务成员 200、无关学生 403、staff 200、匿名 401。
		f.checkCases(t, []permCase{
			{"task member", "leader", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusOK, ""},
			{"unrelated student", "other", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusForbidden, "PERMISSION_DENIED"},
			{"assistant", "assistant", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusOK, ""},
			{"teacher", "teacher", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusOK, ""},
			{"admin", "admin", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusOK, ""},
			{"anonymous", "", http.MethodGet, "/api/tasks/" + classTaskID + "/progress", nil, http.StatusUnauthorized, "UNAUTHENTICATED"},
		})
	})

	t.Run("culture publish/review/pin/honor/interact", func(t *testing.T) {
		article := map[string]any{"category": "NOTE", "title": "文化文章", "summary": "摘要", "content_md": "正文"}
		// 学生投稿：201 + status=PENDING（不是直接发布）。
		_, payload := f.call(t, "leader", http.MethodPost, "/api/culture/articles", article, http.StatusCreated, "")
		studentArticle := decodeID(t, payload)
		var detail map[string]any
		if err := json.Unmarshal(payload, &detail); err != nil || detail["status"] != "PENDING" {
			t.Errorf("student article status = %v (%v), want PENDING（culture.publish_direct ❌ STUDENT）", detail["status"], err)
		}

		// staff 直接发布：201 + PUBLISHED。
		for _, role := range []string{"assistant", "teacher", "admin"} {
			_, payload = f.call(t, role, http.MethodPost, "/api/culture/articles",
				map[string]any{"category": "NEWS", "title": role + " 公告", "content_md": "正文"}, http.StatusCreated, "")
			var created map[string]any
			if err := json.Unmarshal(payload, &created); err != nil || created["status"] != "PUBLISHED" {
				t.Errorf("%s article = %v (%v), want PUBLISHED（staff 直接发布）", role, created["status"], err)
			}
		}

		// culture.review：学生 403；staff 200（一次 PENDING→PUBLISHED 即可，重复发布 409）。
		f.call(t, "leader", http.MethodPatch, "/api/culture/articles/"+studentArticle,
			map[string]any{"status": "PUBLISHED"}, http.StatusForbidden, "PERMISSION_DENIED")
		f.call(t, "assistant", http.MethodPatch, "/api/culture/articles/"+studentArticle,
			map[string]any{"status": "PUBLISHED"}, http.StatusOK, "")

		// culture.pin：助教 403；教师/管理员 200。
		f.call(t, "assistant", http.MethodPatch, "/api/culture/articles/"+studentArticle,
			map[string]any{"pinned": true}, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			f.call(t, role, http.MethodPatch, "/api/culture/articles/"+studentArticle,
				map[string]any{"pinned": true}, http.StatusOK, "")
		}

		// culture.honor_write：助教 403；教师/管理员 201。
		honor := map[string]any{"contest_name": "荣誉赛", "award_level": "一等奖", "member_user_ids": []string{f.users.leader}}
		f.call(t, "assistant", http.MethodPost, "/api/culture/honors", honor, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			f.call(t, role, http.MethodPost, "/api/culture/honors", honor, http.StatusCreated, "")
		}

		// conversation.read_write（先有人发消息再互动）：点赞/收藏是 Self 范围。
		f.call(t, "leader", http.MethodPut, "/api/culture/articles/"+studentArticle+"/likes", nil, http.StatusOK, "")
		f.call(t, "leader", http.MethodPut, "/api/culture/articles/"+studentArticle+"/favorites", nil, http.StatusOK, "")
	})

	t.Run("content bulletin/conversation/broadcast", func(t *testing.T) {
		// bulletin.write：学生 403；staff 201。
		bulletin := map[string]any{"title": "公告", "content_md": "正文"}
		f.call(t, "leader", http.MethodPost, "/api/bulletins", bulletin, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			f.call(t, role, http.MethodPost, "/api/bulletins",
				map[string]any{"title": role + " 公告", "content_md": "正文"}, http.StatusCreated, "")
		}

		// conversation.read_write：仅参与者；新增会话 201，非参与者 404。
		_, payload := f.call(t, "leader", http.MethodPost, "/api/conversations",
			map[string]any{"peer_user_id": f.users.other}, http.StatusCreated, "")
		conversationID := decodeID(t, payload)
		messages := "/api/conversations/" + conversationID + "/messages"
		f.checkCases(t, []permCase{
			{"initiator", "leader", http.MethodGet, messages, nil, http.StatusOK, ""},
			{"peer", "other", http.MethodGet, messages, nil, http.StatusOK, ""},
			{"non participant", "member", http.MethodGet, messages, nil, http.StatusNotFound, "NOT_FOUND"},
		})

		// broadcast.send：学生 403；staff 202。
		f.call(t, "leader", http.MethodPost, "/api/broadcasts", map[string]any{"title": "群发", "body": "正文"},
			http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "assistant"} {
			f.call(t, role, http.MethodPost, "/api/broadcasts",
				map[string]any{"title": role + " 群发", "body": "正文"}, http.StatusAccepted, "")
		}
	})

	t.Run("export create/download + admin ops", func(t *testing.T) {
		// export.create_self：学生/助教/管理员 202；教师 403。
		for _, role := range []string{"leader", "assistant", "admin"} {
			resp, payload := f.doAsHeaders(t, role, http.MethodPost, "/api/export-jobs",
				map[string]any{"target_type": "USER", "format": "CSV"},
				map[string]string{"Idempotency-Key": "export-" + role + "-" + uuid.NewString()})
			requireStatus(t, resp, payload, http.StatusAccepted)
			if location := resp.Header.Get("Location"); location == "" {
				t.Errorf("%s export 202 missing Location", role)
			}
		}
		resp, payload := f.doAsHeaders(t, "teacher", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "USER", "format": "CSV"},
			map[string]string{"Idempotency-Key": "export-teacher-" + uuid.NewString()})
		requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// export.create_class_team_task：学生 403；助教跨班 403；教师 202。
		resp, payload = f.doAsHeaders(t, "leader", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.classA, "format": "CSV"},
			map[string]string{"Idempotency-Key": "export-class-student-" + uuid.NewString()})
		requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAsHeaders(t, "assistant", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.elective2, "format": "CSV"},
			map[string]string{"Idempotency-Key": "export-class-cross-" + uuid.NewString()})
		requireProblem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAsHeaders(t, "teacher", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.classA, "format": "CSV"},
			map[string]string{"Idempotency-Key": "export-class-teacher-" + uuid.NewString()})
		requireStatus(t, resp, payload, http.StatusAccepted)

		// export.download：发起人轮询到 downloadable 后 200；他人 404。
		var job struct {
			ID string `json:"id"`
		}
		var list struct {
			Items []map[string]any `json:"items"`
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			_, payload := f.call(t, "leader", http.MethodGet, "/api/export-jobs", nil, http.StatusOK, "")
			if err := json.Unmarshal(payload, &list); err != nil {
				t.Fatalf("decode export list: %v", err)
			}
			if len(list.Items) > 0 {
				job.ID, _ = list.Items[0]["id"].(string)
				if downloadable, _ := list.Items[0]["downloadable"].(bool); downloadable {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("export job never became downloadable: %s", payload)
			}
			time.Sleep(100 * time.Millisecond)
		}
		_, file := f.call(t, "leader", http.MethodGet, "/api/export-jobs/"+job.ID+"/file", nil, http.StatusOK, "")
		if len(file) == 0 {
			t.Error("export file body is empty")
		}
		f.call(t, "other", http.MethodGet, "/api/export-jobs/"+job.ID+"/file", nil, http.StatusNotFound, "NOT_FOUND")

		// admin.operation_logs/config：仅 ADMIN；其他角色 403。
		f.call(t, "admin", http.MethodGet, "/api/operation-logs", nil, http.StatusOK, "")
		f.call(t, "admin", http.MethodGet, "/api/system-configs", nil, http.StatusOK, "")
		for _, role := range []string{"leader", "assistant", "teacher"} {
			f.call(t, role, http.MethodGet, "/api/operation-logs", nil, http.StatusForbidden, "PERMISSION_DENIED")
			f.call(t, role, http.MethodGet, "/api/system-configs", nil, http.StatusForbidden, "PERMISSION_DENIED")
		}
	})
}
