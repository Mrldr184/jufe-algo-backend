package w5_test

// TEAM/TASK 导出目标：从 《任务》 与
// private.yaml 的 export-jobs 段推导。全部走真实 PG + 模块构造函数 + 真实
// 跨域 Reader；只用 SQL 造事实（team/task 行、班级成员），不替身 Reader。
//
// 覆盖：TEAM ZIP 每人一文件 / TASK ACTIVE 实时成员 / TASK ARCHIVED 快照冻结 /
// 目标不存在与已解散 403 / 助教 403 / 空成员与 >300 人 422 / 幂等重放同 job /
// worker 目标消失 FAILED error_code=TARGET_UNAVAILABLE / 审计 create+succeed|failed 各一条。

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// seedW5Team inserts one ACTIVE team plus its member rows directly.
func seedW5Team(t *testing.T, s *w5Stack, name string, leader uuid.UUID, members ...uuid.UUID) uuid.UUID {
	t.Helper()
	teamID := uuid.New()
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO team.teams (id, name, intro, announcement, leader_id, status)
		 VALUES ($1, $2, '', '', $3, 'ACTIVE')`, teamID, name, leader); err != nil {
		t.Fatalf("seed team: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1, $2, 'LEADER')`,
		teamID, leader); err != nil {
		t.Fatalf("seed team leader: %v", err)
	}
	for _, memberID := range members {
		if memberID == leader {
			continue
		}
		if _, err := s.Pool.Exec(context.Background(),
			`INSERT INTO team.team_members (team_id, user_id, role) VALUES ($1, $2, 'MEMBER')`,
			teamID, memberID); err != nil {
			t.Fatalf("seed team member: %v", err)
		}
	}
	return teamID
}

// seedW5Task inserts one task row with a single COUNT item and one CLASS target.
// status controls ACTIVE vs ARCHIVED.
func seedW5Task(t *testing.T, s *w5Stack, title, creatorID, status, classID string) string {
	t.Helper()
	taskID := uuid.New()
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO task.tasks (id, title, description, creator_id, creator_role, start_at, due_at, status)
		 VALUES ($1, $2, 'W5 导出任务', $3, 'ADMIN', $4, $5, $6)`,
		taskID, title, creatorID, now.Add(-24*time.Hour), now.Add(24*time.Hour), status); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO task.task_items (id, task_id, type, sort, target_count)
		 VALUES ($1, $2, 'COUNT', 1, 1)`, uuid.New(), taskID); err != nil {
		t.Fatalf("seed task item: %v", err)
	}
	if classID != "" {
		if _, err := s.Pool.Exec(context.Background(),
			`INSERT INTO task.task_targets (id, task_id, target_type, target_id)
			 VALUES ($1, $2, 'CLASS', $3)`, uuid.New(), taskID, classID); err != nil {
			t.Fatalf("seed task target: %v", err)
		}
	}
	return taskID.String()
}

// archiveW5Task writes a frozen snapshot with exactly the given members (the
// shape comes from 《数据长什么样》; only the keys the Reader reads are populated).
func archiveW5Task(t *testing.T, s *w5Stack, taskID, title, creatorID string, members []uuid.UUID) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	frozenMembers := make([]map[string]any, 0, len(members))
	for _, memberID := range members {
		frozenMembers = append(frozenMembers, map[string]any{
			"user_id": memberID.String(), "username": "snapshot_" + memberID.String()[:8],
			"name": "快照成员", "class_id": "",
		})
	}
	snapshot := map[string]any{
		"archived_at":       now.Format(time.RFC3339),
		"algorithm_version": "task-snapshot-v1",
		"task": map[string]any{
			"id": taskID, "title": title, "description": "W5 导出任务",
			"creator_id": creatorID, "creator_role": "ADMIN",
			"start_at":   now.Add(-24 * time.Hour).Format(time.RFC3339),
			"due_at":     now.Add(24 * time.Hour).Format(time.RFC3339),
			"created_at": now.Add(-25 * time.Hour).Format(time.RFC3339),
		},
		"targets": []any{},
		"members": frozenMembers,
		"items": []any{map[string]any{
			"item_id": uuid.NewString(), "type": "COUNT", "target_count": 1,
			"progress": map[string]any{"done": 0, "checked": 0},
		}},
		"member_progress": []any{},
		"totals":          map[string]any{"done": 0, "total": len(members), "percent": 0},
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		`INSERT INTO task.task_archives (task_id, snapshot, archived_by, archived_at)
		 VALUES ($1, $2, $3, $4)`, taskID, raw, creatorID, now); err != nil {
		t.Fatalf("seed task archive: %v", err)
	}
}

