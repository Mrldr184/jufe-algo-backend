package w5_test

// 导出域（EXP）独立测试：从 08 §2.15、07 §3.10 与 private.yaml 的
// export-jobs 段推导。覆盖异步 202/幂等键重放与冲突/进行中与限流、CSV 字节
// 契约与隐私红线、CLASS ZIP 结构、下载 409/410/404 与审计三态。

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// exportCSVHeader is the fixed six-column header from 08 §2.15-6.
const exportCSVHeader = "提交时间,平台,题号,题名,题目链接,状态"

// createExportJob posts one export creation and returns (response, job body).
func createExportJob(t *testing.T, s *w5Stack, userID string, payload map[string]any, key string) (httpResponse, map[string]any) {
	t.Helper()
	resp := s.postJSONWith(t, "/api/export-jobs", userID, payload, map[string]string{"Idempotency-Key": key})
	requireStatus(t, resp, http.StatusAccepted)
	return resp, decodeMap(t, resp)
}

// runExportJob drives the River worker body synchronously.
func runExportJob(t *testing.T, s *w5Stack, jobID string) {
	t.Helper()
	if err := s.Export.Runner.Run(context.Background(), jobID); err != nil {
		t.Fatalf("run export job %s: %v", jobID, err)
	}
}

// exportJobRow reads status + error_code straight from the database.
func exportJobRow(t *testing.T, s *w5Stack, jobID string) (status string, errorCode *string) {
	t.Helper()
	if err := s.Pool.QueryRow(context.Background(),
		"SELECT status, error_code FROM export.export_jobs WHERE id = $1", jobID).Scan(&status, &errorCode); err != nil {
		t.Fatalf("read export job %s: %v", jobID, err)
	}
	return status, errorCode
}

// filePath returns the download path of one export job.
func filePath(jobID string) string { return "/api/export-jobs/" + jobID + "/file" }

// jobPath returns the detail path of one export job.
func jobPath(jobID string) string { return "/api/export-jobs/" + jobID }

