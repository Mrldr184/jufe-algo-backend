package http

// 插件同步 HTTP 边界的错误码收敛（handler 层单测）：
// 域内 SYNC_* 码不进入契约的封闭 ErrorCode 词表，公开响应只回 409 FAILED_PRECONDITION /
// 422 UNPROCESSABLE；detail 保留，其他 problem 与非 problem 错误原样透传。

import (
	"errors"
	"fmt"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/problem"
)

func TestMapPluginSyncErrorConvergesDomainCodes(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   problem.Code
	}{
		{"session busy", app.ErrPluginSyncSessionBusy, 409, problem.FailedPrecondition},
		{"restart exceeded", app.ErrPluginSyncRestartExceeded, 409, problem.FailedPrecondition},
		{"state conflict", app.ErrPluginSyncStateConflict, 409, problem.FailedPrecondition},
		{"limit exceeded", app.ErrPluginSyncLimitExceeded, 422, problem.Unprocessable},
		{"page order", app.ErrPluginSyncPageOrder, 422, problem.Unprocessable},
		{"page invalid", app.ErrPluginSyncPageInvalid, 422, problem.Unprocessable},
		{"digest mismatch", app.ErrPluginSyncDigestMismatch, 422, problem.Unprocessable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := problem.FromError(tc.err)
			payload := problem.FromError(mapPluginSyncError(tc.err))
			if payload.Status != tc.wantStatus || payload.Code != tc.wantCode {
				t.Fatalf("mapped = %d/%s，want %d/%s（detail=%q）",
					payload.Status, payload.Code, tc.wantStatus, tc.wantCode, payload.Detail)
			}
			if payload.Detail != original.Detail {
				t.Fatalf("detail 被改写：%q -> %q", original.Detail, payload.Detail)
			}
		})
	}
}

func TestMapPluginSyncErrorPassesThroughOtherErrors(t *testing.T) {
	unauth := app.ErrPluginSyncAuthorizationInvalid
	if got := mapPluginSyncError(unauth); got != unauth {
		t.Fatalf("未列入映射的 problem 错误必须原样透传，got %T: %v", got, got)
	}
	payload := problem.FromError(unauth)
	if payload.Status != 401 || payload.Code != problem.Unauthenticated {
		t.Fatalf("unauth = %d/%s，want 401/UNAUTHENTICATED", payload.Status, payload.Code)
	}

	plain := errors.New("database is down")
	if got := mapPluginSyncError(plain); got != plain {
		t.Fatalf("非 problem 错误必须原样透传，got %T: %v", got, got)
	}
	if mapped := problem.FromError(plain); mapped.Status != 500 || mapped.Code != problem.Internal {
		t.Fatalf("unknown error encoded as %d/%s，want 500/INTERNAL", mapped.Status, mapped.Code)
	}
}

func TestMapPluginSyncErrorUnwrapsWrappedProblem(t *testing.T) {
	wrapped := fmt.Errorf("submit page: %w", app.ErrPluginSyncPageOrder)
	payload := problem.FromError(mapPluginSyncError(wrapped))
	if payload.Status != 422 || payload.Code != problem.Unprocessable {
		t.Fatalf("wrapped page order = %d/%s，want 422/UNPROCESSABLE", payload.Status, payload.Code)
	}
}

// errMissingBody 必须仍是 400 INVALID_ARGUMENT（W3d 同步接口的请求体缺失分支）。
func TestErrMissingBodyIsInvalidArgument(t *testing.T) {
	payload := problem.FromError(errMissingBody)
	if payload.Status != 400 || payload.Code != problem.InvalidArgument {
		t.Fatalf("errMissingBody = %d/%s，want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
	}
}