const exportTXTHeader = "提交时间\t平台\t题号\t题名\t题目链接\t状态"

// downloadZip opens one export archive and returns entry name -> bytes.
func downloadZip(t *testing.T, s *w5Stack, owner, jobID string) map[string][]byte {
	t.Helper()
	resp := s.get(t, filePath(jobID), owner)
	requireStatus(t, resp, http.StatusOK)
	reader, err := zip.NewReader(bytes.NewReader(resp.Body), int64(len(resp.Body)))
	if err != nil {
		t.Fatalf("open export zip: %v", err)
	}
	entries := make(map[string][]byte, len(reader.File))
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() || strings.Contains(entry.Name, "/") {
			t.Fatalf("zip entry %q must be a flat single file", entry.Name)
		}
		opened, err := entry.Open()
		if err != nil {
			t.Fatalf("open zip entry %q: %v", entry.Name, err)
		}
		raw, err := io.ReadAll(opened)
		_ = opened.Close()
		if err != nil {
			t.Fatalf("read zip entry %q: %v", entry.Name, err)
		}
		entries[entry.Name] = raw
	}
	return entries
}

// decodeFilenameStar decodes the RFC 5987 filename* parameter of a Content-Disposition header.
func decodeFilenameStar(t *testing.T, disposition string) string {
	t.Helper()
	const marker = "filename*=UTF-8''"
	index := strings.Index(disposition, marker)
	if index < 0 {
		t.Fatalf("Content-Disposition = %q, want RFC 5987 filename*", disposition)
	}
	decoded, err := url.PathUnescape(disposition[index+len(marker):])
	if err != nil {
		t.Fatalf("decode filename*: %v", err)
	}
	return decoded
}

// exportFilename decodes the RFC 5987 download name of one artifact.
func exportFilename(t *testing.T, s *w5Stack, owner, jobID string) string {
	t.Helper()
	resp := s.get(t, filePath(jobID), owner)
	requireStatus(t, resp, http.StatusOK)
	return decodeFilenameStar(t, resp.Header.Get("Content-Disposition"))
}

// mapKeys returns the keys of a map for failure messages.
func mapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}

// requireW5ZipMember asserts BOM + header + expected data-row count.
func requireW5ZipMember(t *testing.T, entries map[string][]byte, name string, dataRows int, header string) {
	t.Helper()
	content, ok := entries[name]
	if !ok {
		names := make([]string, 0, len(entries))
		for entry := range entries {
			names = append(names, entry)
		}
		t.Fatalf("zip missing entry %q; entries = %v", name, names)
	}
	if !bytes.HasPrefix(content, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatalf("entry %q missing UTF-8 BOM", name)
	}
	text := strings.TrimPrefix(string(content), string([]byte{0xef, 0xbb, 0xbf}))
	if !strings.HasPrefix(text, header+"\n") {
		t.Fatalf("entry %q header = %q", name, text)
	}
	if got := strings.Count(text, "\n") - 1; got != dataRows {
		t.Fatalf("entry %q data rows = %d, want %d; body=%q", name, got, dataRows, text)
	}
}

