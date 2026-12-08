package main

// W3d-04 协议版本闸门测试：/api/plugin/* 的 X-Plugin-Protocol-Version 校验必须
// 在进入业务 handler 之前完成，且错误统一为 problem+json。
//
// 注意非整数版本的既有口径：闸门刻意把「缺失版本」与「低于最低版本」映射为
// 426 UPGRADE_REQUIRED（提示升级脚本），而把「有值但不是整数」映射为
// 400 INVALID_ARGUMENT（脚本协议实现 bug，不应伪装成升级提示；契约也声明了 400）。
// 本用例锁定该区分，防止合并时被无意抹平。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

// runProtocolGate wraps a counting next handler with the gate and executes one request.
func runProtocolGate(t *testing.T, path string, version *string) (*httptest.ResponseRecorder, int) {
	t.Helper()
	nextCalls := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalls++
		w.WriteHeader(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodPost, path, nil)
	if version != nil {
		request.Header.Set(pluginProtocolHeader, *version)
	}
	recorder := httptest.NewRecorder()
	pluginProtocolGate(next).ServeHTTP(recorder, request)
	return recorder, nextCalls
}

func assertProtocolProblem(t *testing.T, recorder *httptest.ResponseRecorder, wantStatus int, wantCode problem.Code) {
	t.Helper()
	if recorder.Code != wantStatus {
		t.Fatalf("status = %d，want %d（body=%q）", recorder.Code, wantStatus, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/problem+json") {
		t.Fatalf("Content-Type = %q，want application/problem+json", contentType)
	}
	var payload problem.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("problem+json decode: %v（body=%q）", err, recorder.Body.String())
	}
	if payload.Status != wantStatus || payload.Code != wantCode {
		t.Fatalf("problem = %d/%s，want %d/%s", payload.Status, payload.Code, wantStatus, wantCode)
	}
}

func TestPluginProtocolGate(t *testing.T) {
	version := func(value string) *string { return &value }

	cases := []struct {
		name       string
		path       string
		version    *string
		wantStatus int
		wantCode   problem.Code // empty means the request passed through
		wantNext   bool
	}{
		// 旧脚本（无版本头）必须被 426 拒绝，且不得进入业务 handler。
		{name: "missing version on plugin path", path: "/api/plugin/claims",
			wantStatus: http.StatusUpgradeRequired, wantCode: problem.UpgradeRequired},
		// 低于最低版本：同样是 426 升级提示。
		{name: "version below minimum", path: "/api/plugin/claims", version: version("0"),
			wantStatus: http.StatusUpgradeRequired, wantCode: problem.UpgradeRequired},
		// 有值但非整数：契约 400（客户端协议实现 bug，不伪装成升级问题）。
		{name: "non-integer version", path: "/api/plugin/claims", version: version("v1"),
			wantStatus: http.StatusBadRequest, wantCode: problem.InvalidArgument},
		// 最低版本与更高版本放行。
		{name: "version equal minimum", path: "/api/plugin/sync-sessions", version: version("1"),
			wantStatus: http.StatusNoContent, wantNext: true},
		{name: "version above minimum", path: "/api/plugin/tokens", version: version("9"),
			wantStatus: http.StatusNoContent, wantNext: true},
		// 非 /api/plugin/* 路径完全不读版本头。
		{name: "non-plugin path with missing version", path: "/api/auth/session",
			wantStatus: http.StatusNoContent, wantNext: true},
		{name: "non-plugin path with malformed version", path: "/api/auth/session", version: version("abc"),
			wantStatus: http.StatusNoContent, wantNext: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder, nextCalls := runProtocolGate(t, tc.path, tc.version)
			if tc.wantCode == "" {
				if recorder.Code != tc.wantStatus {
					t.Fatalf("status = %d，want %d", recorder.Code, tc.wantStatus)
				}
				if recorder.Code == http.StatusUpgradeRequired {
					t.Fatal("allowed request must not be answered with 426")
				}
			} else {
				assertProtocolProblem(t, recorder, tc.wantStatus, tc.wantCode)
			}
			wantNextCalls := 0
			if tc.wantNext {
				wantNextCalls = 1
			}
			if nextCalls != wantNextCalls {
				t.Fatalf("next calls = %d，want %d", nextCalls, wantNextCalls)
			}
		})
	}
}