// TestExportCreateIdempotency covers 08 §2.15-1/4 and private.yaml
// postExportJob: 202 + Location + Retry-After, same-key replay returns the same
// job, a different fingerprint is 422, an in-flight job blocks a second key
// (409 FAILED_PRECONDITION), missing/malformed keys are 400, replays do not count
// against the in-flight limit, and the 24h window expiry starts a new request.
func TestExportCreateIdempotency(t *testing.T) {
	s := newW5Stack(t)
	student := s.seedUser(t, "STUDENT", "导出学生", "exp_create_student", nil).String()
	payload := map[string]any{"target_type": "USER", "format": "CSV"}

	created, job := createExportJob(t, s, student, payload, "export-key-0001")
	jobID := job["id"].(string)
	if job["status"] != "QUEUED" || job["package_format"] != "SINGLE_FILE" || job["target_id"] != nil {
		t.Fatalf("created job = %v, want QUEUED SINGLE_FILE target_id=null", job)
	}
	if job["rows"] != float64(0) || job["students"] != float64(0) || job["downloadable"] != false {
		t.Fatalf("queued job counters = %v", job)
	}
	if location := created.Header.Get("Location"); location != jobPath(jobID) {
		t.Fatalf("Location = %q, want %q", location, jobPath(jobID))
	}
	if seconds, err := strconv.Atoi(created.Header.Get("Retry-After")); err != nil || seconds < 0 {
		t.Fatalf("Retry-After = %q, want non-negative integer", created.Header.Get("Retry-After"))
	}

	// 同键同指纹重放 → 同一作业 / 同一 Location，且不新建行。
	replay, replayJob := createExportJob(t, s, student, payload, "export-key-0001")
	if replay.Header.Get("Location") != created.Header.Get("Location") || replayJob["id"] != jobID {
		t.Fatalf("replay = %v / %v, want the same job", replay.Header.Get("Location"), replayJob["id"])
	}
	if count := s.countRows(t, "SELECT count(*) FROM export.export_jobs WHERE requester_id = $1", student); count != 1 {
		t.Fatalf("jobs after replay = %d, want 1", count)
	}

	// 同键不同指纹 → 422 IDEMPOTENCY_KEY_REUSED。
	different := map[string]any{"target_type": "USER", "format": "TXT"}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", student, different,
		map[string]string{"Idempotency-Key": "export-key-0001"}), http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED")

	// 另起键但已有进行中作业 → 409 FAILED_PRECONDITION。
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", student, payload,
		map[string]string{"Idempotency-Key": "export-key-0002"}), http.StatusConflict, "FAILED_PRECONDITION")

	// 缺键 / 键格式非法 → 400 INVALID_ARGUMENT。
	requireProblem(t, s.doJSON(t, http.MethodPost, "/api/export-jobs", student, payload),
		http.StatusBadRequest, "INVALID_ARGUMENT")
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", student, payload,
		map[string]string{"Idempotency-Key": "short"}), http.StatusBadRequest, "INVALID_ARGUMENT")

	// 重放优先于「1 个进行中」限制：原作业仍在运行也返回同一作业。
	inFlightReplay, _ := createExportJob(t, s, student, payload, "export-key-0001")
	if inFlightReplay.Header.Get("Location") != created.Header.Get("Location") {
		t.Fatalf("in-flight replay Location = %q, want %q", inFlightReplay.Header.Get("Location"), created.Header.Get("Location"))
	}

	// 作业成功后同键重放仍是同一作业。
	runExportJob(t, s, jobID)
	successReplay, _ := createExportJob(t, s, student, payload, "export-key-0001")
	if successReplay.Header.Get("Location") != created.Header.Get("Location") {
		t.Fatalf("succeeded replay Location = %q, want %q", successReplay.Header.Get("Location"), created.Header.Get("Location"))
	}

	// 24h 幂等窗口过期后同键视为新请求（新作业 / 新 Location）。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE platform.idempotency_keys SET expires_at = now() - interval '1 hour' WHERE user_id = $1", student); err != nil {
		t.Fatalf("expire idempotency rows: %v", err)
	}
	expiredReplay, _ := createExportJob(t, s, student, payload, "export-key-0001")
	if expiredReplay.Header.Get("Location") == created.Header.Get("Location") {
		t.Fatalf("after 24h window the same key must create a new job, still got %q", expiredReplay.Header.Get("Location"))
	}

	// 教师无 OJ 数据：USER 目标一律 403（08 §0.1 export.create_self）。
	teacher := s.seedUser(t, "TEACHER", "导出教师", "exp_create_teacher", nil).String()
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", teacher, payload,
		map[string]string{"Idempotency-Key": "teacher-key-01"}), http.StatusForbidden, "PERMISSION_DENIED")

	// 学生只能导出本人：target_id=他人 → 403（不泄露资源存在性）。
	other := s.seedUser(t, "STUDENT", "他人", "exp_create_other", nil).String()
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", student,
		map[string]any{"target_type": "USER", "target_id": other, "format": "CSV"},
		map[string]string{"Idempotency-Key": "other-key-01"}), http.StatusForbidden, "PERMISSION_DENIED")
}

// TestExportRateLimit covers 08 §2.15-4: at most 10 creations per rolling hour.
func TestExportRateLimit(t *testing.T) {
	s := newW5Stack(t)
	student := s.seedUser(t, "STUDENT", "限流学生", "exp_rate_student", nil).String()

	// 最近一小时内已有 10 条作业（无进行中的），第 11 次创建 → 429 + Retry-After。
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status, created_at) "+
			"SELECT gen_random_uuid(), $1, 'USER', 'CSV', 'SINGLE_FILE', 'SUCCEEDED', now() - interval '10 minutes' "+
			"FROM generate_series(1, 10)", student); err != nil {
		t.Fatalf("seed rate-limit jobs: %v", err)
	}
	resp := s.postJSONWith(t, "/api/export-jobs", student, map[string]any{"target_type": "USER", "format": "CSV"},
		map[string]string{"Idempotency-Key": "rate-key-0001"})
	requireProblem(t, resp, http.StatusTooManyRequests, "RATE_LIMITED")
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || seconds < 1 {
		t.Fatalf("429 Retry-After = %q, want >= 1 second", resp.Header.Get("Retry-After"))
	}
}

