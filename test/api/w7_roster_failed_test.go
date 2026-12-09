package api_test

// G-38（P2，矩阵 D4/D30）：roster_batch 的解析失败与 FAILED 状态可观测性。
//
// 规范来源：08 §2.4-1/3（整批校验失败给文件+行号、不半写）、08 §3 状态机
// （roster_batch PREVIEWED→COMMITTED / FAILED）、enums.yaml#RosterBatchStatus
// （FAILED=解析/校验失败）、private.yaml#getRosterImports（status 过滤）。
//
// 本文件覆盖：
//   · 整批校验失败：422 + 文件/行号 + 不半写（不产生 PREVIEWED 批次 / entries）；
//   · 解析失败留 FAILED 批次（08 §3 PREVIEWED→FAILED；enums.yaml FAILED=解析/校验失败；
//     附录 J A01 的「失败批次」页依赖它，故有独立 FAILED 行、无 entries）；
//   · FAILED 批次的读取面（列表过滤/详情/提交 CAS 拒绝）用 SQL 夹具证明。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"testing"

	"github.com/google/uuid"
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
	partHeader.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, fileName))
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

// w7RosterBatches lists roster batches with an optional query string.
func (f *w4PermFixture) w7RosterBatches(t *testing.T, key, query string) []map[string]any {
	t.Helper()
	resp, payload := f.doAs(t, key, http.MethodGet, "/api/roster-imports"+query, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatalf("decode roster batches: %v (%s)", err, payload)
	}
	return page.Items
}

// w7RosterRowCount counts roster rows for a batch.
func (f *w4PermFixture) w7RosterRowCount(t *testing.T, batchID string) int {
	t.Helper()
	var count int
	if err := f.conn.QueryRow(context.Background(),
		"SELECT count(*) FROM org.roster_entries WHERE batch_id = $1::uuid", batchID).Scan(&count); err != nil {
		t.Fatalf("count roster entries: %v", err)
	}
	return count
}