// TestExportTeam covers 《导出》/8 and : TEAM -> 202 ZIP with exactly one
// file per current member, idempotent replay of the same job (audited as
// idempotentReplay=true, and one succeed audit row.
func TestExportTeam(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "团队导出管理员", "exp_team_admin", nil)
	adminID := admin.String()
	leader := s.seedUser(t, "STUDENT", "队长", "exp_team_leader", nil)
	firstID, secondID, thirdID := "2202500101", "2202500102", "2202500103"
	first := s.seedUser(t, "STUDENT", "张三", "exp_team_a", &firstID)
	second := s.seedUser(t, "STUDENT", "李四", "exp_team_b", &secondID)
	third := s.seedUser(t, "STUDENT", "王五", "exp_team_c", &thirdID)
	teamID := seedW5Team(t, s, "W5 导出战队", leader, first, second, third)
	s.seedSubmission(t, first, "CODEFORCES", "1-A", "A. Theatre Square", "AC", time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC))

	payload := map[string]any{"target_type": "TEAM", "target_id": teamID.String(), "format": "CSV"}
	_, job := createExportJob(t, s, adminID, payload, "team-key-0001")
	jobID := job["id"].(string)
	if job["status"] != "QUEUED" || job["package_format"] != "ZIP" || job["target_type"] != "TEAM" {
		t.Fatalf("team job = %v, want QUEUED ZIP TEAM", job)
	}
	// 同键重放（作业仍在 QUEUED）返回同一 job。
	_, replay := createExportJob(t, s, adminID, payload, "team-key-0001")
	if replay["id"] != jobID {
		t.Fatalf("idempotent replay id = %v, want %v", replay["id"], jobID)
	}
	runExportJob(t, s, jobID)

	detail := decodeMap(t, s.get(t, jobPath(jobID), adminID))
	if detail["status"] != "SUCCEEDED" || detail["students"] != float64(4) || detail["rows"] != float64(1) {
		t.Fatalf("team job = %v, want SUCCEEDED students=4 rows=1", detail)
	}
	entries := downloadZip(t, s, adminID, jobID)
	if len(entries) != 4 {
		t.Fatalf("team zip entries = %d, want 4", len(entries))
	}
	// 队长没有登记学号 → username-name.csv；其余成员用 学号-姓名.csv。
	requireW5ZipMember(t, entries, "exp_team_leader-队长.csv", 0, exportCSVHeader)
	requireW5ZipMember(t, entries, "2202500101-张三.csv", 1, exportCSVHeader)
	requireW5ZipMember(t, entries, "2202500102-李四.csv", 0, exportCSVHeader)
	requireW5ZipMember(t, entries, "2202500103-王五.csv", 0, exportCSVHeader)

	// 创建 + 同键重放各一条 export.job.create：重放没有新建行，所以必须自报
	// idempotentReplay=true，否则审计在说谎。
	createLogs := s.operationLogs(t, "export.job.create", jobID)
	if len(createLogs) != 2 {
		t.Fatalf("export.job.create audit rows = %d, want 2 (create + replay)", len(createLogs))
	}
	if created := decodeAuditDetail(t, createLogs[0]); created["idempotentReplay"] != false {
		t.Fatalf("create detail = %v, want idempotentReplay=false", created)
	}
	if replayed := decodeAuditDetail(t, createLogs[1]); replayed["idempotentReplay"] != true || replayed["jobId"] != jobID {
		t.Fatalf("replay detail = %v, want idempotentReplay=true jobId=%s", replayed, jobID)
	}
	if count := s.countOperationLogs(t, "export.job.succeed", jobID); count != 1 {
		t.Fatalf("export.job.succeed audit rows = %d, want exactly 1", count)
	}
}

// TestExportTaskActiveLiveMembers covers 《任务》/4: the worker re-resolves an
// ACTIVE task's members at execution time (a member who left after creation is
// absent from the ZIP), while create-time precheck still saw the original set.
func TestExportTaskActiveLiveMembers(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "任务导出管理员", "exp_task_admin", nil)
	adminID := admin.String()
	first := s.seedUser(t, "STUDENT", "甲", "exp_task_a", strPtr("2202500201"))
	second := s.seedUser(t, "STUDENT", "乙", "exp_task_b", strPtr("2202500202"))
	classID := s.seedClass(t, "ADMIN", "W5 任务班", first, second)
	taskID := seedW5Task(t, s, "W5 ACTIVE 导出任务", adminID, "ACTIVE", classID.String())

	_, job := createExportJob(t, s, adminID,
		map[string]any{"target_type": "TASK", "target_id": taskID, "format": "TXT"}, "task-active-key")
	jobID := job["id"].(string)
	// 创建预检看到 2 人；worker 执行前乙退班（删除 memberships 行）。
	if _, err := s.Pool.Exec(context.Background(),
		"DELETE FROM org.memberships WHERE user_id = $1", second); err != nil {
		t.Fatalf("remove second membership: %v", err)
	}
	runExportJob(t, s, jobID)

	detail := decodeMap(t, s.get(t, jobPath(jobID), adminID))
	if detail["status"] != "SUCCEEDED" || detail["students"] != float64(1) {
		t.Fatalf("active task job = %v, want SUCCEEDED students=1 after live re-resolution", detail)
	}
	entries := downloadZip(t, s, adminID, jobID)
	if len(entries) != 1 {
		t.Fatalf("active task zip entries = %d, want 1", len(entries))
	}
	requireW5ZipMember(t, entries, "2202500201-甲.txt", 0, exportTXTHeader)
	if _, exists := entries["2202500202-乙.txt"]; exists {
		t.Fatal("departed member must not appear in an ACTIVE task export")
	}
}

