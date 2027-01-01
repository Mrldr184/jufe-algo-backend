package api_test

// 名单导入（即时生效）的失败观测与权限。
//
// 规范来源：《班级与名单》（整批校验失败给文件+行号、不半写）、private.yaml#getRosterImports
// （status 过滤 SUCCEEDED/FAILED）、《页面与路由》 A01（后台首页用 ?status=FAILED）。
//
// 本文件覆盖：
//   · 整批校验失败：422 + 文件/行号 + 不写任何学生，但留一条 FAILED 导入日志；
//   · 重复学号整批拒绝并同时给两行行号；
//   · 成功导入：201 + SUCCEEDED 计数（不带 Location，导入日志不提供单条读取）；重复导入幂等；
//   · 旧「详情 / 提交」接口返回 404/405。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
)

// w7RosterCSV builds the ADMIN template CSV with the given data rows.
func w7RosterCSV(rows ...string) []byte {
	header := "学号,姓名,学院,专业,班级\n"
	body := header
	for _, row := range rows {
		body += row + "\n"
	}
	return []byte(body)
}

// w7RosterUpload sends one multipart roster import as key.
func (f *w4PermFixture) w7RosterUpload(t *testing.T, key, kind, fileName string, data []byte) (*http.Response, []byte) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("kind", kind); err != nil {
		t.Fatalf("write kind field: %v", err)
	}
	partHeader := textproto.MIMEHeader{}
	partHeader.Set("Content-Disposition", fmt.Sprintf("form-data; name=\"file\"; filename=\"%s\"", fileName))
	partHeader.Set("Content-Type", "text/csv")
	part, err := writer.CreatePart(partHeader)
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return f.doMultipartAs(t, key, http.MethodPost, "/api/roster-imports", buf.Bytes(), writer.FormDataContentType())
}

// w7RosterImports lists import logs with an optional query string.
func (f *w4PermFixture) w7RosterImports(t *testing.T, key, query string) []map[string]any {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/roster-imports"+query, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode roster imports: %v (%s)", err, payload)
	}
	return page.Items
}

// w7StudentCount counts roster students by file-side identifier.
func (f *w4PermFixture) w7StudentCount(t *testing.T) int {
	t.Helper()
	var count int
	if err := f.conn.QueryRow(context.Background(), "SELECT count(*) FROM org.students").Scan(&count); err != nil {
		t.Fatalf("count students: %v", err)
	}
	return count
}

// TestW7RosterImportFailureLeavesLog covers the synchronous contract: 422 + file/line,
// no student written, and one observable FAILED import log.
func TestW7RosterImportFailureLeavesLog(t *testing.T) {
	f := newW4PermFixture(t)
	failedBefore := len(f.w7RosterImports(t, "admin", "?status=FAILED&limit=100"))

	// 第 3 行学号非法（非 0 开头 7 位）→ 422；错误必须带文件名+行号。
	bad := w7RosterCSV(
		"2202507001,甲,信息,计科,W7-G38-A",
		"1256853,乙,信息,计科,W7-G38-A",
	)
	const fileName = "w7-g38-bad.csv"
	resp, payload := f.w7RosterUpload(t, "admin", "ADMIN", fileName, bad)
	requireW4Status(t, resp, payload, http.StatusUnprocessableEntity)
	if !strings.Contains(string(payload), fileName) || !strings.Contains(string(payload), "第 3 行") {
		t.Fatalf("422 detail must carry file+line, got %s", payload)
	}
	if got := f.w7StudentCount(t); got != 0 {
		t.Fatalf("students after a rejected import = %d, want 0 (整批失败不半写)", got)
	}
	failed := f.w7RosterImports(t, "admin", "?status=FAILED&limit=100")
	if len(failed) != failedBefore+1 {
		t.Fatalf("FAILED logs = %d, want %d", len(failed), failedBefore+1)
	}
	found := false
	for _, item := range failed {
		if item["file_name"] != fileName {
			continue
		}
		found = true
		if item["status"] != "FAILED" {
			t.Fatalf("status = %v, want FAILED", item["status"])
		}
		message, _ := item["error_message"].(string)
		if !strings.Contains(message, fileName) || !strings.Contains(message, "第 3 行") {
			t.Fatalf("error_message = %q, want file+row", message)
		}
	}
	if !found {
		t.Fatalf("FAILED list does not contain %q", fileName)
	}

	// 重复学号整批拒绝，并同时给两行行号。
	dup := w7RosterCSV(
		"2202507002,丙,信息,计科,W7-G38-B",
		"2202507002,丁,信息,计科,W7-G38-B",
	)
	resp, payload = f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-dup.csv", dup)
	requireW4Status(t, resp, payload, http.StatusUnprocessableEntity)
	if !strings.Contains(string(payload), "第 2 行") || !strings.Contains(string(payload), "第 3 行") {
		t.Fatalf("duplicate detail must carry both row numbers, got %s", payload)
	}
	if got := f.w7StudentCount(t); got != 0 {
		t.Fatalf("students after duplicate import = %d, want 0", got)
	}

	// 权限：教师无权导入（403）。
	resp, payload = f.w7RosterUpload(t, "teacher", "ADMIN", "w7-g38-teacher.csv",
		w7RosterCSV("2202507003,戊,信息,计科,W7-G38-C"))
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
}