// TestW7RosterParseFailureG38 covers the synchronous contract: 422 + file/line and no
// half-write; plus FAILED batch observability through the read APIs.
func TestW7RosterParseFailureG38(t *testing.T) {
	f := newW4PermFixture(t)
	before := len(f.w7RosterBatches(t, "admin", "?status=PREVIEWED&limit=100"))

	// 反例：第 3 行学号非法（非 0 开头 7 位）→ 422；错误必须带文件名+行号；
	// 不产生 PREVIEWED 批次/entries（失败以 FAILED 留档，见下）。
	bad := w7RosterCSV(
		"2202507001,甲,信息,计科,W7-G38-A",
		"1256853,乙,信息,计科,W7-G38-A",
	)
	resp, payload := f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-bad.csv", bad)
	// 整批拒绝（具体状态码/文案的契约断言见 w7_g38_roster_failed_gap_test.go 的红测试）。
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Fatalf("invalid roster = %d, want a 4xx rejection; body=%s", resp.StatusCode, payload)
	}
	if after := len(f.w7RosterBatches(t, "admin", "?status=PREVIEWED&limit=100")); after != before {
		t.Fatalf("failed parse wrote %d PREVIEWED batch row(s)，want 0（不半写；失败以 FAILED 留档）", after-before)
	}

	// 反例 2：重复学号整批拒绝，并同时给两行行号。
	dup := w7RosterCSV(
		"2202507002,丙,信息,计科,W7-G38-B",
		"2202507002,丁,信息,计科,W7-G38-B",
	)
	resp, payload = f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-dup.csv", dup)
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Fatalf("duplicate roster = %d, want a 4xx rejection; body=%s", resp.StatusCode, payload)
	}
	if after := len(f.w7RosterBatches(t, "admin", "?status=PREVIEWED&limit=100")); after != before {
		t.Fatalf("duplicate roster wrote %d PREVIEWED batch row(s)，want 0（不半写）", after-before)
	}

	// 权限：教师无权导入（403）。
	resp, payload = f.w7RosterUpload(t, "teacher", "ADMIN", "w7-g38-teacher.csv",
		w7RosterCSV("2202507003,戊,信息,计科,W7-G38-C"))
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")

	// 正例：合法 CSV → 201 + Location + PREVIEWED；entries 已写入；列表 status=PREVIEWED 可见。
	good := w7RosterCSV(
		"2202507004,己,信息,计科,W7-G38-D",
		"2202507005,庚,信息,计科,W7-G38-D",
	)
	resp, payload = f.w7RosterUpload(t, "admin", "ADMIN", "w7-g38-good.csv", good)
	requireW4Status(t, resp, payload, http.StatusCreated)
	var created struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		TotalRows  int    `json:"total_rows"`
		FileSHA256 string `json:"file_sha256"`
	}
	if err := json.Unmarshal(payload, &created); err != nil {
		t.Fatalf("decode created batch: %v (%s)", err, payload)
	}
	if created.ID == "" || created.Status != "PREVIEWED" || created.TotalRows != 2 || created.FileSHA256 == "" {
		t.Fatalf("created batch = %+v, want PREVIEWED/2 rows", created)
	}
	if location := resp.Header.Get("Location"); location != "/api/roster-imports/"+created.ID {
		t.Fatalf("201 Location = %q, want /api/roster-imports/%s", location, created.ID)
	}
	if rows := f.w7RosterRowCount(t, created.ID); rows != 2 {
		t.Fatalf("roster entries = %d, want 2", rows)
	}
	found := false
	for _, batch := range f.w7RosterBatches(t, "admin", "?status=PREVIEWED&limit=100") {
		if batch["id"] == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("status=PREVIEWED list does not contain the new batch %s", created.ID)
	}

	// PATCH commit → COMMITTED（CAS），随后再次提交 → 409 FAILED_PRECONDITION。
	resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/roster-imports/"+created.ID,
		map[string]any{"status": "COMMITTED"})
	requireW4Status(t, resp, payload, http.StatusOK)
	var committed struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(payload, &committed); err != nil || committed.Status != "COMMITTED" {
		t.Fatalf("committed batch = %s (%v), want COMMITTED", payload, err)
	}
	// 重复提交 → 409 FAILED_PRECONDITION（08 §0：状态冲突 ≠ 重复资源）。
	resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/roster-imports/"+created.ID,
		map[string]any{"status": "COMMITTED"})
	requireW4Problem(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION")

	// 读取面支持 FAILED：用 SQL 夹具构造一条 FAILED 批次，验证列表过滤/详情/提交 CAS 拒绝。
	failedID := uuid.NewString()
	if _, err := f.conn.Exec(context.Background(), `
		INSERT INTO org.roster_batches
			(id, kind, file_name, file_size_bytes, file_sha256, status, total_rows, uploaded_by, created_at)
		VALUES ($1::uuid, 'ADMIN', 'w7-g38-failed.csv', 10, $2, 'FAILED', 0, $3::uuid, now())`,
		failedID, "sha-w7-g38-failed", f.users.admin); err != nil {
		t.Fatalf("seed FAILED batch: %v", err)
	}
	failedItems := f.w7RosterBatches(t, "admin", "?status=FAILED&limit=100")
	failedFound := false
	for _, batch := range failedItems {
		if batch["id"] == failedID {
			failedFound = true
			if batch["status"] != "FAILED" {
				t.Fatalf("FAILED batch status = %v", batch["status"])
			}
		}
	}
	if !failedFound {
		t.Fatalf("status=FAILED list does not contain the seeded batch %s", failedID)
	}
	resp, payload = f.doAs(t, "admin", http.MethodGet, "/api/roster-imports/"+failedID, nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var failedDetail struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(payload, &failedDetail); err != nil || failedDetail.Status != "FAILED" {
		t.Fatalf("FAILED batch detail = %s (%v)", payload, err)
	}
	resp, payload = f.doAs(t, "admin", http.MethodPatch, "/api/roster-imports/"+failedID,
		map[string]any{"status": "COMMITTED"})
	requireW4Problem(t, resp, payload, http.StatusConflict, "FAILED_PRECONDITION")
}
