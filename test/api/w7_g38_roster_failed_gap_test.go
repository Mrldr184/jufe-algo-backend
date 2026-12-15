package api_test

// G-38 契约回归（W7-R38 D4/D5/D6/D7）。三个子测试互相独立，一条失败不掩盖其余证据：
//
//  1. 错误必须带文件+行号：private.yaml#postRosterImport「整批校验失败…返回 422 并给文件+行号」、
//     《班级与名单》 #6；parser 包装「文件 %s：第 N 行：」，AsProblem 必须保留外层包装，
//     不能只取内层 domain.Error 的 Message。
//  2. 整批校验失败的状态码应为 422：private.yaml#postRosterImport 明文写 422；行级校验
//     （ADR-011：语义错误）用 UNPROCESSABLE，结构/解码错误才 400。
//  3. 解析失败必须留下可观测的 FAILED 导入日志（error_message 含文件名+行号），且没有写入任何学生；
//     后台「失败导入」筛（《页面与路由》 A01: /api/roster-imports?status=FAILED）依赖它。
//
// 原第 4 条「非 PREVIEWED 状态提交 409」随预览/提交两步一起删除（导入现在一次完成，
// 没有可提交的状态机），对应断言不再适用。

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// w7UploadBadRoster uploads a roster whose third file line has an invalid student id.
func w7UploadBadRoster(t *testing.T, f *w4PermFixture, fileName string) (*http.Response, []byte) {
	t.Helper()
	return f.w7RosterUpload(t, "admin", "ADMIN", fileName, w7RosterCSV(
		"2202507021,甲,信息,计科,W7-G38-GAP",
		"1256853,乙,信息,计科,W7-G38-GAP",
	))
}

// TestW7RosterContractGapsG38 pins three independent contract statements.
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
				t.Fatalf("detail = %q，want 包含 %q（《班级与名单》 / private.yaml：整批校验失败给文件+行号；"+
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

	t.Run("parse failure leaves an observable FAILED import", func(t *testing.T) {
		const fileName = "w7-g38-mark-failed.csv"
		before := f.w7StudentCount(t)
		resp, payload := w7UploadBadRoster(t, f, fileName)
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("invalid roster must be rejected: %d %s", resp.StatusCode, payload)
		}
		if got := f.w7StudentCount(t); got != before {
			t.Fatalf("students changed by a rejected import: %d -> %d（《班级与名单》：整批失败不半写）", before, got)
		}
		var count int
		if err := f.conn.QueryRow(context.Background(), `
			SELECT count(*) FROM org.roster_imports
			WHERE file_name = $1 AND status = 'FAILED'
			  AND error_message LIKE '%第 3 行%'`, fileName).Scan(&count); err != nil {
			t.Fatalf("count FAILED imports: %v", err)
		}
		if count != 1 {
			t.Fatalf("解析失败后 FAILED 导入日志 = %d，want 1（《班级与名单》：失败上传必须留档，"+
				"否则后台失败导入页不可观测）", count)
		}
	})
}
