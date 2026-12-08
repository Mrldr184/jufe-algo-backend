package main

// D-3：生成器的请求绑定错误（缺失 required Header / 非法路径参数）必须走
// problem+json（400 INVALID_ARGUMENT），不能是默认的 text/plain。
// D-4：缺失 required Header 保留 400（不改成 401），本用例锁定该裁决。

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/problem"
)

func assertBindingProblem400(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d，want 400（body=%q）", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/problem+json") {
		t.Fatalf("Content-Type = %q，want application/problem+json", contentType)
	}
	var payload problem.Problem
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("problem+json decode: %v（body=%q）", err, recorder.Body.String())
	}
	if payload.Status != http.StatusBadRequest || payload.Code != problem.InvalidArgument {
		t.Fatalf("problem = %d/%s，want 400/INVALID_ARGUMENT", payload.Status, payload.Code)
	}
}

func TestPublicHandlerBindingErrorsAreProblemJSON(t *testing.T) {
	handler := newPublicHandler(publicHandlers{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	cases := []struct {
		name    string
		method  string
		target  string
		headers map[string]string
	}{
		{
			name: "missing required header", method: http.MethodPost, target: "/api/plugin/sync-sessions",
		},
		{
			name: "invalid path uuid", method: http.MethodGet, target: "/api/plugin/sync-sessions/not-a-uuid",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, tc.target, strings.NewReader("{}"))
			for key, value := range tc.headers {
				request.Header.Set(key, value)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			assertBindingProblem400(t, recorder)
		})
	}
}

func TestPrivateHandlerBindingErrorsAreProblemJSON(t *testing.T) {
	handler := newPrivateHandler(privateHandlers{},
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	cases := []struct {
		name   string
		method string
		target string
	}{
		{name: "missing required csrf header", method: http.MethodPost, target: "/api/oj-accounts"},
		{name: "invalid path uuid", method: http.MethodGet, target: "/api/oj-accounts/not-a-uuid/sync-state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, tc.target, strings.NewReader("{}"))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			assertBindingProblem400(t, recorder)
		})
	}
}
