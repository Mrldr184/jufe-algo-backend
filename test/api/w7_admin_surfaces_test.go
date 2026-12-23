package api_test

// G-06（P1）GET /api/roster-templates；G-07（P1）GET /api/export-jobs 列表。
//
// 真实二进制 + 真 PostgreSQL + 真 session/CSRF（复用 w4PermFixture）。
// 契约：private.yaml getRosterTemplate（200 xlsx / 400 / 401 / 403）与 getExportJobs
// （本人、created_at DESC,id DESC 游标、limit 1..100、非法游标 400、非本人不可见）。
// 《班级与名单》 #5/#6：模板列；《权限与可见性》 roster.write 仅 ADMIN。

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

// TestG06RosterTemplates covers G-06 (按 08 期望：ADMIN 200 / 非管理员 403).
func TestG06RosterTemplates(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-06 roster-templates")
	f := newW4PermFixture(t)

	// ADMIN 200：xlsx 字节非空、Content-Type 正确、RFC 6266 文件名两形式、列头齐全。
	resp, payload := f.doAs(t, "admin", http.MethodGet, "/api/roster-templates?kind=ADMIN", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	if ct := resp.Header.Get("Content-Type"); ct != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("Content-Type = %q, want the xlsx media type", ct)
	}
	if len(payload) < 1024 || !bytes.HasPrefix(payload, []byte("PK")) {
		t.Fatalf("template body = %d bytes prefix=%q, want a non-trivial xlsx zip", len(payload), payload[:min(4, len(payload))])
	}
	disposition := resp.Header.Get("Content-Disposition")
	if !strings.Contains(disposition, "filename=") || !strings.Contains(disposition, "filename*=UTF-8''") {
		t.Errorf("Content-Disposition = %q, want RFC 6266 filename + filename*", disposition)
	}
	requireXLSXContains(t, payload, []string{"学号", "姓名", "学院", "专业", "班级"})

	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-templates?kind=ELECTIVE", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	requireXLSXContains(t, payload, []string{"学号", "姓名", "班级"})

	// 非法 kind -> 400 INVALID_ARGUMENT；缺省 kind（required 参数）-> 400。
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-templates?kind=STUDENT", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-templates", nil)
	requireW4Status(t, resp, payload, http.StatusBadRequest)

	// 非管理员（学生/助教/教师）403 PERMISSION_DENIED；匿名 401。
	// 该端点当前未鉴权（be-sec 修复中）：失败时只打印截断 body，避免二进制刷屏。
	for _, role := range []string{"leader", "assistant", "teacher"} {
		resp, payload = f.doAs(t, role, http.MethodGet, "/api/roster-templates?kind=ADMIN", nil)
		requireProblemTruncated(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	}
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/roster-templates?kind=ADMIN", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
}

// requireProblemTruncated asserts status + problem code without dumping binary bodies.
func requireProblemTruncated(t *testing.T, resp *http.Response, payload []byte, wantStatus int, wantCode string) {
	t.Helper()
	preview := payload
	if len(preview) > 160 {
		preview = preview[:160]
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("status = %d, want %d; body(head)=%q", resp.StatusCode, wantStatus, preview)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json; body(head)=%q", ct, preview)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload, &body); err != nil || body.Code != wantCode {
		t.Fatalf("problem code = %q (err=%v), want %q", body.Code, err, wantCode)
	}
}

// requireXLSXContains asserts the workbook XML carries the expected header cells.
func requireXLSXContains(t *testing.T, data []byte, headers []string) {
	t.Helper()
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("open xlsx zip: %v", err)
	}
	var xml strings.Builder
	for _, entry := range reader.File {
		if !strings.HasSuffix(entry.Name, ".xml") {
			continue
		}
		file, openErr := entry.Open()
		if openErr != nil {
			t.Fatalf("open xlsx entry %s: %v", entry.Name, openErr)
		}
		raw, readErr := io.ReadAll(file)
		_ = file.Close()
		if readErr != nil {
			t.Fatalf("read xlsx entry %s: %v", entry.Name, readErr)
		}
		xml.Write(raw)
	}
	for _, header := range headers {
		if !strings.Contains(xml.String(), header) {
			t.Errorf("xlsx is missing header %q (《班级与名单》 #6)", header)
		}
	}
}

// exportJobsPage mirrors ExportJobsPage (Page + items) for the assertions.
type exportJobsPage struct {
	Items []map[string]any `json:"items"`
	Self  string           `json:"self"`
	First string           `json:"first"`
	Prev  *string          `json:"prev"`
	Next  *string          `json:"next"`
	Last  string           `json:"last"`
}

