//go:build integration

package e2e_test

// 链路①（08 §2.11 / §6-3）：教师建任务（PROBLEM + COUNT + MANUAL，201+Location）
//   → 学生列表/详情可见且红点=1 → 写 AC 事实 → 判定（三种题项）
//   → 助教人工确认/撤销 → 教师 statistics 完成率与 DB 事实一致
//   → 归档后 statistics/progress/target-summary 只读快照（归档后写新 AC 也不变）
//   → 负例：非 MANUAL 项确认 422、学生看统计 403、学生归档 403、归档后确认 409、重复归档 409。
//
// 夹具与「黄金值」推导：
//   · 行政班 C（成员=学生甲乙），任务窗口 [now-7d, now-24h)（ACTIVE 但已过期，覆盖 08 §2.11-9）；
//   · PROBLEM(CODEFORCES 1845-A)：甲乙都有「布置前 AC」→ 2 人完成；
//   · COUNT 2 题：甲窗口内 w4-a/w4-b（重复 AC 去重、端点/verdict 反例各一条）→ 完成；
//     乙只有 start-1s 与 due（右开）两行 → 0 题，端点若写错会凑到 2 而改变完成人数（可判别）；
//   · MANUAL：助教对甲乙确认 → 甲 3/3、乙 2/3；撤销甲的确认 → 完成人数回 0（撤销回自动）；
//   · 归档后再给乙写两条窗口内 AC：live 判定会变 3/3，快照必须仍是 2/3、done_members=1。