// TestExportUserCSV covers 08 §2.15-5/6/9: BOM + fixed six columns + rebuilt
// problem links + ascending Asia/Shanghai timestamps, real submission rows only,
// and no student number/name inside the file body.
func TestExportUserCSV(t *testing.T) {
	s := newW5Stack(t)
	studentID := "2202500001"
	student := s.seedUser(t, "STUDENT", "张三", "exp_csv_student", &studentID)
	userID := student.String()

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s.seedSubmission(t, student, "CODEFORCES", "1679-B", "Theatre Square", "AC", base)
	s.seedSubmission(t, student, "ATCODER", "abc372_c", "ABC372 C", "WRONG_ANSWER", base.Add(40*time.Hour+30*time.Minute))
	s.seedSubmission(t, student, "NOWCODER", "12345", "牛客题", "AC", base.Add(71*time.Hour+59*time.Minute+59*time.Second))

	// 读模型之外的汇总/过题行不得变成导出假行（08 §2.15-5）。
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO ojdata.solved_problems (user_id, platform, problem_key, first_ac_at) "+
			"VALUES ($1, 'CODEFORCES', '1679-B', now())", userID); err != nil {
		t.Fatalf("seed solved problem: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO ojdata.platform_stats (user_id, platform, total_ac, total_submits) "+
			"VALUES ($1, 'CODEFORCES', 99, 200)", userID); err != nil {
		t.Fatalf("seed platform stats: %v", err)
	}

	_, job := createExportJob(t, s, userID, map[string]any{"target_type": "USER", "format": "CSV"}, "csv-key-0001")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	detail := decodeMap(t, s.get(t, jobPath(jobID), userID))
	if detail["status"] != "SUCCEEDED" || detail["rows"] != float64(3) || detail["students"] != float64(1) {
		t.Fatalf("finished job = %v, want SUCCEEDED rows=3 students=1", detail)
	}
	if detail["bytes"] == float64(0) || detail["downloadable"] != true || detail["expires_at"] == nil {
		t.Fatalf("finished job metadata = %v", detail)
	}

	file := s.get(t, filePath(jobID), userID)
	requireStatus(t, file, http.StatusOK)
	requireHeader(t, file, "Content-Type", "text/csv; charset=utf-8")
	requireHeader(t, file, "Cache-Control", "no-store")
	requireHeader(t, file, "X-Content-Type-Options", "nosniff")
	requireHeader(t, file, "Accept-Ranges", "bytes")
	disposition := file.Header.Get("Content-Disposition")
	if !strings.HasPrefix(disposition, "attachment;") || !strings.Contains(disposition, "filename*=UTF-8''") {
		t.Fatalf("Content-Disposition = %q, want RFC 6266/5987 attachment", disposition)
	}
	if !strings.Contains(disposition, studentID) || !strings.Contains(disposition, "%E5%BC%A0%E4%B8%89") {
		t.Fatalf("Content-Disposition = %q, want 学号 ASCII 与 name* 百分号编码", disposition)
	}
	if etag := file.Header.Get("ETag"); !strings.HasPrefix(etag, "\"") || !strings.HasSuffix(etag, "\"") {
		t.Fatalf("ETag = %q, want a quoted validator", etag)
	}

	if !bytes.HasPrefix(file.Body, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("CSV missing UTF-8 BOM")
	}
	text := strings.TrimPrefix(string(file.Body), string([]byte{0xef, 0xbb, 0xbf}))
	lines := strings.Split(text, "\n")
	if len(lines) != 5 || lines[len(lines)-1] != "" {
		t.Fatalf("CSV lines = %d (last=%q), want 4 records + trailing LF", len(lines), lines[len(lines)-1])
	}
	if lines[0] != exportCSVHeader {
		t.Fatalf("CSV header = %q, want %q", lines[0], exportCSVHeader)
	}
	if columns := strings.Split(lines[1], ","); len(columns) != 6 {
		t.Fatalf("CSV row columns = %d, want 6: %q", len(columns), lines[1])
	}
	// 升序（Asia/Shanghai）与由 platform/key 重建的题目链接。
	if !strings.Contains(lines[1], "2026-12-01 08:00:00") || !strings.Contains(lines[1], "https://codeforces.com/problemset/problem/1679/B") {
		t.Fatalf("first CSV row = %q", lines[1])
	}
	if !strings.Contains(lines[2], "2026-12-03 00:30:00") || !strings.Contains(lines[2], "https://atcoder.jp/contests/abc372/tasks/abc372_c") {
		t.Fatalf("second CSV row = %q", lines[2])
	}
	if !strings.Contains(lines[3], "2026-12-04 07:59:59") || !strings.Contains(lines[3], "https://ac.nowcoder.com/acm/problem/12345") {
		t.Fatalf("third CSV row = %q", lines[3])
	}
	// 隐私红线：学号/姓名只在文件名，不进正文；汇总表不产生假行。
	if strings.Contains(text, "张三") || strings.Contains(text, studentID) {
		t.Fatalf("privacy red line violated: student number/name in CSV body")
	}
	if dataRows := len(lines) - 2; dataRows != 3 {
		t.Fatalf("CSV data rows = %d, want exactly 3 real submissions", dataRows)
	}

	// 零记录学生也生成「BOM + 表头」文件（08 §2.15-6）。
	zeroID := "2202500002"
	zero := s.seedUser(t, "STUDENT", "李四", "exp_csv_zero", &zeroID).String()
	_, zeroJob := createExportJob(t, s, zero, map[string]any{"target_type": "USER", "format": "CSV"}, "csv-key-0002")
	zeroJobID := zeroJob["id"].(string)
	runExportJob(t, s, zeroJobID)
	zeroDetail := decodeMap(t, s.get(t, jobPath(zeroJobID), zero))
	if zeroDetail["rows"] != float64(0) || zeroDetail["students"] != float64(1) {
		t.Fatalf("zero-record job = %v, want rows=0 students=1", zeroDetail)
	}
	zeroFile := s.get(t, filePath(zeroJobID), zero)
	requireStatus(t, zeroFile, http.StatusOK)
	if !bytes.HasPrefix(zeroFile.Body, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("zero-record CSV missing BOM")
	}
	if got := string(zeroFile.Body[3:]); got != exportCSVHeader+"\n" {
		t.Fatalf("zero-record CSV body = %q, want BOM + header + LF", got)
	}
}

