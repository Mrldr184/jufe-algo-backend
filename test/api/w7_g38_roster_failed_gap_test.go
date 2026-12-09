package api_test

// G-38 契约回归（W7-R38 D4/D5/D6/D7）。四个子测试互相独立，一条失败不掩盖其余证据：
//
//  1. 错误必须带文件+行号：private.yaml#postRosterImport「整批校验失败…返回 422 并给文件+行号」、
//     08 §2.4 #6；parser 包装「文件 %s：第 N 行：」，AsProblem 必须保留外层包装，
//     不能只取内层 domain.Error 的 Message。
//  2. 整批校验失败的状态码应为 422：private.yaml#postRosterImport 明文写 422；行级校验
//     （ADR-011：语义错误）用 UNPROCESSABLE，结构/解码错误才 400。
//  3. 08 §3 状态机 + enums.yaml#RosterBatchStatus（FAILED=解析/校验失败）：解析失败必须留下
//     可观测的 FAILED 批次（无 entries/diff），后台「失败批次」筛（附录 J A01:
//     /api/roster-imports?status=FAILED）依赖它。
//  4. 非 PREVIEWED 状态提交：private.yaml#patchRosterImport 要求 409 FAILED_PRECONDITION
//     （08 §0：状态冲突 ≠ 重复资源）。
//
// 这些用例在 W7-R38 修复前是红的；现在是永久回归，任何回退都会变红。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

// w7UploadBadRoster uploads a roster whose third file line has an invalid student id.
func w7UploadBadRoster(t *testing.T, f *w4PermFixture, fileName string) (*http.Response, []byte) {
	t.Helper()
	return f.w7RosterUpload(t, "admin", "ADMIN", fileName, w7RosterCSV(
		"2202507021,甲,信息,计科,W7-G38-GAP",
		"1256853,乙,信息,计科,W7-G38-GAP",
	))
}

// TestW7RosterContractGapsG38 pins four independent contract statements.
func TestW7RosterContractGapsG38(t *testing.T) {
	f := newW4PermFixture(t)

	t.Run("parse failure detail carries file and line", func(t *testing.T) {
		const fileName = "w7-g38-line-detail.csv"
		resp, payload := w7UploadBadRoster(t, f, fileName)
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("invalid roster = %d, want 4xx; body=%s", resp.StatusCode, payload)
		}
		var problemBody struct {
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(payload, &problemBody); err != nil {
			t.Fatalf("decode problem: %v (%s)", err, payload)
		}
		for _, want := range []string{fileName, "第 3 行"} {
			if !containsFold(problemBody.Detail, want) {
				t.Fatalf("detail = %q，want 包含 %q（08 §2.4 / private.yaml：整批校验失败给文件+行号；"+
					"parser 的「文件 X：第 N 行：」包装必须在 AsProblem 后仍然可见）", problemBody.Detail, want)
			}
		}
	})

	t.Run("batch validation failure is 422", func(t *testing.T) {
		resp, payload := w7UploadBadRoster(t, f, "w7-g38-status.csv")
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("invalid roster status = %d, want 422 UNPROCESSABLE"+
				"（private.yaml#postRosterImport：整批校验失败返回 422）；body=%s", resp.StatusCode, payload)
		}
	})

	t.Run("parse failure leaves an observable FAILED batch", func(t *testing.T) {
		const fileName = "w7-g38-mark-failed.csv"
		resp, payload := w7UploadBadRoster(t, f, fileName)
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("invalid roster must be rejected: %d %s", resp.StatusCode, payload)
		}
		var failed int
		if err := f.conn.QueryRow(context.Background(), `
			SELECT count(*) FROM org.roster_batches
			WHERE file_name = $1 AND status = 'FAILED'`, fileName).Scan(&failed); err != nil {
			t.Fatalf("count FAILED batches: %v", err)
		}
		if failed != 1 {
			t.Fatalf("解析失败后 FAILED 批次 = %d，want 1（08 §3 PREVIEWED→FAILED；"+
				"enums.yaml RosterBatchStatus：FAILED=解析/校验失败；"+
				"失败上传必须以 FAILED 留档，否则后台失败批次页不可观测）", failed)
		}
		var failedID string
		if err := f.conn.QueryRow(context.Background(), `
			SELECT id::text FROM org.roster_batches
			WHERE file_name = $1 AND status = 'FAILED'`, fileName).Scan(&failedID); err != nil {
			t.Fatalf("load FAILED batch: %v", err)
		}
		if entries := f.w7RosterRowCount(t, failedID); entries != 0 {
			t.Fatalf("FAILED batch %s wrote %d entries，want 0（08 §2.4：整批失败不半写）",
				failedID, entries)
		}
	})

	t.Run("non-PREVIEWED commit is FAILED_PRECONDITION", func(t *testing.T) {
		failedID := uuid.NewString()
		if _, err := f.conn.Exec(context.Background(), `
			INSERT INTO org.roster_batches
				(id, kind, file_name, file_size_bytes, file_sha256, status, total_rows, uploaded_by, created_at)
			VALUES ($1::uuid, 'ADMIN', 'w7-g38-commit-code.csv', 10, $2, 'FAILED', 0, $3::uuid, now())`,
			failedID, "sha-w7-g38-commit-code", f.users.admin); err != nil {
			t.Fatalf("seed FAILED batch: %v", err)
		}
		resp, payload := f.doAs(t, "admin", http.MethodPatch, "/api/roster-imports/"+failedID,
			map[string]any{"status": "COMMITTED"})
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("commit FAILED batch = %d, want 409; body=%s", resp.StatusCode, payload)
		}
		var problemBody struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(payload, &problemBody); err != nil {
			t.Fatalf("decode problem: %v (%s)", err, payload)
		}
		if problemBody.Code != "FAILED_PRECONDITION" {
			t.Fatalf("commit FAILED batch code = %q, want FAILED_PRECONDITION"+
				"（private.yaml#patchRosterImport：非 PREVIEWED 状态提交返回 409 FAILED_PRECONDITION）",
				problemBody.Code)
		}
	})
}
