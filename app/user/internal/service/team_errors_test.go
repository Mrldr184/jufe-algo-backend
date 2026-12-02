package service

import (
	"fmt"
	"strings"
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// SEC-17：DAL 的普通错误（可能夹带 DB 原文）必须转成 500 通用文案，不得回显 err.Error()。
func TestTeamOperationErrorSanitizesPlainError(t *testing.T) {
	raw := fmt.Errorf("pq: duplicate key value violates unique constraint uq_platforms_user_platform")
	got := teamOperationError("CreateTeam", raw)
	if got == nil {
		t.Fatal("teamOperationError 返回 nil，期望 500 错误")
	}
	kerr := kerrors.FromError(got)
	if kerr.Code != 500 {
		t.Fatalf("code = %d, want 500", kerr.Code)
	}
	if kerr.Message != "操作失败，请稍后重试" {
		t.Fatalf("message = %q, want 通用中文提示", kerr.Message)
	}
	if strings.Contains(kerr.Message, "pq:") || strings.Contains(kerr.Message, "duplicate key") {
		t.Fatalf("响应文案泄露原始错误: %q", kerr.Message)
	}
	if strings.Contains(kerr.Reason, "pq:") {
		t.Fatalf("reason 泄露原始错误: %q", kerr.Reason)
	}
}

// 已是 kratos 4xx 语义错误时原样返回，避免把可读的客户端错误吞成 500。
func TestTeamOperationErrorKeepsSemantic4xx(t *testing.T) {
	semantic := kerrors.BadRequest("参数错误", "团队名称不能为空")
	got := teamOperationError("UpdateTeam", semantic)
	if got != semantic {
		t.Fatalf("teamOperationError = %v, want 原样返回语义错误", got)
	}
	kerr := kerrors.FromError(got)
	if kerr.Code != 400 || kerr.Message != "团队名称不能为空" {
		t.Fatalf("语义错误被改写: code=%d message=%q", kerr.Code, kerr.Message)
	}
}

func TestTeamOperationErrorNil(t *testing.T) {
	if got := teamOperationError("DisbandTeam", nil); got != nil {
		t.Fatalf("teamOperationError(nil) = %v, want nil", got)
	}
}
