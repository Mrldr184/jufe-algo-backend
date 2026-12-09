package w5_test

// 导出文件下载的条件请求（W5-R10(b)）：private.yaml getExportJobFile 的
// If-None-Match。ETag 由不可变作业身份派生（app.jobETag，带引号强校验器）。
// 无 header / 不匹配 → 200 + ETag + 完整字节；命中 → 304 且无响应体。
// 条件判断在归属 / 状态 / 过期校验之后，非本人即使带对校验器也只得到 404。

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

// getFileWith is the download GET with extra request headers (If-None-Match).
func getFileWith(t *testing.T, s *w5Stack, jobID, userID string, headers map[string]string) httpResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, filePath(jobID), nil)
	req.Header.Set("X-Test-User", userID)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return s.serve(t, req)
}

// TestExportJobFileConditionalGet covers the three response shapes of the
// conditional download.
func TestExportJobFileConditionalGet(t *testing.T) {
	s := newW5Stack(t)
	owner := s.seedUser(t, "STUDENT", "条件下载学生", "exp_cond_owner", nil).String()
	other := s.seedUser(t, "STUDENT", "条件旁观者", "exp_cond_other", nil).String()

	_, job := createExportJob(t, s, owner, map[string]any{"target_type": "USER", "format": "CSV"}, "cond-key-0001")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	// 无 If-None-Match → 200 + 带引号 ETag + 完整文件。
	full := getFileWith(t, s, jobID, owner, nil)
	requireStatus(t, full, http.StatusOK)
	etag := full.Header.Get("ETag")
	if len(etag) < 3 || !bytes.HasPrefix([]byte(etag), []byte(`"sha256-`)) || !bytes.HasSuffix([]byte(etag), []byte(`"`)) {
		t.Fatalf("ETag = %q, want a quoted sha256 validator", etag)
	}
	if len(full.Body) == 0 || !bytes.HasPrefix(full.Body, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatalf("unconditional body = %d bytes, want the full CSV with BOM", len(full.Body))
	}

	// 命中 → 304，无响应体（且不重新读取文件）。
	hit := getFileWith(t, s, jobID, owner, map[string]string{"If-None-Match": etag})
	requireStatus(t, hit, http.StatusNotModified)
	if len(hit.Body) != 0 {
		t.Fatalf("304 body = %d bytes, want empty", len(hit.Body))
	}
	// 列表形式同值同样命中（RFC 9110 §13.1.2），"*" 命中也按未变化处理。
	list := getFileWith(t, s, jobID, owner,
		map[string]string{"If-None-Match": `"sha256-1111111111111111", ` + etag})
	requireStatus(t, list, http.StatusNotModified)
	wildcard := getFileWith(t, s, jobID, owner, map[string]string{"If-None-Match": "*"})
	requireStatus(t, wildcard, http.StatusNotModified)

	// 不匹配 → 200 + 原 ETag + 完整文件。
	stale := getFileWith(t, s, jobID, owner,
		map[string]string{"If-None-Match": `"sha256-0000000000000000"`})
	requireStatus(t, stale, http.StatusOK)
	if got := stale.Header.Get("ETag"); got != etag {
		t.Fatalf("stale request ETag = %q, want %q", got, etag)
	}
	if !bytes.Equal(stale.Body, full.Body) {
		t.Fatalf("stale request body = %d bytes, want the same %d bytes as the unconditional GET",
			len(stale.Body), len(full.Body))
	}

	// 归属优先：非本人带正确校验器仍是 404（不得用 304 泄漏文件存在性）。
	requireProblem(t, getFileWith(t, s, jobID, other, map[string]string{"If-None-Match": etag}),
		http.StatusNotFound, "NOT_FOUND")
}

// TestExportJobFileConditionalAfterExpiry keeps the 410 in front of the
// conditional request: an expired artifact must never answer 304.
func TestExportJobFileConditionalAfterExpiry(t *testing.T) {
	s := newW5Stack(t)
	owner := s.seedUser(t, "STUDENT", "过期下载学生", "exp_cond_expired", nil).String()
	_, job := createExportJob(t, s, owner, map[string]any{"target_type": "USER", "format": "TXT"}, "cond-key-0002")
	jobID := job["id"].(string)
	runExportJob(t, s, jobID)

	etag := getFileWith(t, s, jobID, owner, nil).Header.Get("ETag")
	if etag == "" {
		t.Fatal("no ETag on the finished export file")
	}
	if _, err := s.Pool.Exec(t.Context(),
		"UPDATE export.export_jobs SET expires_at = now() - interval '1 hour' WHERE id = $1", jobID); err != nil {
		t.Fatalf("expire export job: %v", err)
	}
	requireProblem(t, getFileWith(t, s, jobID, owner, map[string]string{"If-None-Match": etag}),
		http.StatusGone, "GONE")
}