import (
	"net/http"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// 链路①：教师建任务 → 学生完成 → 判定 → 统计（08 §2.11 / §6-3）
// ---------------------------------------------------------------------------

func TestW4TaskChain(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)

	teacher := stack.newClient("teacher")
	teacherCSRF := teacher.login("w4_teacher", w4Password)
	studentOne := stack.newClient("student-one")
	studentOneCSRF := studentOne.login("w4_student_one", w4Password)
	assistant := stack.newClient("assistant")
	assistantCSRF := assistant.login("w4_assistant", w4Password)

	// 任务窗口刻意放在过去：任务仍是 ACTIVE（未归档），但 COUNT 窗口已关闭，
	// 用来覆盖 08 §2.11-9「过期只标记、不隐藏；COUNT 窗口固定 [start_at,due_at)」。
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-7 * 24 * time.Hour)
	due := now.Add(-24 * time.Hour)

	// ---- 段 1：教师 POST /api/tasks → 201 + Location（08 §2.11-1）------------
	createBody := w4CreateTaskRequest{
		Title:       "W4-E2E · 三种题项任务",
		Description: "链路①：教师建任务 → 学生完成 → 判定 → 统计",
		StartAt:     start.Format(time.RFC3339),
		DueAt:       due.Format(time.RFC3339),
		Targets:     []w4CreateTarget{{Type: "CLASS", TargetID: fx.classAdmin}},
		Items: []w4CreateItem{
			{Type: "PROBLEM", Platform: "CODEFORCES", ProblemKey: "1845-A", ProblemName: "A. W4 E2E 指定题"},
			{Type: "COUNT", TargetCount: w4IntPtr(2)},
			{Type: "MANUAL", ManualTitle: "课堂演示（人工）"},
		},
	}
	status, headers, payload := teacher.request(http.MethodPost, "/api/tasks", createBody, teacherCSRF)
	requireW4Status(t, status, payload, http.StatusCreated, "POST /api/tasks")
	assertW4Schema(t, "postTask", status, headers, payload)
	created := decodeW4JSON[taskJSON](t, payload)
	requireW4Equal(t, headers.Get("Location"), "/api/tasks/"+created.ID, "201 Location 必须指向新任务")
	requireW4Equal(t, created.Status, "ACTIVE", "新任务状态")
	requireW4Equal(t, created.ItemCount, 3, "item_count 必须等于题项数")
	requireW4Equal(t, len(created.Items), 3, "items 长度")
	requireW4Equal(t, created.CreatorID, fx.teacher, "creator_id")
	requireW4Equal(t, created.CreatorRole, "TEACHER", "creator_role")
	if created.MyCompleted != nil {
		t.Fatalf("创建者不是任务成员时 my_completed 必须为 null，got=%v", *created.MyCompleted)
	}
	if created.ArchivedAt != nil {
		t.Fatalf("ACTIVE 任务的 archived_at 必须为 null")
	}
	if len(created.Targets) != 1 || created.Targets[0].Type != "CLASS" ||
		created.Targets[0].TargetID != fx.classAdmin || created.Targets[0].Name != "W4-E2E-软工2401" {
		t.Fatalf("targets 必须回填类型/对象/展示名，got=%+v", created.Targets)
	}
	problemItem := w4ItemOfType(t, created, "PROBLEM")
	countItem := w4ItemOfType(t, created, "COUNT")
	manualItem := w4ItemOfType(t, created, "MANUAL")
	if problemItem.Platform == nil || *problemItem.Platform != "CODEFORCES" || problemItem.ProblemKey == nil ||
		*problemItem.ProblemKey != "1845-A" {
		t.Fatalf("PROBLEM 项形态错误: %+v", problemItem)
	}
	if problemItem.TargetCount != nil || problemItem.ManualTitle != nil {
		t.Fatalf("PROBLEM 项不得带 target_count/manual_title（07 §3.7 形态互斥）")
	}
	if countItem.TargetCount == nil || *countItem.TargetCount != 2 || countItem.ProblemKey != nil {
		t.Fatalf("COUNT 项形态错误: %+v", countItem)
	}
	if manualItem.ManualTitle == nil || *manualItem.ManualTitle != "课堂演示（人工）" {
		t.Fatalf("MANUAL 项形态错误: %+v", manualItem)
	}

	// ---- 段 2：学生列表/详情可见 + 红点=1（08 §2.11-1/8、R-W4-11）------------
	status, listHeaders, payload := studentOne.request(http.MethodGet, "/api/tasks", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/tasks (student)")
	assertW4Schema(t, "getTasks", status, listHeaders, payload)
	page := decodeW4JSON[tasksPageJSON](t, payload)
	if page.DataSyncedAt != nil {
		t.Fatalf("没有任何成功同步时 data_synced_at 必须为 null，got=%v", page.DataSyncedAt)
	}
	listed := w4FindTask(t, page.Items, created.ID)
	if listed.MyCompleted == nil || *listed.MyCompleted {
		t.Fatalf("学生尚未完成任何题项时 my_completed 必须是 false，got=%v", listed.MyCompleted)
	}
	status, detailHeaders, payload := studentOne.request(http.MethodGet, "/api/tasks/"+created.ID, nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/tasks/{id} (student)")
	assertW4Schema(t, "getTask", status, detailHeaders, payload)
	detail := decodeW4JSON[taskJSON](t, payload)
	if detail.MyCompleted == nil || *detail.MyCompleted {
		t.Fatalf("详情 my_completed 必须为 false，got=%v", detail.MyCompleted)
	}
	badgeHeaders, badgePayload := w4MustOK(t, studentOne, http.MethodGet, "/api/task-badge-counts")
	assertW4Schema(t, "getTaskBadgeCounts", http.StatusOK, badgeHeaders, badgePayload)
	badge := decodeW4JSON[taskBadgeJSON](t, badgePayload)
	requireW4Equal(t, badge.UnfinishedCount, 1, "别人布置给我且未完成 → 任务红点=1（R-W4-11）")

	// 成员按当前班级实时解析（08 §2.11-3）：行政班 2 人，与 DB 事实一致。
	progressHeaders, progressPayload := w4MustOK(t, studentOne, http.MethodGet,
		"/api/tasks/"+created.ID+"/progress")
	assertW4Schema(t, "getTaskProgress", http.StatusOK, progressHeaders, progressPayload)
	progress := decodeW4JSON[progressJSON](t, progressPayload)
	requireW4Equal(t, len(progress.Members), 2, "行政班成员数（与 DB 事实一致）")
	requireW4Equal(t, progress.FromSnapshot, false, "ACTIVE 任务 progress 必须实时判定")
	requireW4Equal(t, progress.Totals.Total, 2, "progress.totals.total")
	requireW4Equal(t, progress.Totals.Done, 0, "尚未完成任何题项时 totals.done=0")
	requireW4Equal(t, w4DBCount(t, conn, `
		SELECT count(*) FROM org.memberships m JOIN iam.users u ON u.id = m.user_id
		WHERE m.admin_class_id = $1::uuid AND u.status = 'ACTIVE' AND u.deleted_at IS NULL`,
		fx.classAdmin), 2, "DB 事实：行政班 ACTIVE 成员数")
	for _, member := range progress.Members {
		requireW4Equal(t, member.Total, 3, "每个成员 3 个题项")
		requireW4Equal(t, member.Done, 0, "OJ 事实写入前每个成员 0/3")
		cell := w4Cell(t, member, manualItem.ID)
		if cell.Checked == nil || *cell.Checked {
			t.Fatalf("MANUAL 题项的 checked 必须存在且为 false（未人工确认）")
		}
	}

	// ---- 段 3：写 OJ 事实 → 三种题项判定（08 §2.11-2 / 08 §1 task_window_ac）-----
	//
	// PROBLEM（指定题）：生涯 AC，布置前 AC 也算 → 学生甲乙都写 1845-A。
	// COUNT（刷题量）：窗口 [start_at, due_at)，distinct(platform,problem_key)，排除力扣。
	//   学生甲：窗口内 w4-a / w4-b 两题 → 2 ≥ 2 完成；重复 AC 去重、端点和 verdict 反例各一条。
	//   学生乙：只有 w4-x（start_at 前 1s）与 w4-y（恰好 due_at）→ 正确口径 0 题，
	//          若实现把任一端点当闭区间就会凑到 2，完成人数随之变化（可判别）。
	w4InsertACSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-solved", "1845-A", start.Add(-48*time.Hour))
	w4InsertACSubmission(t, conn, fx.studentTwo, "CODEFORCES", "w4-s2-solved", "1845-A", start.Add(-48*time.Hour))
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-1", "w4-a", "AC", start.Add(time.Hour))
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-2", "w4-b", "AC", due.Add(-time.Hour))
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-3", "w4-a", "AC", start.Add(2*time.Hour))  // 同题重复 AC 去重
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-4", "w4-c", "AC", start.Add(-time.Second)) // 左端开区间
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-5", "w4-d", "AC", due)                     // 右端开区间
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "w4-s1-6", "w4-e", "WRONG_ANSWER", start.Add(3*time.Hour))
	w4InsertSubmission(t, conn, fx.studentTwo, "CODEFORCES", "w4-s2-1", "w4-x", "AC", start.Add(-time.Second))
	w4InsertSubmission(t, conn, fx.studentTwo, "CODEFORCES", "w4-s2-2", "w4-y", "AC", due)

	progress = decodeW4JSON[progressJSON](t, w4MustStatus(t, studentOne, http.MethodGet,
		"/api/tasks/"+created.ID+"/progress", nil, ""))
	one := w4MemberRow(t, progress, fx.studentOne)
	two := w4MemberRow(t, progress, fx.studentTwo)
	requireW4Equal(t, one.Done, 2, "学生甲应完成 PROBLEM+COUNT（2/3）")
	requireW4Equal(t, two.Done, 1, "学生乙只完成 PROBLEM（COUNT 端点外不计，1/3）")
	requireW4Equal(t, progress.Totals.Done, 0, "缺 MANUAL 时无人完成全部题项")

	// ---- 段 4：助教人工确认/撤销（08 §2.11-2「MANUAL 存在即完成；人工优先，撤销回自动」）----
	checkURL := "/api/tasks/" + created.ID + "/checks"
	result := decodeW4JSON[checkResultJSON](t, w4MustStatus(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": manualItem.ID, "user_id": fx.studentOne, "checked": true,
	}, assistantCSRF))
	requireW4Equal(t, result.Checked, true, "人工确认结果 checked")
	requireW4Equal(t, result.CheckedBy, fx.assistant, "checked_by 必须是执行者")
	if result.CheckedAt == nil {
		t.Fatalf("确认后 checked_at 必须非 null")
	}
	w4MustStatus(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": manualItem.ID, "user_id": fx.studentTwo, "checked": true,
	}, assistantCSRF)

	progress = decodeW4JSON[progressJSON](t, w4MustStatus(t, studentOne, http.MethodGet,
		"/api/tasks/"+created.ID+"/progress", nil, ""))
	one = w4MemberRow(t, progress, fx.studentOne)
	two = w4MemberRow(t, progress, fx.studentTwo)
	if !one.Completed || one.Done != 3 {
		t.Fatalf("学生甲人工确认后应 3/3 完成，got done=%d completed=%v", one.Done, one.Completed)
	}
	if two.Completed || two.Done != 2 {
		t.Fatalf("学生乙应 2/3 未完成（COUNT 未达标），got done=%d completed=%v", two.Done, two.Completed)
	}
	requireW4Equal(t, progress.Totals.Done, 1, "progress.totals.done")
	requireW4Equal(t, progress.Totals.Total, 2, "progress.totals.total")
	requireW4Percent(t, progress.Totals.Percent, 50, "progress.totals.percent")
	badge = decodeW4JSON[taskBadgeJSON](t, w4MustStatus(t, studentOne, http.MethodGet, "/api/task-badge-counts", nil, ""))
	requireW4Equal(t, badge.UnfinishedCount, 0, "完成后红点清零（R-W4-11）")
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM task.task_checks WHERE task_id = $1::uuid`,
		created.ID), 2, "DB 事实：task_checks 两行")

	// 教师统计与 DB 事实一致（08 §2.11-5）：2 成员、1 人全完成、完成率 50%；
	// 题项级完成数：PROBLEM 2 人（都布置前 AC）、COUNT 1 人、MANUAL 2 人。
	statsHeaders, statsPayload := w4MustOK(t, teacher, http.MethodGet,
		"/api/tasks/"+created.ID+"/statistics")
	assertW4Schema(t, "getTaskStatistics", http.StatusOK, statsHeaders, statsPayload)
	statistics := decodeW4JSON[statisticsJSON](t, statsPayload)
	requireW4Equal(t, statistics.TotalMembers, 2, "statistics.total_members 与 DB 成员数一致")
	requireW4Equal(t, statistics.DoneMembers, 1, "statistics.done_members")
	requireW4Percent(t, statistics.CompletionRate, 50, "statistics.completion_rate")
	requireW4Equal(t, statistics.FromSnapshot, false, "ACTIVE 任务 statistics 实时判定")
	requireW4Equal(t, w4ItemStat(t, statistics, problemItem.ID).DoneCount, 2, "PROBLEM 完成人数（布置前 AC 也算）")
	requireW4Equal(t, w4ItemStat(t, statistics, countItem.ID).DoneCount, 1, "COUNT 完成人数（端点外不计）")
	requireW4Equal(t, w4ItemStat(t, statistics, manualItem.ID).DoneCount, 2, "MANUAL 完成人数")

	// 负例 1：非 MANUAL 项不接受人工确认 → 422 UNPROCESSABLE（08 §2.11-2 / R-W4-10）。
	w4RequireProblem(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": problemItem.ID, "user_id": fx.studentOne, "checked": true,
	}, assistantCSRF, http.StatusUnprocessableEntity, "UNPROCESSABLE")
	// 负例 2：学生不能看统计 → 403 PERMISSION_DENIED（08 §0.1 task.stats_export）。
	w4RequireProblem(t, studentOne, http.MethodGet, "/api/tasks/"+created.ID+"/statistics", nil, "",
		http.StatusForbidden, "PERMISSION_DENIED")
	// 负例 3：学生不能归档别人的任务 → 403 PERMISSION_DENIED（08 §0.1 task.update_archive）。
	w4RequireProblem(t, studentOne, http.MethodPost, "/api/tasks/"+created.ID+"/archive", nil, studentOneCSRF,
		http.StatusForbidden, "PERMISSION_DENIED")

	// 撤销确认 → 回自动判定（COUNT/PROBLEM 结果为 2/3，人工项清零）。
	result = decodeW4JSON[checkResultJSON](t, w4MustStatus(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": manualItem.ID, "user_id": fx.studentOne, "checked": false,
	}, assistantCSRF))
	requireW4Equal(t, result.Checked, false, "撤销后 checked=false")
	if result.CheckedAt != nil {
		t.Fatalf("撤销后 checked_at 必须为 null")
	}
	archivedStatsHeaders, archivedStatsPayload := w4MustOK(t, teacher, http.MethodGet,
		"/api/tasks/"+created.ID+"/statistics")
	assertW4Schema(t, "getTaskStatistics", http.StatusOK, archivedStatsHeaders, archivedStatsPayload)
	statistics = decodeW4JSON[statisticsJSON](t, archivedStatsPayload)
	requireW4Equal(t, statistics.DoneMembers, 0, "撤销学生甲的人工确认后完成人数=0")
	requireW4Percent(t, statistics.CompletionRate, 0, "撤销后完成率=0")
	requireW4Equal(t, w4ItemStat(t, statistics, manualItem.ID).DoneCount, 1, "MANUAL 只剩学生乙")
	requireW4Equal(t, w4ItemStat(t, statistics, countItem.ID).DoneCount, 1, "COUNT 结果不因撤销变化")
	// 重新确认，供归档快照断言使用。
	w4MustStatus(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": manualItem.ID, "user_id": fx.studentOne, "checked": true,
	}, assistantCSRF)

	// ---- 段 5：归档 = 冻结快照（08 §2.11-4 / R-W4-4、§6-3「ARCHIVED 统计=快照」）----
	archived := decodeW4JSON[taskJSON](t, w4MustStatus(t, teacher, http.MethodPost,
		"/api/tasks/"+created.ID+"/archive", nil, teacherCSRF))
	requireW4Equal(t, archived.Status, "ARCHIVED", "归档后状态")
	if archived.ArchivedAt == nil {
		t.Fatalf("归档后 archived_at 必须非 null")
	}
	requireW4Equal(t, w4DBCount(t, conn, `SELECT count(*) FROM task.task_archives WHERE task_id = $1::uuid`,
		created.ID), 1, "DB 事实：归档快照一行")
	// 重复归档 / 归档后人工确认 → 409 FAILED_PRECONDITION（08 §3 状态机、R-W4-5）。
	w4RequireProblem(t, teacher, http.MethodPost, "/api/tasks/"+created.ID+"/archive", nil, teacherCSRF,
		http.StatusConflict, "FAILED_PRECONDITION")
	w4RequireProblem(t, assistant, http.MethodPost, checkURL, map[string]any{
		"item_id": manualItem.ID, "user_id": fx.studentTwo, "checked": true,
	}, assistantCSRF, http.StatusConflict, "FAILED_PRECONDITION")

	// 归档后继续写 AC 事实：如果实现还在实时判定，学生乙会变成 3/3；快照必须岿然不动。
	w4InsertSubmission(t, conn, fx.studentTwo, "CODEFORCES", "w4-s2-3", "w4-z1", "AC", start.Add(time.Hour))
	w4InsertSubmission(t, conn, fx.studentTwo, "CODEFORCES", "w4-s2-4", "w4-z2", "AC", start.Add(2*time.Hour))

	statistics = decodeW4JSON[statisticsJSON](t, w4MustStatus(t, teacher, http.MethodGet,
		"/api/tasks/"+created.ID+"/statistics", nil, ""))
	requireW4Equal(t, statistics.FromSnapshot, true, "归档任务 statistics 必须读快照")
	requireW4Equal(t, statistics.Status, "ARCHIVED", "statistics.status")
	requireW4Equal(t, statistics.TotalMembers, 2, "快照成员数")
	requireW4Equal(t, statistics.DoneMembers, 1, "快照完成人数不因归档后新 AC 变化")
	requireW4Percent(t, statistics.CompletionRate, 50, "快照完成率")
	requireW4Equal(t, w4ItemStat(t, statistics, countItem.ID).DoneCount, 1, "快照 COUNT 完成人数不变")
	if archived.ArchivedAt == nil || !statistics.GeneratedAt.Equal(*archived.ArchivedAt) {
		t.Fatalf("快照 statistics.generated_at 必须是归档时间口径，got=%v archived_at=%v",
			statistics.GeneratedAt, archived.ArchivedAt)
	}
	snapshotProgressHeaders, snapshotProgressPayload := w4MustOK(t, teacher, http.MethodGet,
		"/api/tasks/"+created.ID+"/progress")
	assertW4Schema(t, "getTaskProgress", http.StatusOK, snapshotProgressHeaders, snapshotProgressPayload)
	progress = decodeW4JSON[progressJSON](t, snapshotProgressPayload)
	requireW4Equal(t, progress.FromSnapshot, true, "归档任务 progress 必须读快照")
	requireW4Equal(t, progress.Status, "ARCHIVED", "progress.status")
	two = w4MemberRow(t, progress, fx.studentTwo)
	if two.Done != 2 || two.Completed {
		t.Fatalf("快照里学生乙仍是 2/3 未完成（归档后新 AC 不计），got done=%d completed=%v",
			two.Done, two.Completed)
	}
	if cell := w4Cell(t, w4MemberRow(t, progress, fx.studentOne), manualItem.ID); cell.Checked == nil || !*cell.Checked {
		t.Fatalf("快照必须冻结人工确认状态")
	}

	// 归档任务对成员：详情仍可读，my_completed 来自快照。
	archivedDetailHeaders, archivedDetailPayload := w4MustOK(t, studentOne, http.MethodGet,
		"/api/tasks/"+created.ID)
	assertW4Schema(t, "getTask", http.StatusOK, archivedDetailHeaders, archivedDetailPayload)
	archivedDetail := decodeW4JSON[taskJSON](t, archivedDetailPayload)
	requireW4Equal(t, archivedDetail.Status, "ARCHIVED", "成员读归档任务详情")
	if archivedDetail.MyCompleted == nil || !*archivedDetail.MyCompleted {
		t.Fatalf("归档快照里学生甲已全部完成，my_completed 必须为 true")
	}
	// 归档任务进不了默认列表与红点（08 §2.11-4/8）。
	activePage := decodeW4JSON[tasksPageJSON](t, w4MustStatus(t, studentOne, http.MethodGet, "/api/tasks", nil, ""))
	requireW4Equal(t, len(activePage.Items), 0, "默认 ACTIVE 列表不得包含归档任务")
	badge = decodeW4JSON[taskBadgeJSON](t, w4MustStatus(t, studentOne, http.MethodGet, "/api/task-badge-counts", nil, ""))
	requireW4Equal(t, badge.UnfinishedCount, 0, "归档任务不计入红点")

	// 对象任务汇总只回计数、且读快照（08 §2.11-6 / B7）：教师可见；成员也可读。
	summaryHeaders, summaryPayload := w4MustOK(t, teacher, http.MethodGet,
		"/api/task-targets/CLASS/"+fx.classAdmin+"/summary?status=ALL")
	assertW4Schema(t, "getTaskTargetSummary", http.StatusOK, summaryHeaders, summaryPayload)
	summary := decodeW4JSON[targetSummaryPageJSON](t, summaryPayload)
	summaryRow := w4FindSummary(t, summary.Items, created.ID)
	requireW4Equal(t, summaryRow.Status, "ARCHIVED", "target-summary 行状态")
	requireW4Equal(t, summaryRow.ItemCount, 3, "target-summary.item_count")
	requireW4Equal(t, summaryRow.TotalMembers, 2, "target-summary.total_members")
	requireW4Equal(t, summaryRow.DoneMembers, 1, "target-summary.done_members（快照）")

	// 未登录访问私有接口 → 401 UNAUTHENTICATED（真会话中间件）。
	anonymous := stack.newClient("anonymous")
	w4RequireProblem(t, anonymous, http.MethodGet, "/api/tasks", nil, "",
		http.StatusUnauthorized, "UNAUTHENTICATED")
}
