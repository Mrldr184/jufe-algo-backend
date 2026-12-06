package server

// 导出接口错误/成功响应写出单测：业务码与 HTTP 状态码分离、429 Retry-After、401 回落。

import (
	"encoding/json"
	stderrors "errors"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/app/core_data/internal/service"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

func decodeExportBody(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("解码响应体失败: %v (%s)", err, recorder.Body.String())
	}
	return body
}

func TestWriteExportJSONErrorUsesBusinessCode(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeExportJSONError(recorder, &service.ExportError{
		HTTPStatus: 400,
		Code:       service.ExportCodeInvalidParam,
		Message:    "导出参数不合法：format 只能是 csv / txt",
	})
	if recorder.Code != 400 {
		t.Fatalf("HTTP status = %d, want 400", recorder.Code)
	}
	body := decodeExportBody(t, recorder)
	if body["code"] != float64(service.ExportCodeInvalidParam) {
		t.Fatalf("body code = %v, want %d（业务码而不是 HTTP 状态码）", body["code"], service.ExportCodeInvalidParam)
	}
	if body["message"] != "导出参数不合法：format 只能是 csv / txt" {
		t.Fatalf("body message = %v", body["message"])
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", recorder.Header().Get("Cache-Control"))
	}
}

func TestWriteExportJSONErrorRateLimitRetryAfter(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeExportJSONError(recorder, &service.ExportError{
		HTTPStatus: 429,
		Code:       service.ExportCodeRateLimited,
		Message:    "导出过于频繁，请 1 分钟后再试",
		RetryAfter: 60,
	})
	if recorder.Code != 429 {
		t.Fatalf("HTTP status = %d, want 429", recorder.Code)
	}
	if got := recorder.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	if body := decodeExportBody(t, recorder); body["code"] != float64(service.ExportCodeRateLimited) {
		t.Fatalf("body code = %v", body["code"])
	}
}

func TestWriteExportJSONErrorFallsBackToKratos(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeExportJSONError(recorder, kerrors.Unauthorized("未登录", "请先登录"))
	if recorder.Code != 401 {
		t.Fatalf("HTTP status = %d, want 401", recorder.Code)
	}
	body := decodeExportBody(t, recorder)
	if body["message"] != "请先登录" {
		t.Fatalf("body message = %v", body["message"])
	}
}

func TestWriteExportJSONStatusAndNoStore(t *testing.T) {
	recorder := httptest.NewRecorder()
	writeExportJSON(recorder, 202, &service.ExportCreateJobReply{JobID: "0123456789abcdef0123456789abcdef", Status: "queued"})
	if recorder.Code != 202 {
		t.Fatalf("HTTP status = %d, want 202", recorder.Code)
	}
	if recorder.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("Content-Type = %q", recorder.Header().Get("Content-Type"))
	}
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", recorder.Header().Get("Cache-Control"))
	}
	body := decodeExportBody(t, recorder)
	if body["jobId"] != "0123456789abcdef0123456789abcdef" || body["status"] != "queued" {
		t.Fatalf("body = %v", body)
	}
}

// TestWrapExportQueryParamError 覆盖 verifier P2-3：query 参数解析失败必须包装成
// ExportError 400/40001，而不是退化成 kratos 400（body code=HTTP 状态码）。
func TestWrapExportQueryParamError(t *testing.T) {
	err := wrapExportQueryParamError("limit")
	var exportErr *service.ExportError
	if !stderrors.As(err, &exportErr) || exportErr == nil {
		t.Fatalf("wrapExportQueryParamError() = %T %v, want *service.ExportError", err, err)
	}
	if exportErr.HTTPStatus != 400 || exportErr.Code != service.ExportCodeInvalidParam {
		t.Fatalf("错误 = %+v, want HTTP 400 + code %d", exportErr, service.ExportCodeInvalidParam)
	}
	if !strings.Contains(exportErr.Message, "limit") {
		t.Fatalf("message = %q, want 含参数名", exportErr.Message)
	}
	recorder := httptest.NewRecorder()
	writeExportJSONError(recorder, err)
	if recorder.Code != 400 {
		t.Fatalf("HTTP status = %d, want 400", recorder.Code)
	}
	body := decodeExportBody(t, recorder)
	if body["code"] != float64(service.ExportCodeInvalidParam) {
		t.Fatalf("body code = %v, want %d", body["code"], service.ExportCodeInvalidParam)
	}
}