// TestExportTaskArchivedSnapshot covers 《任务》: an ARCHIVED task exports the
// frozen snapshot members, so later class changes cannot alter the ZIP.
func TestExportTaskArchivedSnapshot(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "归档导出管理员", "exp_task_arch_admin", nil)
	adminID := admin.String()
	first := s.seedUser(t, "STUDENT", "甲", "exp_task_arch_a", strPtr("2202500301"))
	second := s.seedUser(t, "STUDENT", "乙", "exp_task_arch_b", strPtr("2202500302"))
	late := s.seedUser(t, "STUDENT", "丙", "exp_task_arch_c", strPtr("2202500303"))
	classID := s.seedClass(t, "ADMIN", "W5 归档任务班", first, second)
	taskID := seedW5Task(t, s, "W5 归档导出任务", adminID, "ARCHIVED", "")
	archiveW5Task(t, s, taskID, "W5 归档导出任务", adminID, []uuid.UUID{first, second})

	// 归档后任务行标题即使被改动，导出也必须用快照标题（《任务》）。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE task.tasks SET title = '篡改后的标题' WHERE id = $1", taskID); err != nil {
		t.Fatalf("tamper archived task title: %v", err)
	}

	// 归档后：甲转班、丙加入、乙退出——快照成员仍是 甲/乙。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE org.memberships SET admin_class_id = NULL WHERE user_id = $1", first); err != nil {
		t.Fatalf("move first out of class: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		"DELETE FROM org.memberships WHERE user_id = $1", second); err != nil {
		t.Fatalf("remove second membership: %v", err)
	}
	s.addMembership(t, classID, "ADMIN", late)

	_, job := createExportJob(t, s, adminID,
		map[string]any{"target_type": "TASK", "target_id": taskID, "format": "CSV"}, "task-archived-key")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	detail := decodeMap(t, s.get(t, jobPath(jobID), adminID))
	if detail["status"] != "SUCCEEDED" || detail["students"] != float64(2) {
		t.Fatalf("archived task job = %v, want SUCCEEDED students=2 from snapshot", detail)
	}
	entries := downloadZip(t, s, adminID, jobID)
	if len(entries) != 2 {
		t.Fatalf("archived task zip entries = %d, want 2", len(entries))
	}
	requireW5ZipMember(t, entries, "2202500301-甲.csv", 0, exportCSVHeader)
	requireW5ZipMember(t, entries, "2202500302-乙.csv", 0, exportCSVHeader)
	if _, exists := entries["2202500303-丙.csv"]; exists {
		t.Fatal("member who joined after archiving must not appear in an ARCHIVED export")
	}
	filename := exportFilename(t, s, adminID, jobID)
	if !strings.Contains(filename, "W5 归档导出任务-历史做题记录-") || strings.Contains(filename, "篡改后的标题") {
		t.Fatalf("archived export filename = %q, want the frozen task title", filename)
	}
}

