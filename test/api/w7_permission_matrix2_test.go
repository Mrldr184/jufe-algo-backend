package api_test

// G-02（P0）续：TASK 补齐行 + CUL/CNT/EXP/ADM 的 HTTP 权限格。
//
// 08 §0.1 行：task.create_personal/class/team、task.update_archive、task.manual_check、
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

// TestW7PermissionMatrixDomainsHTTP covers the remaining matrix rows at HTTP level.
func TestW7PermissionMatrixDomainsHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-02 权限矩阵 HTTP 续")
	f := newW4PermFixture(t)

	t.Run("task create/archive/progress/manual-check/stats", func(t *testing.T) {
		// task.create_personal：4 角色都可布置给自己。
		for _, role := range []string{"leader", "assistant", "teacher", "admin"} {
			resp, payload := f.doAs(t, role, http.MethodPost, "/api/tasks", w4TaskRequest("W7 个人任务 "+role,
				[]map[string]any{w4UserTarget(f.userID(role))}, []map[string]any{w4ProblemItem()}))
			requireW4Status(t, resp, payload, http.StatusCreated)
		}

		// task.create_class：学生 403；助教本班 201 / 跨班 403；教师/管理员 201。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/tasks", w4TaskRequest("W7 学生班任务",
			[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/tasks", w4TaskRequest("W7 助教本班",
			[]map[string]any{w4ClassTarget(f.elective)}, []map[string]any{w4ManualItem()}))
		requireW4Status(t, resp, payload, http.StatusCreated)
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/tasks", w4TaskRequest("W7 助教跨班",
			[]map[string]any{w4ClassTarget(f.elective2)}, []map[string]any{w4ManualItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		classTaskID, classItems := f.createTask(t, "teacher", "W7 教师班任务",
			[]map[string]any{w4ClassTarget(f.classA)}, []map[string]any{w4ManualItem(), w4ProblemItem()})
		adminTaskID, _ := f.createTask(t, "admin", "W7 管理员班任务",
			[]map[string]any{w4ClassTarget(f.classB)}, []map[string]any{w4ManualItem()})
		_ = adminTaskID

		// task.create_team：组长 201 / 非组长 403；教师/管理员 201。
		// 学生/助教可建 TEAM 任务，但 MANUAL 项只允许 staff（domain 规则），用 PROBLEM 项。
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/tasks", w4TaskRequest("W7 组长队任务",
			[]map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{w4ProblemItem()}))
		requireW4Status(t, resp, payload, http.StatusCreated)
		resp, payload = f.doAs(t, "member", http.MethodPost, "/api/tasks", w4TaskRequest("W7 非组长队任务",
			[]map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{w4ProblemItem()}))
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/tasks", w4TaskRequest("W7 "+role+"队任务",
				[]map[string]any{{"type": "TEAM", "target_id": f.leaderTeamID}}, []map[string]any{w4ManualItem()}))
			requireW4Status(t, resp, payload, http.StatusCreated)
		}

		// task.update_archive：创建者 200 / 无关学生 403 / 管理员 200。
		myTask, _ := f.createTask(t, "leader", "W7 归档任务",
			[]map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()})
		resp, payload = f.doAs(t, "other", http.MethodPost, "/api/tasks/"+myTask+"/archive", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/tasks/"+myTask+"/archive", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		otherTask, _ := f.createTask(t, "leader", "W7 管理员归档任务",
			[]map[string]any{w4UserTarget(f.users.leader)}, []map[string]any{w4ProblemItem()})
		resp, payload = f.doAs(t, "admin", http.MethodPost, "/api/tasks/"+otherTask+"/archive", nil)
		requireW4Status(t, resp, payload, http.StatusOK)

		// task.manual_check：学生 403；助教本班/教师/管理员 200（classA 的 leader 属 E1）。
		check := map[string]any{"item_id": classItems["MANUAL"], "user_id": f.users.leader, "checked": true}
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/tasks/"+classTaskID+"/checks", check)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/tasks/"+classTaskID+"/checks", check)
			requireW4Status(t, resp, payload, http.StatusOK)
		}

		// task.stats_export：学生 403；教师/管理员 200；助教跨班 403。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAs(t, "assistant", http.MethodGet, "/api/tasks/"+classTaskID+"/statistics", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// task.progress_read：任务成员 200、无关学生 403、staff 200、匿名 401。
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/tasks/"+classTaskID+"/progress", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/tasks/"+classTaskID+"/progress", nil)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/tasks/"+classTaskID+"/progress", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		resp, payload = f.doAnonymous(t, http.MethodGet, "/api/tasks/"+classTaskID+"/progress", nil)
		requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	})

	t.Run("culture publish/review/pin/honor/interact", func(t *testing.T) {
		article := map[string]any{"category": "NOTE", "title": "W7 文化文章", "summary": "摘要", "content_md": "正文"}
		// 学生投稿：201 + status=PENDING（不是直接发布）。
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/culture/articles", article)
		requireW4Status(t, resp, payload, http.StatusCreated)
		studentArticle := decodeW4ID(t, payload)
		var detail map[string]any
		if err := json.Unmarshal(payload, &detail); err != nil {
			t.Fatalf("decode article: %v", err)
		}
		if detail["status"] != "PENDING" {
			t.Errorf("student article status = %v, want PENDING（culture.publish_direct ❌ STUDENT）", detail["status"])
		}

		// staff 直接发布：201 + PUBLISHED。
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/culture/articles", map[string]any{"category": "NEWS", "title": "W7 " + role + " 公告", "content_md": "正文"})
			requireW4Status(t, resp, payload, http.StatusCreated)
			var created map[string]any
			if err := json.Unmarshal(payload, &created); err != nil {
				t.Fatalf("decode staff article: %v", err)
			}
			if created["status"] != "PUBLISHED" {
				t.Errorf("%s article status = %v, want PUBLISHED（staff 直接发布）", role, created["status"])
			}
		}

		// culture.review：学生 403；staff 200（一次 PENDING→PUBLISHED 即可，重复发布 409）。
		resp, payload = f.doAs(t, "leader", http.MethodPatch, "/api/culture/articles/"+studentArticle, map[string]any{"status": "PUBLISHED"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAs(t, "assistant", http.MethodPatch, "/api/culture/articles/"+studentArticle, map[string]any{"status": "PUBLISHED"})
		requireW4Status(t, resp, payload, http.StatusOK)

		// culture.pin：助教 403；教师/管理员 200。
		resp, payload = f.doAs(t, "assistant", http.MethodPatch, "/api/culture/articles/"+studentArticle, map[string]any{"pinned": true})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPatch, "/api/culture/articles/"+studentArticle, map[string]any{"pinned": true})
			requireW4Status(t, resp, payload, http.StatusOK)
		}

		// culture.honor_write：助教 403；教师/管理员 201。
		honor := map[string]any{"contest_name": "W7 荣誉赛", "award_level": "一等奖", "member_user_ids": []string{f.users.leader}}
		resp, payload = f.doAs(t, "assistant", http.MethodPost, "/api/culture/honors", honor)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/culture/honors", honor)
			requireW4Status(t, resp, payload, http.StatusCreated)
		}

		// conversation.read_write（先有人发消息再互动）：点赞/收藏是 Self 范围。
		resp, payload = f.doAs(t, "leader", http.MethodPut, "/api/culture/articles/"+studentArticle+"/likes", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "leader", http.MethodPut, "/api/culture/articles/"+studentArticle+"/favorites", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	})

	t.Run("content bulletin/conversation/broadcast", func(t *testing.T) {
		// bulletin.write：学生 403；staff 201。
		bulletin := map[string]any{"title": "W7 公告", "content_md": "正文"}
		resp, payload := f.doAs(t, "leader", http.MethodPost, "/api/bulletins", bulletin)
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"assistant", "teacher", "admin"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/bulletins", map[string]any{"title": "W7 " + role + " 公告", "content_md": "正文"})
			requireW4Status(t, resp, payload, http.StatusCreated)
		}

		// conversation.read_write：仅参与者；新增会话 201，非参与者 404。
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/conversations", map[string]any{"peer_user_id": f.users.other})
		requireW4Status(t, resp, payload, http.StatusCreated)
		conversationID := decodeW4ID(t, payload)
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/conversations/"+conversationID+"/messages", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/conversations/"+conversationID+"/messages", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		resp, payload = f.doAs(t, "member", http.MethodGet, "/api/conversations/"+conversationID+"/messages", nil)
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")

		// broadcast.send：学生 403；staff 202。
		resp, payload = f.doAs(t, "leader", http.MethodPost, "/api/broadcasts", map[string]any{"title": "W7 群发", "body": "正文"})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		for _, role := range []string{"teacher", "assistant"} {
			resp, payload = f.doAs(t, role, http.MethodPost, "/api/broadcasts", map[string]any{"title": "W7 " + role + " 群发", "body": "正文"})
			requireW4Status(t, resp, payload, http.StatusAccepted)
		}
	})

	t.Run("export create/download + admin ops", func(t *testing.T) {
		// export.create_self：学生/助教/管理员 202；教师 403。
		keys := map[string]string{}
		for _, role := range []string{"leader", "assistant", "admin"} {
			key := "w7-export-" + role + "-" + uuid.NewString()
			keys[role] = key
			resp, payload := f.doAsHeaders(t, role, http.MethodPost, "/api/export-jobs",
				map[string]any{"target_type": "USER", "format": "CSV"}, map[string]string{"Idempotency-Key": key})
			requireW4Status(t, resp, payload, http.StatusAccepted)
			if location := resp.Header.Get("Location"); location == "" {
				t.Errorf("%s export 202 missing Location", role)
			}
		}
		resp, payload := f.doAsHeaders(t, "teacher", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "USER", "format": "CSV"}, map[string]string{"Idempotency-Key": "w7-export-teacher-" + uuid.NewString()})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

		// export.create_class_team_task：学生 403；助教本班 202 / 跨班 403；教师 202。
		resp, payload = f.doAsHeaders(t, "leader", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.classA, "format": "CSV"}, map[string]string{"Idempotency-Key": "w7-export-class-student-" + uuid.NewString()})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAsHeaders(t, "assistant", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.elective2, "format": "CSV"}, map[string]string{"Idempotency-Key": "w7-export-class-cross-" + uuid.NewString()})
		requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		resp, payload = f.doAsHeaders(t, "teacher", http.MethodPost, "/api/export-jobs",
			map[string]any{"target_type": "CLASS", "target_id": f.classA, "format": "CSV"}, map[string]string{"Idempotency-Key": "w7-export-class-teacher-" + uuid.NewString()})
		requireW4Status(t, resp, payload, http.StatusAccepted)

		// export.download：发起人轮询到 downloadable 后 200；他人 404。
		var job struct {
			ID string `json:"id"`
		}
		var list struct {
			Items []map[string]any `json:"items"`
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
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
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs/"+job.ID+"/file", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
		if len(payload) == 0 {
			t.Error("export file body is empty")
		}
		resp, payload = f.doAs(t, "other", http.MethodGet, "/api/export-jobs/"+job.ID+"/file", nil)
		requireW4Problem(t, resp, payload, http.StatusNotFound, "NOT_FOUND")

		// admin.operation_logs/config：仅 ADMIN；其他角色 403。
		for _, role := range []string{"admin"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/operation-logs", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/system-configs", nil)
			requireW4Status(t, resp, payload, http.StatusOK)
		}
		for _, role := range []string{"leader", "assistant", "teacher"} {
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/operation-logs", nil)
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
			resp, payload = f.doAs(t, role, http.MethodGet, "/api/system-configs", nil)
			requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
		}
	})
}