// TestW7RosterImportSuccessAndIdempotent covers the happy path (the preview/commit
// endpoints are absent): 201 + SUCCEEDED (no Location), then the same file again
// reports unchanged rows instead of 409.
func TestW7RosterImportSuccessAndIdempotent(t *testing.T) {
	f := newW4PermFixture(t)
	good := w7RosterCSV(
		"2202507004,己,信息,计科,W7-G38-D",
		"2202507005,庚,信息,计科,W7-G38-D",
	)
	resp, payload := f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-good.csv", good)
	requireW4Status(t, resp, payload, http.StatusCreated)
	var created struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		TotalRows     int    `json:"total_rows"`
		InsertedRows  int    `json:"inserted_rows"`
		UpdatedRows   int    `json:"updated_rows"`
		UnchangedRows int    `json:"unchanged_rows"`
	}
	if err := json.Unmarshal(payload, &created); err != nil {
		t.Fatalf("decode import log: %v (%s)", err, payload)
	}
	if created.ID == "" || created.Status != "SUCCEEDED" || created.TotalRows != 2 || created.InsertedRows != 2 {
		t.Fatalf("created import = %+v, want SUCCEEDED/2 inserted", created)
	}
	if location := resp.Header.Get("Location"); location != "" {
		t.Fatalf("201 must not carry Location (the import log has no single-record GET): %q", location)
	}
	if got := f.w7StudentCount(t); got != 2 {
		t.Fatalf("students = %d, want 2", got)
	}
	found := false
	for _, item := range f.w7RosterImports(t, "admin", "?status=SUCCEEDED&limit=100") {
		if item["id"] == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("status=SUCCEEDED list does not contain the new import %s", created.ID)
	}

	// 重复导入同一文件：幂等，计 unchanged，不返回 409，学生数不变。
	resp, payload = f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-good.csv", good)
	requireW4Status(t, resp, payload, http.StatusCreated)
	var again struct {
		InsertedRows  int `json:"inserted_rows"`
		UpdatedRows   int `json:"updated_rows"`
		UnchangedRows int `json:"unchanged_rows"`
	}
	if err := json.Unmarshal(payload, &again); err != nil {
		t.Fatalf("decode second import: %v (%s)", err, payload)
	}
	if again.InsertedRows != 0 || again.UpdatedRows != 0 || again.UnchangedRows != 2 {
		t.Fatalf("second import = %+v, want 0 inserted / 0 updated / 2 unchanged", again)
	}
	if got := f.w7StudentCount(t); got != 2 {
		t.Fatalf("students after repeat import = %d, want 2", got)
	}

	// 旧「详情 / 提交」接口返回 404/405：没有可写的 roster 状态机入口。
	for _, probe := range []struct{ method, path string }{
		{http.MethodGet, "/api/roster-imports/" + created.ID},
		{http.MethodPatch, "/api/roster-imports/" + created.ID},
	} {
		resp, payload := f.doAs(t, "admin", probe.method, probe.path, map[string]any{"status": "COMMITTED"})
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want 404/405 (the preview/commit endpoints were removed); body=%s",
				probe.method, probe.path, resp.StatusCode, payload)
		}
	}
}