// TestExportClassZip covers 08 §2.15-8: CLASS -> ZIP with exactly one flat entry
// per member (zero-record members included), no directory entries, RFC 5987
// filename, and the class-name-历史做题记录-date archive name.
func TestExportClassZip(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "导出管理员", "exp_zip_admin", nil).String()
	firstID, secondID, thirdID := "2202500011", "2202500012", "2202500013"
	first := s.seedUser(t, "STUDENT", "张三", "exp_zip_a", &firstID)
	second := s.seedUser(t, "STUDENT", "李四", "exp_zip_b", &secondID)
	third := s.seedUser(t, "STUDENT", "王五", "exp_zip_c", &thirdID)
	classID := s.seedClass(t, "ADMIN", "软件2201班", first, second, third)
	// 第三个成员零记录。
	base := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	s.seedSubmission(t, first, "CODEFORCES", "1-A", "A. Theatre Square", "AC", base)
	s.seedSubmission(t, first, "CODEFORCES", "1-B", "B. Spreadsheets", "WRONG_ANSWER", base.Add(time.Minute))
	s.seedSubmission(t, second, "ATCODER", "abc001_a", "A - 積雪深差", "AC", base.Add(2*time.Minute))

	_, job := createExportJob(t, s, admin, map[string]any{
		"target_type": "CLASS", "target_id": classID.String(), "format": "CSV",
	}, "zip-key-0001")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	detail := decodeMap(t, s.get(t, jobPath(jobID), admin))
	if detail["status"] != "SUCCEEDED" || detail["package_format"] != "ZIP" ||
		detail["students"] != float64(3) || detail["rows"] != float64(3) {
		t.Fatalf("class job = %v, want SUCCEEDED ZIP students=3 rows=3", detail)
	}

	file := s.get(t, filePath(jobID), admin)
	requireStatus(t, file, http.StatusOK)
	requireHeader(t, file, "Content-Type", "application/zip")
	requireHeader(t, file, "Cache-Control", "no-store")
	requireHeader(t, file, "X-Content-Type-Options", "nosniff")
	disposition := file.Header.Get("Content-Disposition")
	marker := "filename*=UTF-8''"
	index := strings.Index(disposition, marker)
	if index < 0 {
		t.Fatalf("Content-Disposition = %q, want RFC 5987 filename*", disposition)
	}
	decoded, err := url.PathUnescape(disposition[index+len(marker):])
	if err != nil {
		t.Fatalf("decode filename*: %v", err)
	}
	if !strings.Contains(decoded, "软件2201班-历史做题记录-") || !strings.HasSuffix(decoded, ".zip") {
		t.Fatalf("ZIP filename = %q, want 班级名-历史做题记录-YYYYMMDD.zip", decoded)
	}

	reader, err := zip.NewReader(bytes.NewReader(file.Body), int64(len(file.Body)))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	if len(reader.File) != 3 {
		t.Fatalf("zip entries = %d, want exactly 3 member files", len(reader.File))
	}
	contents := make(map[string]string, len(reader.File))
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() || strings.HasSuffix(entry.Name, "/") || strings.Contains(entry.Name, "/") {
			t.Fatalf("zip entry %q is a directory/nested entry, want flat single files", entry.Name)
		}
		opened, openErr := entry.Open()
		if openErr != nil {
			t.Fatalf("open zip entry %q: %v", entry.Name, openErr)
		}
		raw, readErr := io.ReadAll(opened)
		_ = opened.Close()
		if readErr != nil {
			t.Fatalf("read zip entry %q: %v", entry.Name, readErr)
		}
		contents[entry.Name] = string(raw)
	}

	expectedHeader := exportCSVHeader + "\n"
	for _, entry := range []struct {
		name string
		rows int
	}{
		{"2202500011-张三.csv", 2},
		{"2202500012-李四.csv", 1},
		{"2202500013-王五.csv", 0},
	} {
		entryContent, ok := contents[entry.name]
		if !ok {
			t.Fatalf("zip missing entry %q; entries = %v", entry.name, mapKeys(contents))
		}
		if !bytes.HasPrefix([]byte(entryContent), []byte{0xef, 0xbb, 0xbf}) {
			t.Fatalf("zip entry %q missing BOM", entry.name)
		}
		trimmed := strings.TrimPrefix(entryContent, string([]byte{0xef, 0xbb, 0xbf}))
		if entry.rows == 0 && trimmed != expectedHeader {
			t.Fatalf("zero-record entry %q = %q, want BOM + header", entry.name, entryContent)
		}
		if dataLines := strings.Count(trimmed, "\n") - 1; dataLines != entry.rows {
			t.Fatalf("entry %q data rows = %d, want %d", entry.name, dataLines, entry.rows)
		}
	}
}