// seedExportJobs inserts export job rows for the fixture users.
func seedExportJobs(t *testing.T, f *w4PermFixture) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	rows := []struct {
		requester string
		status    string
		createdAt time.Time
	}{
		{f.users.leader, "SUCCEEDED", now.Add(-3 * time.Hour)},
		{f.users.leader, "FAILED", now.Add(-2 * time.Hour)},
		{f.users.leader, "QUEUED", now.Add(-1 * time.Hour)},
		{f.users.other, "SUCCEEDED", now.Add(-30 * time.Minute)},
	}
	for _, row := range rows {
		f.exec(t, `INSERT INTO export.export_jobs
			(id, requester_id, target_type, format, package_format, status, rows, students, bytes, created_at)
			VALUES ($1::uuid, $2::uuid, 'USER', 'CSV', 'SINGLE_FILE', $3, 0, 0, 0, $4)`,
			uuid.NewString(), row.requester, row.status, row.createdAt)
	}
}

// TestG07ExportJobsList covers G-07 end to end.
func TestG07ExportJobsList(t *testing.T) {
	_ = testutil.RequirePostgres(t, "G-07 export-jobs 列表")
	f := newW4PermFixture(t)
	seedExportJobs(t, f)

	// 本人列表：只回本人 3 条，created_at DESC；不含 file_path/error_message。
	resp, payload := f.doAs(t, "leader", http.MethodGet, "/api/export-jobs", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page exportJobsPage
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode export jobs page: %v (%s)", err, payload)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items = %d, want 3 (only the caller's jobs): %s", len(page.Items), payload)
	}
	wantStatus := []string{"QUEUED", "FAILED", "SUCCEEDED"}
	for i, item := range page.Items {
		if item["status"] != wantStatus[i] {
			t.Errorf("items[%d].status = %v, want %s (created_at DESC)", i, item["status"], wantStatus[i])
		}
		for _, key := range []string{"id", "target_type", "format", "package_format", "status", "rows", "students", "bytes", "created_at", "downloadable"} {
			if _, ok := item[key]; !ok {
				t.Errorf("items[%d].%s missing from ExportJob", i, key)
			}
		}
		for _, forbidden := range []string{"file_path", "error_message"} {
			if _, present := item[forbidden]; present {
				t.Errorf("export job leaks internal field %q", forbidden)
			}
		}
	}
	if page.Self == "" || page.First == "" {
		t.Errorf("page links incomplete: self=%q first=%q", page.Self, page.First)
	}
	if page.Prev != nil || page.Last != "" {
		t.Errorf("forward-only export-jobs prev/last = %v/%q, want nil/empty string", page.Prev, page.Last)
	}

	// limit=2 -> 2 条 + next；沿 next 取第二页 1 条、不重复、next 为空。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=2", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var firstPage exportJobsPage
	if err := json.Unmarshal(payload, &firstPage); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(firstPage.Items) != 2 || firstPage.Next == nil {
		t.Fatalf("page1 items/next = %d/%v, want 2/non-nil", len(firstPage.Items), firstPage.Next)
	}
	resp, payload = f.doAs(t, "leader", http.MethodGet, *firstPage.Next, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var secondPage exportJobsPage
	if err := json.Unmarshal(payload, &secondPage); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(secondPage.Items) != 1 {
		t.Fatalf("page2 items = %d, want 1", len(secondPage.Items))
	}
	if len(secondPage.Items) > 0 && secondPage.Items[0]["id"] == firstPage.Items[0]["id"] {
		t.Error("second page repeats a first-page row (cursor not exclusive)")
	}
	if secondPage.Next != nil {
		t.Errorf("last page next = %q, want omitted/null", *secondPage.Next)
	}

	// limit 边界：1/100 合法；0 / 101 400 INVALID_ARGUMENT；非数字 400。
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=1", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=100", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=0", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=101", nil)
	requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?limit=abc", nil)
	requireW4Status(t, resp, payload, http.StatusBadRequest)

	// 非法游标 400 INVALID_ARGUMENT。
	for _, bad := range []string{"not-a-cursor", "eyJ2IjoxfQ"} {
		resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/export-jobs?cursor="+bad, nil)
		requireW4Problem(t, resp, payload, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	// 他人不可见：other 只看到自己的 1 条；admin（无作业）看到空页。
	resp, payload = f.doAs(t, "other", http.MethodGet, "/api/export-jobs", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var otherPage exportJobsPage
	if err := json.Unmarshal(payload, &otherPage); err != nil {
		t.Fatalf("decode other page: %v", err)
	}
	if len(otherPage.Items) != 1 || otherPage.Items[0]["status"] != "SUCCEEDED" {
		t.Errorf("other items = %v, want only its own SUCCEEDED job", otherPage.Items)
	}
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/export-jobs", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var emptyPage exportJobsPage
	if err := json.Unmarshal(payload, &emptyPage); err != nil {
		t.Fatalf("decode admin page: %v", err)
	}
	if emptyPage.Items == nil || len(emptyPage.Items) != 0 {
		t.Errorf("admin empty page items = %v, want []", emptyPage.Items)
	}

	// 匿名 401。
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/export-jobs", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
}
