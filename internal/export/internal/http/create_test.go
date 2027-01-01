package http

import (
	"testing"

	"jufe-algo/internal/platform/problem"
)

func TestParseCreateInputRejectsMissingBody(t *testing.T) {
	_, err := parseCreateInput(nil)
	payload := problem.FromError(err)
	if payload.Status != 400 || payload.Code != problem.InvalidArgument || payload.Detail != "请求体不能为空。" {
		t.Fatalf("nil body = %d/%s/%q, want 400/INVALID_ARGUMENT/请求体不能为空。",
			payload.Status, payload.Code, payload.Detail)
	}
}