// TestExportLimits covers 08 §2.15-1: 300-member and 200000-row caps are 422.
func TestExportLimits(t *testing.T) {
	s := newW5Stack(t)
	admin := s.seedUser(t, "ADMIN", "上限管理员", "exp_limit_admin", nil).String()

	// > 300 人：班级 301 名成员 → 422 UNPROCESSABLE。
	oversizedClass := uuid.New()
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO org.classes (id, type, name) VALUES ($1, 'ADMIN', '超员班')", oversizedClass); err != nil {
		t.Fatalf("seed oversized class: %v", err)
	}
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO org.memberships (user_id, admin_class_id) "+
			"SELECT gen_random_uuid(), $1 FROM generate_series(1, 301)", oversizedClass); err != nil {
		t.Fatalf("seed oversized members: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "CLASS", "target_id": oversizedClass.String(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "limit-key-0001"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")

	// > 200000 行：单个学生 200001 条真实流水 → 422 UNPROCESSABLE。
	student := s.seedUser(t, "STUDENT", "海量学生", "exp_limit_student", nil).String()
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO ojdata.submissions "+
			"(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, submitted_at) "+
			"SELECT gen_random_uuid(), $1, 'CODEFORCES', 'ext-' || g, 'p-' || g, 'P' || g, 'AC', "+
			"now() - (g || ' seconds')::interval "+
			"FROM generate_series(1, 200001) AS g", student); err != nil {
		t.Fatalf("seed 200001 submissions: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", student,
		map[string]any{"target_type": "USER", "format": "CSV"},
		map[string]string{"Idempotency-Key": "limit-key-0002"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")

	// TEAM/TASK 目标走同一 300 人 / 20 万行预检：单人 20 万行同样 422。
	leader := s.seedUser(t, "STUDENT", "上限队长", "exp_limit_leader", nil)
	bigTeam := seedW5Team(t, s, "上限测试队", leader, uuid.MustParse(student))
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TEAM", "target_id": bigTeam.String(), "format": "CSV"},
		map[string]string{"Idempotency-Key": "limit-key-0003"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")

	limitTask := seedW5Task(t, s, "上限测试任务", admin, "ACTIVE", "")
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO task.task_targets (id, task_id, target_type, target_id) VALUES ($1, $2, 'USER', $3)",
		uuid.New(), limitTask, student); err != nil {
		t.Fatalf("seed task user target: %v", err)
	}
	requireProblem(t, s.postJSONWith(t, "/api/export-jobs", admin,
		map[string]any{"target_type": "TASK", "target_id": limitTask, "format": "CSV"},
		map[string]string{"Idempotency-Key": "limit-key-0004"}), http.StatusUnprocessableEntity, "UNPROCESSABLE")
}

// TestExportDownloadStates covers 08 §2.15-3 and private.yaml export-jobs/{id}/file:
// not-ready 409, non-owner 404 (no existence leak), expired 410 and the fixed
// security headers on 200.
func TestExportDownloadStates(t *testing.T) {
	s := newW5Stack(t)
	owner := s.seedUser(t, "STUDENT", "下载学生", "exp_dl_owner", nil).String()
	other := s.seedUser(t, "STUDENT", "旁观者", "exp_dl_other", nil).String()

	_, job := createExportJob(t, s, owner, map[string]any{"target_type": "USER", "format": "CSV"}, "dl-key-0001")
	jobID := job["id"].(string)

	// 未完成 → 409 FAILED_PRECONDITION；非本人 → 404（不返回 403）。
	requireProblem(t, s.get(t, filePath(jobID), owner), http.StatusConflict, "FAILED_PRECONDITION")
	requireProblem(t, s.get(t, filePath(jobID), other), http.StatusNotFound, "NOT_FOUND")
	requireProblem(t, s.get(t, jobPath(jobID), other), http.StatusNotFound, "NOT_FOUND")

	runExportJob(t, s, jobID)
	file := s.get(t, filePath(jobID), owner)
	requireStatus(t, file, http.StatusOK)
	requireHeader(t, file, "Cache-Control", "no-store")
	requireHeader(t, file, "X-Content-Type-Options", "nosniff")
	requireContainsHeader(t, file, "Content-Disposition", "attachment;")

	// 过期（expires_at <= now）→ 410 GONE，作业详情 downloadable=false。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE export.export_jobs SET expires_at = now() - interval '1 hour' WHERE id = $1", jobID); err != nil {
		t.Fatalf("expire export job: %v", err)
	}
	requireProblem(t, s.get(t, filePath(jobID), owner), http.StatusGone, "GONE")
	if detail := decodeMap(t, s.get(t, jobPath(jobID), owner)); detail["downloadable"] != false {
		t.Fatalf("expired job downloadable = %v, want false", detail["downloadable"])
	}
}

// TestExportAuditTriad covers 08 §2.15-9: create/succeed/failed each write one
// audit row whose detail carries only counts (no file contents, no PII).
func TestExportAuditTriad(t *testing.T) {
	s := newW5Stack(t)
	studentID := "2202500099"
	student := s.seedUser(t, "STUDENT", "审计学生", "exp_audit_student", &studentID).String()
	s.seedSubmission(t, uuid.MustParse(student), "CODEFORCES", "1-A", "A. Theatre Square", "AC", time.Now().UTC().Add(-time.Hour))

	createResp, job := createExportJob(t, s, student, map[string]any{"target_type": "USER", "format": "CSV"}, "audit-key-0001")
	jobID := job["id"].(string)
	if count := s.countOperationLogs(t, "export.job.create", jobID); count != 1 {
		t.Fatalf("export.job.create audit rows = %d, want 1", count)
	}
	// C1 是用户发起的写：actor 必须是发起人，detail 只记 id/格式/枚举。
	requireManagementAudit(t, s.singleOperationLog(t, "export.job.create", jobID),
		"export.job.create", student, "审计学生", "STUDENT", createResp.RequestID,
		"jobId", "targetType", "format", "idempotentReplay")
	// W5-R10(g)：同 key 第二次创建命中幂等层 → 同一作业，且审计说真话（detail
	// idempotentReplay=true）；第一次创建必须是 false，不能被一起写成 true。
	replayResp, replayedJob := createExportJob(t, s, student,
		map[string]any{"target_type": "USER", "format": "CSV"}, "audit-key-0001")
	if replayedJob["id"] != jobID {
		t.Fatalf("replayed job = %v, want the same job %s", replayedJob["id"], jobID)
	}
	createLogs := s.operationLogs(t, "export.job.create", jobID)
	if len(createLogs) != 2 {
		t.Fatalf("export.job.create audit rows = %d, want 2 (create + replay)", len(createLogs))
	}
	requireManagementAudit(t, createLogs[1], "export.job.create", student, "审计学生", "STUDENT",
		replayResp.RequestID, "jobId", "targetType", "format", "idempotentReplay")
	if first := decodeAuditDetail(t, createLogs[0]); first["idempotentReplay"] != false {
		t.Fatalf("first create detail = %v, want idempotentReplay=false", first)
	}
	replayDetail := decodeAuditDetail(t, createLogs[1])
	if replayDetail["idempotentReplay"] != true || replayDetail["jobId"] != jobID {
		t.Fatalf("replay detail = %v, want idempotentReplay=true jobId=%s", replayDetail, jobID)
	}
	runExportJob(t, s, jobID)
	if count := s.countOperationLogs(t, "export.job.succeed", jobID); count != 1 {
		t.Fatalf("export.job.succeed audit rows = %d, want 1", count)
	}

	var succeedDetail string
	if err := s.Pool.QueryRow(context.Background(),
		"SELECT detail::text FROM ops.operation_logs WHERE action = 'export.job.succeed' AND target_id = $1", jobID).Scan(&succeedDetail); err != nil {
		t.Fatalf("read succeed audit detail: %v", err)
	}
	for _, field := range []string{"rows", "students", "bytes", "durationMs"} {
		if !strings.Contains(succeedDetail, field) {
			t.Fatalf("succeed audit detail missing %q: %s", field, succeedDetail)
		}
	}
	if strings.Contains(succeedDetail, "审计学生") || strings.Contains(succeedDetail, studentID) {
		t.Fatalf("audit detail leaks PII: %s", succeedDetail)
	}

	// 失败态：创建 CLASS 作业后删除班级，worker 预检失败 → FAILED + 一条失败审计。
	admin := s.seedUser(t, "ADMIN", "失败管理员", "exp_audit_admin", nil).String()
	memberOne := s.seedUser(t, "STUDENT", "成员一", "exp_audit_m1", nil)
	memberTwo := s.seedUser(t, "STUDENT", "成员二", "exp_audit_m2", nil)
	classID := s.seedClass(t, "ADMIN", "将删除的班", memberOne, memberTwo)
	_, failJob := createExportJob(t, s, admin,
		map[string]any{"target_type": "CLASS", "target_id": classID.String(), "format": "CSV"}, "audit-key-0002")
	failJobID := failJob["id"].(string)
	if _, err := s.Pool.Exec(context.Background(), "DELETE FROM org.classes WHERE id = $1", classID); err != nil {
		t.Fatalf("delete class before worker: %v", err)
	}
	runExportJob(t, s, failJobID)

	status, errorCode := exportJobRow(t, s, failJobID)
	if status != "FAILED" || errorCode == nil || *errorCode == "" {
		t.Fatalf("failed job status/error_code = %q/%v, want FAILED with a stable code", status, errorCode)
	}
	if count := s.countOperationLogs(t, "export.job.failed", failJobID); count != 1 {
		t.Fatalf("export.job.failed audit rows = %d, want 1", count)
	}
	requireProblem(t, s.get(t, filePath(failJobID), admin), http.StatusConflict, "FAILED_PRECONDITION")
}

// TestExportStaleJobReclaim covers 08 §2.15-4 / W5-R10(c): a worker that dies
// leaves its row non-terminal, which keeps the "one in-flight job per user" latch
// closed forever. The hourly sweep must reclaim such a job as FAILED with
// error_code=TIMEOUT, audit it once, and free the requester to export again.
func TestExportStaleJobReclaim(t *testing.T) {
	s := newW5Stack(t)
	student := s.seedUser(t, "STUDENT", "回收学生", "exp_stale_student", nil).String()
	other := s.seedUser(t, "STUDENT", "未卡死学生", "exp_stale_other", nil).String()
	payload := map[string]any{"target_type": "USER", "format": "CSV"}

	_, job := createExportJob(t, s, student, payload, "stale-key-0001")
	jobID := job["id"].(string)
	// worker 崩溃：行停在 RUNNING，且已经过去 3 小时（阈值 2h）。
	if _, err := s.Pool.Exec(context.Background(),
		"UPDATE export.export_jobs SET status = 'RUNNING', started_at = now() - interval '3 hours', "+
			"created_at = now() - interval '3 hours' WHERE id = $1", jobID); err != nil {
		t.Fatalf("age export job: %v", err)
	}
	// 对照组：只过去 1 小时，未到阈值，必须保持 RUNNING（防一刀切回收）。
	freshID := uuid.NewString()
	if _, err := s.Pool.Exec(context.Background(),
		"INSERT INTO export.export_jobs (id, requester_id, target_type, format, package_format, status, created_at) "+
			"VALUES ($1, $2, 'USER', 'CSV', 'SINGLE_FILE', 'RUNNING', now() - interval '1 hour')",
		freshID, other); err != nil {
		t.Fatalf("seed fresh running job: %v", err)
	}

	if err := s.Export.Cleanup.Run(context.Background()); err != nil {
		t.Fatalf("cleanup run: %v", err)
	}

	if status, errorCode := exportJobRow(t, s, jobID); status != "FAILED" || errorCode == nil || *errorCode != "TIMEOUT" {
		t.Fatalf("reclaimed job = %q/%v, want FAILED with error_code=TIMEOUT", status, errorCode)
	}
	if status, errorCode := exportJobRow(t, s, freshID); status != "RUNNING" || errorCode != nil {
		t.Fatalf("fresh running job = %q/%v, want RUNNING with no error_code", status, errorCode)
	}
	// 每条被回收的作业恰好一条 export.job.failed 系统审计，detail 带 errorCode=TIMEOUT。
	if count := s.countOperationLogs(t, "export.job.failed", jobID); count != 1 {
		t.Fatalf("export.job.failed audit rows = %d, want 1", count)
	}
	reclaimLog := s.singleOperationLog(t, "export.job.failed", jobID)
	if reclaimLog.ActorID != nil || reclaimLog.ActorName != "" {
		t.Fatalf("reclaim audit actor = %v/%q, want the system actor", reclaimLog.ActorID, reclaimLog.ActorName)
	}
	if detail := decodeAuditDetail(t, reclaimLog); detail["errorCode"] != "TIMEOUT" || detail["jobId"] != jobID {
		t.Fatalf("reclaim audit detail = %v, want errorCode=TIMEOUT jobId=%s", detail, jobID)
	}
	// 门闩解除：同一用户可再建导出（之前是永久 409 FAILED_PRECONDITION）。
	_, next := createExportJob(t, s, student, payload, "stale-key-0002")
	if next["id"] == jobID {
		t.Fatalf("second export reused the reclaimed job %s", jobID)
	}
	// 幂等：再跑一次清理，终态行不再被改写，审计也不重复。
	if err := s.Export.Cleanup.Run(context.Background()); err != nil {
		t.Fatalf("cleanup run 2: %v", err)
	}
	if status, _ := exportJobRow(t, s, jobID); status != "FAILED" {
		t.Fatalf("reclaimed job status after second sweep = %q, want FAILED", status)
	}
	if count := s.countOperationLogs(t, "export.job.failed", jobID); count != 1 {
		t.Fatalf("export.job.failed audit rows after second sweep = %d, want 1", count)
	}
}

// decodeAuditDetail parses one audit row's detail JSON object.
func decodeAuditDetail(t *testing.T, row operationLogRow) map[string]any {
	t.Helper()
	var detail map[string]any
	if err := json.Unmarshal([]byte(row.Detail), &detail); err != nil {
		t.Fatalf("decode audit detail: %v (%s)", err, row.Detail)
	}
	return detail
}

// mapKeys returns the keys of a map for failure messages.
func mapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}