// TestExportTeamTaskAuthorizationAndTargets covers the security ruling:
// ASSISTANT is always 403 for TEAM/TASK, missing/dissolved targets are 403 (no
// existence leak), and empty/oversized TEAM scopes are 422.
func TestExportTeamTaskAuthorizationAndTargets(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "权限管理员", "exp_authz_admin", nil).String()
	assistant := s.seedUser(t, "ASSISTANT", "权限助教", "exp_authz_assistant", nil).String()
	leader := s.seedUser(t, "STUDENT", "队长", "exp_authz_leader", nil)
	member := s.seedUser(t, "STUDENT", "成员", "exp_authz_member", nil)
	teamID := seedW5Team(t, s, "权限测试队", leader, member)
	taskID := seedW5Task(t, s, "权限测试任务", admin, "ACTIVE", "")

	// 助教对 TEAM/TASK 一律 403（无法证明本人选班班范围）。
	for targetType, targetID := range map[string]string{"TEAM": teamID.String(), "TASK": taskID} {
		requireProblem(t, s.postJSONWith(t, "/api/export-jobs", assistant,
			map[string]any{"target_type": targetType, "target_id": targetID, "format": "CSV"},
			map[string]string{"Idempotency-Key": "exp-authz-" + strings.ToLower(targetType)}),
			http.StatusForbidden, "PERMISSION_DENIED")
	}

	// 目标不存在/不可见 → 403（契约明文，不泄露存在性）。
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TEAM", "target_id": uuid.NewString(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "exp-missing-team"}), http.StatusForbidden, "PERMISSION_DENIED")
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TASK", "target_id": uuid.NewString(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "exp-missing-task"}), http.StatusForbidden, "PERMISSION_DENIED")

	// 已解散团队 → 403（不导出）。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE team.teams SET status = 'DISBANDED' WHERE id = $1", teamID); err != nil {
		t.Fatalf("disband team: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TEAM", "target_id": teamID.String(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "exp-disbanded-team"}), http.StatusForbidden, "PERMISSION_DENIED")

	// 空团队 → 422 EMPTY_SCOPE；>300 人 → 422。
	emptyTeam := uuid.New()
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO team.teams (id, name, leader_id, status) VALUES ($1, '空队', $2, 'ACTIVE')",
		emptyTeam, leader); err != nil {
		t.Fatalf("seed empty team: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TEAM", "target_id": emptyTeam.String(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "exp-empty-team"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")

	bigTeam := uuid.New()
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO team.teams (id, name, leader_id, status) VALUES ($1, '超员队', $2, 'ACTIVE')",
		bigTeam, leader); err != nil {
		t.Fatalf("seed oversized team: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO team.team_members (team_id, user_id, role) "+
			"SELECT $1, gen_random_uuid(), 'MEMBER' FROM generate_series(1, 301)", bigTeam); err != nil {
		t.Fatalf("seed oversized team members: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TEAM", "target_id": bigTeam.String(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "exp-big-team"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
}

// TestExportTeamWorkerTargetGone covers the worker fallback: a team dissolved
// after the job was queued ends FAILED with error_code=TARGET_UNAVAILABLE, exactly
// one failed audit row and a 409 download (no artifact).
func TestExportTeamWorkerTargetGone(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "失败管理员", "exp_gone_admin", nil).String()
	leader := s.seedUser(t, "STUDENT", "队长", "exp_gone_leader", nil)
	member := s.seedUser(t, "STUDENT", "成员", "exp_gone_member", nil)
	teamID := seedW5Team(t, s, "将解散队", leader, member)

	_, job := createExportJob(t, s, admin,
		map[string]any{"target_type": "TEAM", "target_id": teamID.String(), "format": "CSV"}, "gone-key-0001")
	jobID := job["id"].(string)
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE team.teams SET status = 'DISBANDED' WHERE id = $1", teamID); err != nil {
		t.Fatalf("disband team before worker: %v", err)
	}
	runExportJob(t, s, jobID)

	status, errorCode := exportJobRow(t, s, jobID)
	if status != "FAILED" || errorCode == nil || *errorCode != "TARGET_UNAVAILABLE" {
		t.Fatalf("worker failure status/error_code = %q/%v, want FAILED/TARGET_UNAVAILABLE", status, errorCode)
	}
	if count := s.countOperationLogs(t, "export.job.create", jobID); count != 1 {
		t.Fatalf("export.job.create audit rows = %d, want exactly 1", count)
	}
	if count := s.countOperationLogs(t, "export.job.failed", jobID); count != 1 {
		t.Fatalf("export.job.failed audit rows = %d, want exactly 1", count)
	}
	requireProblem(t, s.get(t, filePath(jobID), admin), http.StatusConflict, "FAILED_PRECONDITION")
}

// strPtr returns a pointer to value (student-id fixtures).
func strPtr(value string) *string { return &value }
