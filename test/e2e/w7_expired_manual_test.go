//go:build integration

package e2e_test

// G-27（P2，矩阵 C73）：任务过期（due_at 已过）后 MANUAL 仍可补勾、COUNT 不再计新 AC。
//
// 规范来源：08 §2.11-2（MANUAL 只看人工确认，人工优先/撤销回自动）、08 §2.11-9
// （过期只标不隐藏；COUNT 窗口固定 [start_at, due_at)）、08 §2.11-4（ACTIVE 实时判定）。
// 真栈：真二进制 + 真 PG + 真任务 Judge（读 ojdata.submissions）。

import (
	"net/http"
	"testing"
	"time"
)

// TestW7ExpiredTaskManualCheckG27 covers the post-due MANUAL/COUNT boundary.
func TestW7ExpiredTaskManualCheckG27(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	teacher := stack.newClient("g27-teacher")
	teacherCSRF := teacher.login("w4_teacher", w4Password)
	student := stack.newClient("g27-student")
	student.login("w4_student_one", w4Password)
	assistant := stack.newClient("g27-assistant")
	assistantCSRF := assistant.login("w4_assistant", w4Password)

	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-3 * 24 * time.Hour)
	due := now.Add(-24 * time.Hour)

	createBody := w4CreateTaskRequest{
		Title:       "W7-G27 · 过期任务补勾",
		Description: "due_at 过后 MANUAL 可补勾；COUNT 窗口关闭",
		StartAt:     start.Format(time.RFC3339),
		DueAt:       due.Format(time.RFC3339),
		Targets:     []w4CreateTarget{{Type: "CLASS", TargetID: fx.classAdmin}},
		Items: []w4CreateItem{
			{Type: "MANUAL", ManualTitle: "课后补签"},
			{Type: "COUNT", TargetCount: w4IntPtr(2)},
		},
	}
	status, headers, payload := teacher.request(http.MethodPost, "/api/tasks", createBody, teacherCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/tasks")
	assertW4Schema(t, "postTask", status, headers, payload)
	created := decodeW4JSON[taskJSON](t, payload)
	manualItem := w4ItemOfType(t, created, "MANUAL")
	countItem := w4ItemOfType(t, created, "COUNT")

	// COUNT 窗口 [start_at, due_at)：左端计入、右端与 due 之后都不计入。
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "g27-in", "g27-in", "AC", start)
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "g27-edge", "g27-edge", "AC", due)
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "g27-late", "g27-late", "AC", now.Add(-time.Hour))

	// 边界 1：过期任务仍是 ACTIVE 且列表可见（08 §2.11-9「过期只标不隐藏」）。
	status, listHeaders, payload := student.request(http.MethodGet, "/api/tasks", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/tasks (expired task still listed)")
	assertW4Schema(t, "getTasks", status, listHeaders, payload)
	listed := w4FindTask(t, decodeW4JSON[tasksPageJSON](t, payload).Items, created.ID)
	requireW4Equal(t, listed.Status, "ACTIVE", "过期任务 status（不因 due_at 变化）")
	if !listed.DueAt.Before(now) {
		t.Fatalf("fixture due_at = %s, want before now %s", listed.DueAt, now)
	}

	// 边界 2：过期后 COUNT 完成人数仍为 0（due 的右端 + due 后的新 AC 都不计）。
	progressHeaders, progressPayload := w4MustOK(t, student, http.MethodGet,
		"/api/tasks/"+created.ID+"/progress")
	assertW4Schema(t, "getTaskProgress", http.StatusOK, progressHeaders, progressPayload)
	progress := decodeW4JSON[progressJSON](t, progressPayload)
	studentRow := w4MemberRow(t, progress, fx.studentOne)
	if studentRow.Done != 0 || studentRow.Completed {
		t.Fatalf("due 之前只有 start 端点 1 题时 done=%d completed=%v，want 0/false"+
			"（COUNT 目标 2；due 恰好相等与 due 之后的新 AC 都不计）", studentRow.Done, studentRow.Completed)
	}
	if cell := w4Cell(t, studentRow, countItem.ID); cell.Done {
		t.Fatalf("COUNT 项在 due 已过时被判定完成（窗口右开/冻结回归）")
	}

	// 正例：due 过后 MANUAL 仍可补勾（200 + checked=true + checked_at）。
	checkURL := "/api/tasks/" + created.ID + "/checks"
	checkResult := decodeW4JSON[checkResultJSON](t, w4MustStatus(t, assistant, http.MethodPost, checkURL,
		map[string]any{"item_id": manualItem.ID, "user_id": fx.studentOne, "checked": true}, assistantCSRF))
	requireW4Equal(t, checkResult.Checked, true, "过期后 MANUAL 补勾 checked")
	requireW4Equal(t, checkResult.CheckedBy, fx.assistant, "checked_by")
	if checkResult.CheckedAt == nil {
		t.Fatalf("补勾后 checked_at 必须非 null")
	}

	// 补勾后：progress 中 MANUAL 命中、COUNT 仍未命中（1/2，未完成）。
	_, progressPayload = w4MustOK(t, student, http.MethodGet, "/api/tasks/"+created.ID+"/progress")
	progress = decodeW4JSON[progressJSON](t, progressPayload)
	studentRow = w4MemberRow(t, progress, fx.studentOne)
	if studentRow.Done != 1 || studentRow.Completed {
		t.Fatalf("补勾 MANUAL 后 done=%d completed=%v，want 1/false（COUNT 仍因过期不计）",
			studentRow.Done, studentRow.Completed)
	}
	if cell := w4Cell(t, studentRow, manualItem.ID); cell.Checked == nil || !*cell.Checked {
		t.Fatalf("MANUAL 补勾状态未进入 progress 明细")
	}
	if cell := w4Cell(t, studentRow, countItem.ID); cell.Done {
		t.Fatalf("COUNT 因过期后的新 AC 变为完成（窗口冻结回归）")
	}

	// 统计面：MANUAL done_count=1、COUNT done_count=0，done_members=0。
	statsHeaders, statsPayload := w4MustOK(t, teacher, http.MethodGet,
		"/api/tasks/"+created.ID+"/statistics")
	assertW4Schema(t, "getTaskStatistics", http.StatusOK, statsHeaders, statsPayload)
	stats := decodeW4JSON[statisticsJSON](t, statsPayload)
	requireW4Equal(t, w4ItemStat(t, stats, manualItem.ID).DoneCount, 1, "过期任务 MANUAL 完成人数")
	requireW4Equal(t, w4ItemStat(t, stats, countItem.ID).DoneCount, 0,
		"过期任务 COUNT 完成人数（due 右开 + 之后新 AC 不计）")
	requireW4Equal(t, stats.DoneMembers, 0, "未完成全部题项时 done_members=0")
	requireW4Equal(t, stats.FromSnapshot, false, "ACTIVE 任务实时判定")

	// 边界 3：过期后撤销补勾也允许（人工优先，撤销回自动判定）→ 回到 0/2。
	uncheck := decodeW4JSON[checkResultJSON](t, w4MustStatus(t, assistant, http.MethodPost, checkURL,
		map[string]any{"item_id": manualItem.ID, "user_id": fx.studentOne, "checked": false}, assistantCSRF))
	requireW4Equal(t, uncheck.Checked, false, "过期后撤销补勾")
	if uncheck.CheckedAt != nil {
		t.Fatalf("撤销后 checked_at 必须为 null")
	}
	_, progressPayload = w4MustOK(t, student, http.MethodGet, "/api/tasks/"+created.ID+"/progress")
	progress = decodeW4JSON[progressJSON](t, progressPayload)
	studentRow = w4MemberRow(t, progress, fx.studentOne)
	if studentRow.Done != 0 || studentRow.Completed {
		t.Fatalf("撤销补勾后 done=%d completed=%v，want 0/false", studentRow.Done, studentRow.Completed)
	}
}
